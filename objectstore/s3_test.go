package objectstore_test

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // Content-MD5 is part of the API under test
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/zeyrie/gokit/objectstore"
)

// The integration tests need an S3-compatible service with a bucket they may write to. They are skipped unless
// OBJECTSTORE_TEST_ENDPOINT is set, e.g. to http://127.0.0.1:9000; the other variables then have to be set too.
// Every test uses its own keys and removes them again.
func testOptions(t *testing.T) objectstore.S3Options {
	t.Helper()
	endpoint := os.Getenv("OBJECTSTORE_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("OBJECTSTORE_TEST_ENDPOINT not set; skipping integration test")
	}
	return objectstore.S3Options{
		Endpoint:        endpoint,
		Region:          "us-east-1",
		Bucket:          os.Getenv("OBJECTSTORE_TEST_BUCKET"),
		AccessKeyID:     os.Getenv("OBJECTSTORE_TEST_ACCESS_KEY_ID"),
		SecretAccessKey: os.Getenv("OBJECTSTORE_TEST_SECRET_ACCESS_KEY"),
		PathStyle:       true,
	}
}

func newS3(t *testing.T, opts objectstore.S3Options) *objectstore.S3 {
	t.Helper()
	s, err := objectstore.NewS3(opts)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestS3Conformance runs the tests every driver has to pass.
func TestS3Conformance(t *testing.T) {
	// Set OBJECTSTORE_TEST_VERIFIES_SHA256=false for a service that accepts a signed SHA-256 without checking it.
	verifies := os.Getenv("OBJECTSTORE_TEST_VERIFIES_SHA256") != "false"
	conformance{store: newS3(t, testOptions(t)), verifiesSHA256: verifies, rounds: 20}.run(t)
}

func TestS3Check(t *testing.T) {
	opts := testOptions(t)
	if err := newS3(t, opts).Check(t.Context()); err != nil {
		t.Errorf("existing bucket: %v", err)
	}
	opts.Bucket = "no-such-bucket-" + uuid.NewV4().String()
	if err := newS3(t, opts).Check(t.Context()); err == nil || !strings.Contains(err.Error(), opts.Bucket) {
		t.Errorf("missing bucket: err = %v, want one naming it", err)
	}
}

// A missing bucket is a mistake in the configuration and must not look like a missing object.
func TestS3MissingBucketIsNotAMissingObject(t *testing.T) {
	opts := testOptions(t)
	opts.Bucket = "no-such-bucket-" + uuid.NewV4().String()
	s := newS3(t, opts)
	for operation, err := range map[string]error{
		"get":       errorOf(s.Get(t.Context(), "key")),
		"get range": errorOf(s.GetRange(t.Context(), "key", 0, 1)),
		"stat":      errorOf(s.Stat(t.Context(), "key")),
	} {
		if err == nil || errors.Is(err, objectstore.ErrNotFound) {
			t.Errorf("%s: err = %v, want an error other than ErrNotFound", operation, err)
		}
	}
}

func TestS3WrongCredentials(t *testing.T) {
	const wrongID, wrongSecret = "wrong-key-id", "wrong-secret-key"
	valid := testOptions(t)
	tests := map[string]func(*objectstore.S3Options){
		"unknown key ID": func(o *objectstore.S3Options) { o.AccessKeyID = wrongID },
		"wrong secret":   func(o *objectstore.S3Options) { o.SecretAccessKey = wrongSecret },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			opts := valid
			change(&opts)
			for operation, err := range everyOperation(t.Context(), newS3(t, opts)) {
				assertFailsSafely(t, operation, err, opts)
			}
		})
	}
}

func TestS3UnreachableServer(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close() // nothing listens on its port any more
	opts := localOptions(server.URL)
	for operation, err := range everyOperation(t.Context(), newS3(t, opts)) {
		assertFailsSafely(t, operation, err, opts)
	}
}

func TestS3SilentServerTimesOut(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer server.Close()
	defer close(release)
	opts := localOptions(server.URL)
	opts.Timeout = 50 * time.Millisecond
	for operation, err := range everyOperation(t.Context(), newS3(t, opts)) {
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: err = %v, want a timeout", operation, err)
		}
	}
}

// The timeout has to cover the body too: a service can stall after it has started to answer.
func TestS3StalledBodyTimesOut(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "10")
		_, _ = io.WriteString(w, "half…")
		_ = http.NewResponseController(w).Flush()
		<-release
	}))
	defer server.Close()
	defer close(release)
	opts := localOptions(server.URL)
	opts.Timeout = 200 * time.Millisecond

	object, err := newS3(t, opts).Get(t.Context(), "key")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = object.Body.Close() }()
	if _, err := io.ReadAll(object.Body); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want a timeout", err)
	}
}

func TestS3ErrorsHideQuotedCredentials(t *testing.T) {
	opts := localOptions("")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprintf(w, "<Error><Code>AccessDenied</Code><Message>%s with %s</Message></Error>", opts.AccessKeyID, opts.SecretAccessKey)
	}))
	defer server.Close()
	opts.Endpoint = server.URL
	err := newS3(t, opts).Delete(t.Context(), "key")
	assertFailsSafely(t, "delete", err, opts)
	if err != nil && !strings.Contains(err.Error(), "[redacted] with [redacted]") {
		t.Errorf("err = %v, want the service's message without the credentials", err)
	}
}

// Some S3-compatible services reject the checksum headers the SDK sends by default.
func TestS3SendsNoOptionalChecksums(t *testing.T) {
	var header http.Header
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { header = r.Header }))
	defer server.Close()
	put(t, newS3(t, localOptions(server.URL)), "key", "hello", "text/plain")
	for name := range header {
		if lower := strings.ToLower(name); strings.Contains(lower, "checksum") || lower == "x-amz-trailer" {
			t.Errorf("sent header %s", name)
		}
	}
}

func TestS3BucketAddressing(t *testing.T) {
	for _, tt := range []struct {
		pathStyle bool
		wantHost  string
		wantPath  string
	}{
		{true, "localhost", "/bucket/key"},
		{false, "bucket.localhost", "/key"},
	} {
		var host, path string
		server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			host, _, _ = strings.Cut(r.Host, ":")
			path = r.URL.Path
		}))
		opts := localOptions(strings.Replace(server.URL, "127.0.0.1", "localhost", 1))
		opts.PathStyle = tt.pathStyle
		put(t, newS3(t, opts), "key", "hello", "text/plain")
		server.Close()
		if host != tt.wantHost || path != tt.wantPath {
			t.Errorf("path style %v: requested %s%s, want %s%s", tt.pathStyle, host, path, tt.wantHost, tt.wantPath)
		}
	}
}

func TestNewS3RejectsBadOptions(t *testing.T) {
	tests := []struct {
		name   string
		change func(*objectstore.S3Options)
		want   string
	}{
		{"no region", func(o *objectstore.S3Options) { o.Region = "" }, "region"},
		{"no bucket", func(o *objectstore.S3Options) { o.Bucket = "" }, "bucket"},
		{"no key ID", func(o *objectstore.S3Options) { o.AccessKeyID = "" }, "access key ID"},
		{"no secret", func(o *objectstore.S3Options) { o.SecretAccessKey = "" }, "secret access key"},
		{"endpoint without scheme", func(o *objectstore.S3Options) { o.Endpoint = "s3.example.com" }, "endpoint"},
		{"endpoint with a password", func(o *objectstore.S3Options) { o.Endpoint = "https://me:hunter2@example.com" }, "endpoint"},
		{"negative timeout", func(o *objectstore.S3Options) { o.Timeout = -1 }, "timeout"},
		{"no timeout for all", func(o *objectstore.S3Options) { o.Timeout = objectstore.NoTimeout }, "timeout"},
		{"negative put timeout", func(o *objectstore.S3Options) { o.PutTimeout = -2 }, "put timeout"},
		{"negative get timeout", func(o *objectstore.S3Options) { o.GetTimeout = -time.Second }, "get timeout"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := localOptions("https://s3.example.com")
			tt.change(&opts)
			_, err := objectstore.NewS3(opts)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want one about the %s", err, tt.want)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Errorf("error repeats the password: %v", err)
			}
		})
	}
}

func TestNewS3AcceptsNoTimeout(t *testing.T) {
	opts := localOptions("https://s3.example.com")
	opts.PutTimeout, opts.GetTimeout = objectstore.NoTimeout, objectstore.NoTimeout
	if _, err := objectstore.NewS3(opts); err != nil {
		t.Error(err)
	}
}

func TestS3SendsTheRange(t *testing.T) {
	var got string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Range")
		if got == "bytes=5-5" {
			w.Header().Set("Content-Range", "bytes 5-5/10")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, "5")
			return
		}
		w.Header().Set("Content-Range", "bytes 5-9/10")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(w, "56789")
	}))
	defer server.Close()
	s := newS3(t, localOptions(server.URL))
	for _, tt := range []struct {
		length int64
		want   string
	}{
		{objectstore.ToEnd, "bytes=5-"},
		{5, "bytes=5-9"},
		{1, "bytes=5-5"},
		{math.MaxInt64, "bytes=5-"}, // the last byte would overflow
	} {
		section, err := s.GetRange(t.Context(), "key", 5, tt.length)
		if err != nil {
			t.Fatal(err)
		}
		_ = section.Body.Close()
		if got != tt.want {
			t.Errorf("length %d: sent Range %q, want %q", tt.length, got, tt.want)
		}
	}
}

// A service that ignores the range sends the whole object; the driver skips what wasn't asked for.
func TestS3ServiceIgnoresTheRange(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "0123456789")
	}))
	defer server.Close()
	s := newS3(t, localOptions(server.URL))
	section, err := s.GetRange(t.Context(), "key", 3, 4)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(section.Body)
	_ = section.Body.Close()
	if err != nil || string(body) != "3456" || section.ContentRange() != "bytes 3-6/10" {
		t.Errorf("read %q (%s), err = %v", body, section.ContentRange(), err)
	}
	_, err = s.GetRange(t.Context(), "key", 10, objectstore.ToEnd)
	if rangeErr, ok := errors.AsType[*objectstore.RangeError](err); !ok || rangeErr.Size != 10 {
		t.Errorf("past the end: err = %v, want a RangeError for size 10", err)
	}
}

func TestS3UnsatisfiableRange(t *testing.T) {
	for _, withHeader := range []bool{true, false} {
		var requests []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.Method)
			if r.Method == http.MethodHead {
				w.Header().Set("Content-Length", "10")
				return
			}
			if withHeader {
				w.Header().Set("Content-Range", "bytes */10")
			}
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			_, _ = io.WriteString(w, "<Error><Code>InvalidRange</Code></Error>")
		}))
		_, err := newS3(t, localOptions(server.URL)).GetRange(t.Context(), "key", 20, 5)
		server.Close()
		rangeErr, ok := errors.AsType[*objectstore.RangeError](err)
		if !ok || rangeErr.Size != 10 || rangeErr.Offset != 20 || !errors.Is(err, objectstore.ErrRangeNotSatisfiable) {
			t.Errorf("Content-Range sent: %v: err = %v, want a RangeError for size 10", withHeader, err)
		}
		if want := map[bool]int{true: 1, false: 2}[withHeader]; len(requests) != want {
			t.Errorf("Content-Range sent: %v: requests %v", withHeader, requests)
		}
	}
}

// A 206 answer must be the range asked for, or less of it at the end of the object.
func TestS3RejectsAWrongPartialAnswer(t *testing.T) {
	tests := []struct {
		name           string
		offset, length int64
		contentRange   string
		contentLength  string // empty for none
		body           string
	}{
		{"another first byte", 2, 2, "bytes 0-1/10", "2", "01"},
		{"more than asked", 0, 2, "bytes 0-9/10", "10", "0123456789"},
		{"content length too short", 0, 4, "bytes 0-3/10", "2", "01"},
		{"content length too long", 0, 2, "bytes 0-1/10", "4", "0123"},
		{"no such range", 0, 2, "bytes 5-1/10", "2", "01"},
		{"shorter before the end", 0, 100, "bytes 0-49/1000", "50", strings.Repeat("x", 50)},
		{"shorter at the end, wrong size", 0, 100, "bytes 0-49/60", "50", strings.Repeat("x", 50)},
	}
	for _, tt := range tests {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Range", tt.contentRange)
			w.Header().Set("Content-Length", tt.contentLength)
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, tt.body)
		}))
		section, err := newS3(t, localOptions(server.URL)).GetRange(t.Context(), "key", tt.offset, tt.length)
		if err == nil {
			_ = section.Body.Close()
		}
		server.Close()
		if err == nil || errors.Is(err, objectstore.ErrRangeNotSatisfiable) || errors.Is(err, objectstore.ErrNotFound) {
			t.Errorf("%s: err = %v, want an error about the answer", tt.name, err)
		}
	}
}

// Without a Content-Length, the body is still cut at the length of the range.
func TestS3BoundsThePartialBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Range", "bytes 0-1/10")
		w.WriteHeader(http.StatusPartialContent)
		_ = http.NewResponseController(w).Flush() // no Content-Length: the body is chunked
		_, _ = io.WriteString(w, "0123456789")
	}))
	defer server.Close()
	section, err := newS3(t, localOptions(server.URL)).GetRange(t.Context(), "key", 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = section.Body.Close() }()
	if body, err := io.ReadAll(section.Body); err != nil || string(body) != "01" || section.Length != 2 {
		t.Errorf("read %q, length %d, err = %v", body, section.Length, err)
	}
}

// A body that ends before the range does is an error, not a clean end, even without a Content-Length.
func TestS3PartialBodyEndingEarly(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Range", "bytes 0-9/10")
		w.WriteHeader(http.StatusPartialContent)
		_ = http.NewResponseController(w).Flush() // chunked: ending the handler ends the body cleanly
		_, _ = io.WriteString(w, "01234")
	}))
	defer server.Close()
	section, err := newS3(t, localOptions(server.URL)).GetRange(t.Context(), "key", 0, objectstore.ToEnd)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = section.Body.Close() }()
	if body, err := io.ReadAll(section.Body); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("read %q, err = %v, want io.ErrUnexpectedEOF", body, err)
	}
}

// A service that ignores the range and doesn't say how long the object is can't be answered with a range.
func TestS3IgnoredRangeWithoutLength(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = http.NewResponseController(w).Flush()
		_, _ = io.WriteString(w, "0123456789")
	}))
	defer server.Close()
	section, err := newS3(t, localOptions(server.URL)).GetRange(t.Context(), "key", 3, 2)
	if err == nil {
		_ = section.Body.Close()
	}
	if err == nil || errors.Is(err, objectstore.ErrRangeNotSatisfiable) || errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("err = %v, want an error about the unknown length", err)
	}
}

func TestS3ErrorsHideAQuotedContentRange(t *testing.T) {
	opts := localOptions("")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Range", "bytes "+opts.SecretAccessKey)
		w.WriteHeader(http.StatusPartialContent)
	}))
	defer server.Close()
	opts.Endpoint = server.URL
	section, err := newS3(t, opts).GetRange(t.Context(), "key", 0, 2)
	if err == nil {
		_ = section.Body.Close()
	}
	assertFailsSafely(t, "get range", err, opts)
}

func TestS3SendsChecksums(t *testing.T) {
	var header http.Header
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { header = r.Header }))
	defer server.Close()
	md5Sum := md5.Sum([]byte("hello")) //nolint:gosec // Content-MD5 is part of the API under test
	// Not the content's digest, to show that the caller's is sent rather than one the SDK computes.
	shaSum := sha256.Sum256([]byte("something else"))
	err := newS3(t, localOptions(server.URL)).PutWithOptions(t.Context(), "key", strings.NewReader("hello"),
		objectstore.PutOptions{ContentType: "text/plain", MD5: md5Sum[:], SHA256: shaSum[:]})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := header.Get("Content-MD5"), base64.StdEncoding.EncodeToString(md5Sum[:]); got != want {
		t.Errorf("Content-MD5 %q, want %q", got, want)
	}
	if got, want := header.Get("X-Amz-Content-Sha256"), hex.EncodeToString(shaSum[:]); got != want {
		t.Errorf("X-Amz-Content-Sha256 %q, want %q", got, want)
	}
	if !strings.Contains(header.Get("Authorization"), "x-amz-content-sha256") {
		t.Errorf("the SHA-256 isn't signed: %s", header.Get("Authorization"))
	}
	for name := range header {
		if lower := strings.ToLower(name); strings.Contains(lower, "checksum") || lower == "x-amz-trailer" {
			t.Errorf("sent header %s, which some services reject", name)
		}
	}
}

func TestS3ChecksumMismatch(t *testing.T) {
	for _, code := range []string{"BadDigest", "XAmzContentSHA256Mismatch"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, "<Error><Code>%s</Code></Error>", code)
		}))
		sum := md5.Sum([]byte("other")) //nolint:gosec // Content-MD5 is part of the API under test
		err := newS3(t, localOptions(server.URL)).PutWithOptions(t.Context(), "key", strings.NewReader("hello"),
			objectstore.PutOptions{MD5: sum[:]})
		server.Close()
		if !errors.Is(err, objectstore.ErrChecksumMismatch) || !strings.Contains(err.Error(), code) {
			t.Errorf("%s: err = %v, want ErrChecksumMismatch", code, err)
		}
	}
}

// Uploads and downloads can be given longer than quick operations.
func TestS3TimeoutsPerOperation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, "hello")
		}
	}))
	defer server.Close()
	opts := localOptions(server.URL)
	opts.Timeout = 50 * time.Millisecond
	opts.PutTimeout = 5 * time.Second
	opts.GetTimeout = objectstore.NoTimeout
	s := newS3(t, opts)
	for operation, err := range everyOperation(t.Context(), s) {
		switch operation {
		case "put", "put with options", "get", "get range":
			if err != nil {
				t.Errorf("%s: %v", operation, err)
			}
		default:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("%s: err = %v, want a timeout", operation, err)
			}
		}
	}
}

// Without a get timeout, the caller's context ends a stalled download.
func TestS3NoGetTimeoutLeavesItToTheContext(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "10")
		_, _ = io.WriteString(w, "half…")
		_ = http.NewResponseController(w).Flush()
		<-release
	}))
	defer server.Close()
	defer close(release)
	opts := localOptions(server.URL)
	opts.Timeout = 10 * time.Millisecond
	opts.GetTimeout = objectstore.NoTimeout
	ctx, cancel := context.WithCancel(t.Context())
	object, err := newS3(t, opts).Get(ctx, "key")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = object.Body.Close() }()
	time.AfterFunc(200*time.Millisecond, cancel)
	if _, err := io.ReadAll(object.Body); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want the caller's cancellation", err)
	}
}

func localOptions(endpoint string) objectstore.S3Options {
	return objectstore.S3Options{
		Endpoint: endpoint, Region: "us-east-1", Bucket: "bucket",
		AccessKeyID: "local-key-id", SecretAccessKey: "local-secret-key", PathStyle: true,
	}
}

func everyOperation(ctx context.Context, s *objectstore.S3) map[string]error {
	sum := sha256.Sum256([]byte("hello"))
	return map[string]error{
		"check": s.Check(ctx),
		"put":   s.Put(ctx, "key", bytes.NewReader([]byte("hello")), "text/plain"),
		"put with options": s.PutWithOptions(ctx, "key", bytes.NewReader([]byte("hello")),
			objectstore.PutOptions{ContentType: "text/plain", SHA256: sum[:]}),
		"get":       errorOf(s.Get(ctx, "key")),
		"get range": errorOf(s.GetRange(ctx, "key", 1, 2)),
		"stat":      errorOf(s.Stat(ctx, "key")),
		"delete":    s.Delete(ctx, "key"),
	}
}

// assertFailsSafely checks that an operation failed for a reason other than a missing object, without repeating
// the credentials.
func assertFailsSafely(t *testing.T, operation string, err error, opts objectstore.S3Options) {
	t.Helper()
	if err == nil || errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("%s: err = %v, want a failure other than ErrNotFound", operation, err)
		return
	}
	for _, secret := range []string{opts.AccessKeyID, opts.SecretAccessKey} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("%s: error contains credentials: %v", operation, err)
		}
	}
}
