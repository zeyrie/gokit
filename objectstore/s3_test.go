package objectstore_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/zeyrie/crowzex/pkg/objectstore"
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

// testKey returns a key no other test uses and deletes its object when the test ends.
func testKey(t *testing.T, s *objectstore.S3) string {
	t.Helper()
	key := "objectstore-test/" + uuid.NewV4().String()
	t.Cleanup(func() {
		if err := s.Delete(context.Background(), key); err != nil {
			t.Errorf("clean up %s: %v", key, err)
		}
	})
	return key
}

func put(t *testing.T, s *objectstore.S3, key, content, contentType string) {
	t.Helper()
	if err := s.Put(t.Context(), key, strings.NewReader(content), contentType); err != nil {
		t.Fatal(err)
	}
}

func TestS3RoundTrip(t *testing.T) {
	s := newS3(t, testOptions(t))
	tests := []struct {
		name, content, contentType string
	}{
		{"text", "hello", "text/plain; charset=utf-8"},
		{"empty", "", "application/octet-stream"},
		{"several megabytes", strings.Repeat("0123456789abcdef", 3<<16), "video/mp4"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key := testKey(t, s)
			put(t, s, key, tt.content, tt.contentType)

			got, err := s.Get(t.Context(), key)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(got.Body)
			if err != nil {
				t.Fatal(err)
			}
			if err := got.Body.Close(); err != nil {
				t.Error(err)
			}
			if string(body) != tt.content {
				t.Errorf("read %d bytes that differ from the %d stored", len(body), len(tt.content))
			}
			if got.ContentType != tt.contentType || got.Size != int64(len(tt.content)) {
				t.Errorf("content type %q, size %d", got.ContentType, got.Size)
			}
		})
	}
}

func TestS3PutReplaces(t *testing.T) {
	s := newS3(t, testOptions(t))
	key := testKey(t, s)
	put(t, s, key, "first", "text/plain")
	put(t, s, key, "second", "text/markdown")

	got, err := s.Get(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = got.Body.Close() }()
	if body, _ := io.ReadAll(got.Body); string(body) != "second" || got.ContentType != "text/markdown" {
		t.Errorf("got %q as %q", body, got.ContentType)
	}
}

func TestS3PutStartsAtTheCurrentPosition(t *testing.T) {
	s := newS3(t, testOptions(t))
	key := testKey(t, s)
	body := strings.NewReader("skipped, stored")
	if _, err := body.Seek(9, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(t.Context(), key, body, "text/plain"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = got.Body.Close() }()
	if stored, _ := io.ReadAll(got.Body); string(stored) != "stored" || got.Size != 6 {
		t.Errorf("stored %q with size %d", stored, got.Size)
	}
}

func TestS3MissingObject(t *testing.T) {
	s := newS3(t, testOptions(t))
	if _, err := s.Get(t.Context(), testKey(t, s)); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestS3DeleteTwice(t *testing.T) {
	s := newS3(t, testOptions(t))
	key := testKey(t, s)
	put(t, s, key, "hello", "text/plain")
	for range 2 {
		if err := s.Delete(t.Context(), key); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Get(t.Context(), key); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("after deleting: err = %v, want ErrNotFound", err)
	}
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
	if _, err := newS3(t, opts).Get(t.Context(), "key"); err == nil || errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("err = %v, want an error other than ErrNotFound", err)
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

func localOptions(endpoint string) objectstore.S3Options {
	return objectstore.S3Options{
		Endpoint: endpoint, Region: "us-east-1", Bucket: "bucket",
		AccessKeyID: "local-key-id", SecretAccessKey: "local-secret-key", PathStyle: true,
	}
}

func everyOperation(ctx context.Context, s *objectstore.S3) map[string]error {
	_, getErr := s.Get(ctx, "key")
	return map[string]error{
		"check":  s.Check(ctx),
		"put":    s.Put(ctx, "key", bytes.NewReader([]byte("hello")), "text/plain"),
		"get":    getErr,
		"delete": s.Delete(ctx, "key"),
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
