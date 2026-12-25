package objectstore_test

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // Content-MD5 is part of the API under test
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/zeyrie/gokit/objectstore"
)

// fullStore is what every driver implements.
type fullStore interface {
	objectstore.Store
	objectstore.RangeReader
	objectstore.Stater
	objectstore.OptionsPutter
}

// conformance runs the same tests against every driver, so they can't drift apart. Every key it uses starts with
// a prefix of its own, and every object it stores is deleted at the end.
type conformance struct {
	store fullStore
	// verifiesSHA256 is false for a service that accepts a signed SHA-256 without checking the content against it.
	verifiesSHA256 bool
	// rounds is how often the concurrency tests repeat what they do.
	rounds int
}

func (c conformance) run(t *testing.T) {
	prefix := "objectstore-test/" + uuid.NewV4().String() + "/"
	tests := []struct {
		name string
		test func(t *testing.T, s fullStore, key func(string) string)
	}{
		{"RoundTrip", testRoundTrip},
		{"PutReplaces", testPutReplaces},
		{"PutStartsAtTheCurrentPosition", testPutStartsAtTheCurrentPosition},
		{"Missing", testMissing},
		{"DeleteTwice", testDeleteTwice},
		{"Stat", testStat},
		{"Ranges", testRanges},
		{"RangePastTheEnd", testRangePastTheEnd},
		{"InvalidRanges", testInvalidRanges},
		{"LargeRange", testLargeRange},
		{"Checksums", c.testChecksums},
		{"NestedKeys", testNestedKeys},
		{"ConcurrentReplace", testConcurrentReplace},
		{"PutDuringDelete", c.testPutDuringDelete},
		{"ConcurrentPutPairs", c.testConcurrentPutPairs},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key := func(name string) string {
				k := prefix + t.Name() + "/" + name
				t.Cleanup(func() {
					if err := c.store.Delete(context.Background(), k); err != nil {
						t.Errorf("clean up %s: %v", k, err)
					}
				})
				return k
			}
			tt.test(t, c.store, key)
		})
	}
}

func put(t *testing.T, s objectstore.Store, key, content, contentType string) {
	t.Helper()
	if err := s.Put(t.Context(), key, strings.NewReader(content), contentType); err != nil {
		t.Fatal(err)
	}
}

// read returns the content of the object under key and its content type.
func read(t *testing.T, s objectstore.Store, key string) (content, contentType string) {
	t.Helper()
	object, err := s.Get(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = object.Body.Close() }()
	body, err := io.ReadAll(object.Body)
	if err != nil {
		t.Fatal(err)
	}
	if object.Size != int64(len(body)) {
		t.Errorf("size %d, read %d bytes", object.Size, len(body))
	}
	return string(body), object.ContentType
}

func testRoundTrip(t *testing.T, s fullStore, key func(string) string) {
	tests := []struct {
		name, content, contentType string
	}{
		{"text", "hello", "text/plain; charset=utf-8"},
		{"empty", "", "application/octet-stream"},
		{"several megabytes", strings.Repeat("0123456789abcdef", 3<<16), "video/mp4"},
	}
	for _, tt := range tests {
		k := key(tt.name)
		put(t, s, k, tt.content, tt.contentType)
		content, contentType := read(t, s, k)
		if content != tt.content {
			t.Errorf("%s: read %d bytes that differ from the %d stored", tt.name, len(content), len(tt.content))
		}
		if contentType != tt.contentType {
			t.Errorf("%s: content type %q", tt.name, contentType)
		}
	}
}

func testPutReplaces(t *testing.T, s fullStore, key func(string) string) {
	k := key("object")
	put(t, s, k, "first", "text/plain")
	put(t, s, k, "second", "text/markdown")
	if content, contentType := read(t, s, k); content != "second" || contentType != "text/markdown" {
		t.Errorf("got %q as %q", content, contentType)
	}
}

func testPutStartsAtTheCurrentPosition(t *testing.T, s fullStore, key func(string) string) {
	k := key("object")
	body := strings.NewReader("skipped, stored")
	if _, err := body.Seek(9, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(t.Context(), k, body, "text/plain"); err != nil {
		t.Fatal(err)
	}
	if content, _ := read(t, s, k); content != "stored" {
		t.Errorf("stored %q", content)
	}
}

func testMissing(t *testing.T, s fullStore, key func(string) string) {
	k := key("missing")
	if _, err := s.Get(t.Context(), k); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("Get: err = %v, want ErrNotFound", err)
	}
	if _, err := s.GetRange(t.Context(), k, 0, objectstore.ToEnd); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("GetRange: err = %v, want ErrNotFound", err)
	}
	if _, err := s.Stat(t.Context(), k); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("Stat: err = %v, want ErrNotFound", err)
	}
}

func testDeleteTwice(t *testing.T, s fullStore, key func(string) string) {
	k := key("object")
	put(t, s, k, "hello", "text/plain")
	for range 2 {
		if err := s.Delete(t.Context(), k); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Get(t.Context(), k); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("after deleting: err = %v, want ErrNotFound", err)
	}
}

func testStat(t *testing.T, s fullStore, key func(string) string) {
	k := key("object")
	// S3 keeps modification times to the second, and the service's clock may differ a little from ours.
	before := time.Now().Add(-5 * time.Second)
	put(t, s, k, "hello", "text/plain")
	after := time.Now().Add(5 * time.Second)
	info, err := s.Stat(t.Context(), k)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size != 5 || info.ContentType != "text/plain" {
		t.Errorf("size %d, content type %q", info.Size, info.ContentType)
	}
	if info.ModTime.Before(before) || info.ModTime.After(after) {
		t.Errorf("modification time %v, want between %v and %v", info.ModTime, before, after)
	}
}

func testRanges(t *testing.T, s fullStore, key func(string) string) {
	const content = "0123456789"
	k := key("object")
	put(t, s, k, content, "text/plain")
	tests := []struct {
		offset, length int64
		want           string
		contentRange   string
	}{
		{0, 1, "0", "bytes 0-0/10"},
		{0, objectstore.ToEnd, content, "bytes 0-9/10"},
		{3, 4, "3456", "bytes 3-6/10"},
		{9, objectstore.ToEnd, "9", "bytes 9-9/10"},
		{9, 1, "9", "bytes 9-9/10"},
		{8, 5, "89", "bytes 8-9/10"},          // cut short at the end
		{0, 1 << 40, content, "bytes 0-9/10"}, // far past the end
	}
	for _, tt := range tests {
		section, err := s.GetRange(t.Context(), k, tt.offset, tt.length)
		if err != nil {
			t.Errorf("offset %d, length %d: %v", tt.offset, tt.length, err)
			continue
		}
		body, err := io.ReadAll(section.Body)
		_ = section.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != tt.want || section.Offset != tt.offset || section.Length != int64(len(tt.want)) ||
			section.Size != 10 || section.ContentType != "text/plain" || section.ContentRange() != tt.contentRange {
			t.Errorf("offset %d, length %d: read %q, section %+v (%s), want %q (%s)",
				tt.offset, tt.length, body, section, section.ContentRange(), tt.want, tt.contentRange)
		}
		if section.ModTime.IsZero() {
			t.Errorf("offset %d, length %d: no modification time", tt.offset, tt.length)
		}
	}
}

func testRangePastTheEnd(t *testing.T, s fullStore, key func(string) string) {
	full, empty := key("full"), key("empty")
	put(t, s, full, "0123456789", "text/plain")
	put(t, s, empty, "", "text/plain")
	tests := []struct {
		key            string
		offset, length int64
		size           int64
	}{
		{full, 10, 1, 10},
		{full, 10, objectstore.ToEnd, 10},
		{full, 1000, 5, 10},
		{empty, 0, objectstore.ToEnd, 0},
		{empty, 0, 1, 0},
	}
	for _, tt := range tests {
		section, err := s.GetRange(t.Context(), tt.key, tt.offset, tt.length)
		if err == nil {
			_ = section.Body.Close()
		}
		rangeErr, ok := errors.AsType[*objectstore.RangeError](err)
		if !ok || !errors.Is(err, objectstore.ErrRangeNotSatisfiable) {
			t.Errorf("size %d, offset %d, length %d: err = %v, want a RangeError", tt.size, tt.offset, tt.length, err)
			continue
		}
		if rangeErr.Offset != tt.offset || rangeErr.Size != tt.size {
			t.Errorf("size %d, offset %d: %+v", tt.size, tt.offset, rangeErr)
		}
	}
}

func testInvalidRanges(t *testing.T, s fullStore, key func(string) string) {
	k := key("object")
	put(t, s, k, "0123456789", "text/plain")
	for _, r := range [][2]int64{{-1, 1}, {0, 0}, {0, -2}, {-5, objectstore.ToEnd}} {
		section, err := s.GetRange(t.Context(), k, r[0], r[1])
		if err == nil {
			_ = section.Body.Close()
		}
		if err == nil || errors.Is(err, objectstore.ErrRangeNotSatisfiable) || errors.Is(err, objectstore.ErrNotFound) {
			t.Errorf("offset %d, length %d: err = %v, want an invalid range", r[0], r[1], err)
		}
	}
}

func testLargeRange(t *testing.T, s fullStore, key func(string) string) {
	k := key("object")
	content := bytes.Repeat([]byte("0123456789abcdef"), 1<<18) // 4 MiB
	if err := s.Put(t.Context(), k, bytes.NewReader(content), "video/mp4"); err != nil {
		t.Fatal(err)
	}
	const offset, length = 3<<20 + 7, 100_000
	section, err := s.GetRange(t.Context(), k, offset, length)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = section.Body.Close() }()
	body, err := io.ReadAll(section.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(body, content[offset:offset+length]) || section.Size != int64(len(content)) {
		t.Errorf("read %d bytes, size %d", len(body), section.Size)
	}
}

func (c conformance) testChecksums(t *testing.T, s fullStore, key func(string) string) {
	const content = "checked content"
	md5Sum := md5.Sum([]byte(content)) //nolint:gosec // see the import
	shaSum := sha256.Sum256([]byte(content))
	wrongMD5 := md5.Sum([]byte("other")) //nolint:gosec // see the import
	wrongSHA := sha256.Sum256([]byte("other"))

	putWith := func(k string, opts objectstore.PutOptions) error {
		return s.PutWithOptions(t.Context(), k, strings.NewReader(content), opts)
	}
	t.Run("match", func(t *testing.T) {
		for name, opts := range map[string]objectstore.PutOptions{
			"md5":    {ContentType: "text/plain", MD5: md5Sum[:]},
			"sha256": {ContentType: "text/plain", SHA256: shaSum[:]},
			"both":   {ContentType: "text/plain", MD5: md5Sum[:], SHA256: shaSum[:]},
			"none":   {ContentType: "text/plain"},
		} {
			k := key("match-" + name)
			if err := putWith(k, opts); err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			if got, contentType := read(t, s, k); got != content || contentType != "text/plain" {
				t.Errorf("%s: stored %q as %q", name, got, contentType)
			}
		}
	})
	t.Run("mismatch", func(t *testing.T) {
		cases := map[string]objectstore.PutOptions{
			"md5":            {MD5: wrongMD5[:]},
			"md5 with sha":   {MD5: wrongMD5[:], SHA256: shaSum[:]},
			"sha256":         {SHA256: wrongSHA[:]},
			"sha256 with md": {MD5: md5Sum[:], SHA256: wrongSHA[:]},
		}
		if !c.verifiesSHA256 {
			delete(cases, "sha256")
			delete(cases, "sha256 with md")
		}
		for name, opts := range cases {
			k := key("mismatch-" + name)
			put(t, s, k, "earlier", "text/plain")
			opts.ContentType = "application/octet-stream"
			if err := putWith(k, opts); !errors.Is(err, objectstore.ErrChecksumMismatch) {
				t.Errorf("%s: err = %v, want ErrChecksumMismatch", name, err)
			}
			if got, contentType := read(t, s, k); got != "earlier" || contentType != "text/plain" {
				t.Errorf("%s: the earlier object became %q as %q", name, got, contentType)
			}
			fresh := key("mismatch-fresh-" + name)
			_ = putWith(fresh, opts)
			if _, err := s.Stat(t.Context(), fresh); !errors.Is(err, objectstore.ErrNotFound) {
				t.Errorf("%s: a new object was stored anyway: %v", name, err)
			}
		}
	})
	t.Run("malformed", func(t *testing.T) {
		for name, opts := range map[string]objectstore.PutOptions{
			"md5 as hex":    {MD5: []byte("9e107d9d372bb6826bd81d3542a419d6")},
			"short sha256":  {SHA256: shaSum[:31]},
			"empty md5":     {MD5: []byte{}},
			"sha256 as md5": {MD5: shaSum[:]},
		} {
			err := putWith(key("malformed-"+strings.ReplaceAll(name, " ", "-")), opts)
			if err == nil || errors.Is(err, objectstore.ErrChecksumMismatch) {
				t.Errorf("%s: err = %v, want an error about the digest", name, err)
			}
		}
	})
}

func testNestedKeys(t *testing.T, s fullStore, key func(string) string) {
	a, b := key("dir/sub/a"), key("dir/sub/b")
	put(t, s, a, "a", "text/plain")
	put(t, s, b, "b", "text/plain")
	if err := s.Delete(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	if content, _ := read(t, s, b); content != "b" {
		t.Errorf("read %q", content)
	}
	// What is a directory on disk is not an object.
	if _, err := s.Stat(t.Context(), key("dir/sub")); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("Stat of the prefix: err = %v, want ErrNotFound", err)
	}
	if err := s.Delete(t.Context(), key("dir")); err != nil {
		t.Errorf("Delete of the prefix: %v", err)
	}
	if content, _ := read(t, s, b); content != "b" {
		t.Errorf("after deleting the prefix, read %q", content)
	}
}

// A reader sees the old object or the new one, never part of one.
func testConcurrentReplace(t *testing.T, s fullStore, key func(string) string) {
	k := key("object")
	versions := []string{strings.Repeat("a", 256<<10), strings.Repeat("b", 256<<10)}
	put(t, s, k, versions[0], "text/plain")
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range 10 {
			if err := s.Put(t.Context(), k, strings.NewReader(versions[i%2]), "text/plain"); err != nil {
				t.Error(err)
				return
			}
		}
	})
	for range 10 {
		if content, _ := read(t, s, k); content != versions[0] && content != versions[1] {
			t.Errorf("read %d bytes of a mix", len(content))
		}
	}
	wg.Wait()
}

// Puts and Deletes of different keys under one prefix don't disturb each other, although on disk they create and
// remove the same directories.
func (c conformance) testPutDuringDelete(t *testing.T, s fullStore, key func(string) string) {
	prefix := key("p") + "/q/"
	var failures atomic.Int64
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Go(func() {
			for i := range c.rounds {
				k := fmt.Sprintf("%s%d-%d", prefix, g, i)
				if err := s.Put(t.Context(), k, strings.NewReader("x"), "text/plain"); err != nil {
					failures.Add(1)
					t.Logf("put: %v", err)
				}
				if err := s.Delete(t.Context(), k); err != nil {
					failures.Add(1)
					t.Logf("delete: %v", err)
				}
			}
		})
	}
	wg.Wait()
	if n := failures.Load(); n > 0 {
		t.Errorf("%d of %d operations failed", n, 4*2*c.rounds)
	}
}

// Content and content type are stored as a pair: after concurrent Puts of one key, and for every reader in the
// meantime, they come from the same Put.
func (c conformance) testConcurrentPutPairs(t *testing.T, s fullStore, key func(string) string) {
	pairs := map[string]string{"text/a": "aaaa", "text/b": "bbbbbbbb"}
	check := func(k, when string) {
		object, err := s.Get(t.Context(), k)
		if err != nil {
			t.Errorf("%s: %v", when, err)
			return
		}
		body, err := io.ReadAll(object.Body)
		_ = object.Body.Close()
		if err != nil {
			t.Errorf("%s: %v", when, err)
		} else if pairs[object.ContentType] != string(body) {
			t.Errorf("%s: content %q with content type %q", when, body, object.ContentType)
		}
	}
	for i := range c.rounds {
		k := key(fmt.Sprintf("pair-%d", i))
		put(t, s, k, pairs["text/a"], "text/a")
		var wg sync.WaitGroup
		for contentType, content := range pairs {
			wg.Go(func() {
				if err := s.Put(t.Context(), k, strings.NewReader(content), contentType); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Go(func() { check(k, "while putting") })
		wg.Wait()
		check(k, "after putting")
	}
}
