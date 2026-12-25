package objectstore_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeyrie/gokit/objectstore"
)

func newLocal(t *testing.T) *objectstore.Local {
	t.Helper()
	l, err := objectstore.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// TestLocalConformance runs the tests every driver has to pass.
func TestLocalConformance(t *testing.T) {
	conformance{store: newLocal(t), verifiesSHA256: true, rounds: 300}.run(t)
}

func TestNewLocal(t *testing.T) {
	if _, err := objectstore.NewLocal(""); err == nil {
		t.Error("no directory: err = nil")
	}
	dir := filepath.Join(t.TempDir(), "new", "store")
	l, err := objectstore.NewLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if l.Dir() != dir {
		t.Errorf("Dir() = %q, want %q", l.Dir(), dir)
	}
	if err := l.Check(t.Context()); err != nil {
		t.Error(err)
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := objectstore.NewLocal(file); err == nil {
		t.Error("a file as the directory: err = nil")
	}
}

func TestLocalObjectsArePlainFiles(t *testing.T) {
	l := newLocal(t)
	put(t, l, "videos/a.mp4", "movie", "video/mp4")
	content, err := os.ReadFile(filepath.Join(l.Dir(), "objects", "videos", "a.mp4"))
	if err != nil || string(content) != "movie" {
		t.Errorf("file holds %q, err = %v", content, err)
	}
	// A file put there by other means is an object too.
	if err := os.WriteFile(filepath.Join(l.Dir(), "objects", "copied"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, contentType := read(t, l, "copied"); got != "data" || contentType != "application/octet-stream" {
		t.Errorf("copied file: %q as %q", got, contentType)
	}
}

func TestLocalRejectsKeysOutsideTheDirectory(t *testing.T) {
	outside := t.TempDir()
	l, err := objectstore.NewLocal(filepath.Join(outside, "store"))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"", ".", "..", "../escaped", "a/../../escaped", "a/../b", "/etc/passwd", "a//b", "a/", "./a",
		"../meta/x", "../tmp/x", strings.Repeat("a", 300), "dir/" + strings.Repeat("ä", 300),
	} {
		for operation, err := range map[string]error{
			"put":       l.Put(t.Context(), key, strings.NewReader("x"), "text/plain"),
			"get":       errorOf(l.Get(t.Context(), key)),
			"get range": errorOf(l.GetRange(t.Context(), key, 0, 1)),
			"stat":      errorOf(l.Stat(t.Context(), key)),
			"delete":    l.Delete(t.Context(), key),
		} {
			if !errors.Is(err, objectstore.ErrInvalidKey) {
				t.Errorf("%s %q: err = %v, want ErrInvalidKey", operation, key, err)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "escaped")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a file was written outside the directory: %v", err)
	}
}

// A symbolic link inside the directory can't lead outside it, for reading or for writing.
func TestLocalSymlinksStayInside(t *testing.T) {
	l := newLocal(t)
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(l.Dir(), "objects", "dirlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(l.Dir(), "objects", "filelink")); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"dirlink/secret", "filelink"} {
		object, err := l.Get(t.Context(), key)
		if err == nil {
			_ = object.Body.Close()
			t.Errorf("get %q: read a file outside the directory", key)
		}
		if _, err := l.Stat(t.Context(), key); err == nil {
			t.Errorf("stat %q: described a file outside the directory", key)
		}
	}
	if err := l.Put(t.Context(), "dirlink/new", strings.NewReader("x"), "text/plain"); err == nil {
		t.Error("put through a link: err = nil")
	}
	if _, err := os.Stat(filepath.Join(outside, "new")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a file was written outside the directory: %v", err)
	}
	// Deleting the link removes the link, not what it points to.
	if err := l.Delete(t.Context(), "filelink"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(secret); err != nil {
		t.Errorf("the file the link pointed to: %v", err)
	}

	// A link to a file inside the directory works.
	put(t, l, "target", "inside", "text/plain")
	if err := os.Symlink("target", filepath.Join(l.Dir(), "objects", "insidelink")); err != nil {
		t.Fatal(err)
	}
	if content, _ := read(t, l, "insidelink"); content != "inside" {
		t.Errorf("read %q through a link inside the directory", content)
	}
}

func TestLocalLeavesNoTemporaryFiles(t *testing.T) {
	l := newLocal(t)
	put(t, l, "a", "content", "text/plain")
	wrong := sha256.Sum256([]byte("other"))
	err := l.PutWithOptions(t.Context(), "b", strings.NewReader("content"), objectstore.PutOptions{SHA256: wrong[:]})
	if !errors.Is(err, objectstore.ErrChecksumMismatch) {
		t.Fatalf("err = %v, want ErrChecksumMismatch", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := l.Put(ctx, "c", strings.NewReader("content"), "text/plain"); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled put: err = %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(l.Dir(), "tmp"))
	if err != nil || len(entries) != 0 {
		t.Errorf("temporary files: %v, err = %v", entries, err)
	}
}

func TestLocalDeleteRemovesEmptyDirectories(t *testing.T) {
	l := newLocal(t)
	put(t, l, "a/b/c", "nested", "text/plain")
	put(t, l, "a/kept", "kept", "text/plain")
	if err := l.Delete(t.Context(), "a/b/c"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(l.Dir(), "objects", "a", "b")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a/b is still there: %v", err)
	}
	if err := l.Delete(t.Context(), "a/kept"); err != nil {
		t.Fatal(err)
	}
	// "a" was a directory, and can now hold an object, as it could in S3.
	put(t, l, "a", "flat", "text/plain")
	if content, _ := read(t, l, "a"); content != "flat" {
		t.Errorf("read %q", content)
	}
}

func TestLocalKeyAndPrefixCollide(t *testing.T) {
	l := newLocal(t)
	put(t, l, "a", "file", "text/plain")
	if err := l.Put(t.Context(), "a/b", strings.NewReader("x"), "text/plain"); err == nil {
		t.Error("put under a key that holds an object: err = nil")
	}
	if content, _ := read(t, l, "a"); content != "file" {
		t.Errorf("read %q", content)
	}
	if _, err := l.Stat(t.Context(), "a/b"); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("stat under an object: err = %v, want ErrNotFound", err)
	}
}

func TestLocalHonoursTheContext(t *testing.T) {
	l := newLocal(t)
	put(t, l, "a", "content", "text/plain")
	ctx, cancel := context.WithCancel(t.Context())
	object, err := l.Get(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = object.Body.Close() }()
	cancel()
	if _, err := io.ReadAll(object.Body); !errors.Is(err, context.Canceled) {
		t.Errorf("reading after cancel: err = %v", err)
	}
	for operation, err := range map[string]error{
		"get":       errorOf(l.Get(ctx, "a")),
		"get range": errorOf(l.GetRange(ctx, "a", 0, 1)),
		"stat":      errorOf(l.Stat(ctx, "a")),
		"delete":    l.Delete(ctx, "a"),
		"check":     l.Check(ctx),
	} {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%s: err = %v", operation, err)
		}
	}
}

// No key reaches the driver's own files, whatever its case or spelling: they aren't below the objects.
func TestLocalBookkeepingIsUnreachable(t *testing.T) {
	l := newLocal(t)
	put(t, l, "k", "content", "text/plain")
	keys := []string{"meta/k", "tmp", "objects/k"}
	for _, prefix := range []string{".objectstore", ".OBJECTSTORE", ".objectſtore", ".ObjectStore", "META", "Meta", "TMP"} {
		keys = append(keys, prefix+"/types/k", prefix+"/k", prefix+"/tmp", prefix)
	}
	for _, k := range keys {
		if info, err := l.Stat(t.Context(), k); !errors.Is(err, objectstore.ErrNotFound) {
			t.Errorf("stat %q: %+v, err = %v, want ErrNotFound", k, info, err)
		}
	}
	// Writing and deleting under those keys leaves the object and its content type alone.
	for _, k := range keys {
		if err := l.Put(t.Context(), k+"/x", strings.NewReader("other"), "text/other"); err != nil {
			t.Errorf("put %q: %v", k+"/x", err)
		}
		if err := l.Delete(t.Context(), k+"/x"); err != nil {
			t.Errorf("delete %q: %v", k+"/x", err)
		}
		if err := l.Delete(t.Context(), k); err != nil {
			t.Errorf("delete %q: %v", k, err)
		}
	}
	if content, contentType := read(t, l, "k"); content != "content" || contentType != "text/plain" {
		t.Errorf("the object became %q as %q", content, contentType)
	}
	entries, err := os.ReadDir(filepath.Join(l.Dir(), "tmp"))
	if err != nil || len(entries) != 0 {
		t.Errorf("temporary files: %v, err = %v", entries, err)
	}
}

// caseInsensitive reports whether dir is on a file system that ignores case, as macOS's usually does.
func caseInsensitive(t *testing.T, dir string) bool {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "CaseProbe"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(dir, "caseprobe"))
	_ = os.Remove(filepath.Join(dir, "CaseProbe"))
	return err == nil
}

// On a file system that ignores case, keys that differ only by case are one object, with one content type, even
// when they are put at the same time.
func TestLocalCaseVariantKeys(t *testing.T) {
	l := newLocal(t)
	if !caseInsensitive(t, l.Dir()) {
		t.Skip("the file system distinguishes case")
	}
	put(t, l, "Videos/Clip", "first", "text/first")
	put(t, l, "videos/clip", "second", "text/second")
	if content, contentType := read(t, l, "VIDEOS/CLIP"); content != "second" || contentType != "text/second" {
		t.Errorf("read %q as %q", content, contentType)
	}
	pairs := map[string]string{"text/a": "aaaa", "text/b": "bbbbbbbb"}
	variants := map[string]string{"text/a": "Pair/Key", "text/b": "pair/KEY"}
	for range 200 {
		var wg sync.WaitGroup
		for contentType, content := range pairs {
			wg.Go(func() {
				if err := l.Put(t.Context(), variants[contentType], strings.NewReader(content), contentType); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if content, contentType := read(t, l, "pair/key"); pairs[contentType] != content {
			t.Fatalf("content %q with content type %q", content, contentType)
		}
	}
	if err := l.Delete(t.Context(), "PAIR/key"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Stat(t.Context(), "Pair/Key"); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("after deleting a variant: err = %v, want ErrNotFound", err)
	}
}

// A Put whose content can't be stored leaves nothing behind that blocks later Puts.
func TestLocalFailedPutLeavesNoContentType(t *testing.T) {
	l := newLocal(t)
	// A file put there by other means, without a content type, where the next Put needs a directory.
	if err := os.WriteFile(filepath.Join(l.Dir(), "objects", "a"), []byte("copied"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := l.Put(t.Context(), "a/b", strings.NewReader("x"), "text/plain"); err == nil {
		t.Fatal("put under a file: err = nil")
	}
	if _, contentType := read(t, l, "a"); contentType != "application/octet-stream" {
		t.Errorf("the copied file has content type %q", contentType)
	}
	if err := l.Delete(t.Context(), "a"); err != nil {
		t.Fatal(err)
	}
	put(t, l, "a", "flat", "text/flat")
	if content, contentType := read(t, l, "a"); content != "flat" || contentType != "text/flat" {
		t.Errorf("read %q as %q", content, contentType)
	}
}

// Temporary files left by a process that ended mid-Put are removed once they are old.
func TestNewLocalRemovesOldTemporaryFiles(t *testing.T) {
	l := newLocal(t)
	tmp := filepath.Join(l.Dir(), "tmp")
	old, fresh := filepath.Join(tmp, "old"), filepath.Join(tmp, "fresh")
	for _, name := range []string{old, fresh} {
		if err := os.WriteFile(name, []byte("partial"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	long := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(old, long, long); err != nil {
		t.Fatal(err)
	}
	if _, err := objectstore.NewLocal(l.Dir()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("old temporary file: %v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("fresh temporary file: %v", err)
	}
}

// A section whose file is cut short by other means while it is read ends with an error, not a clean end.
func TestLocalSectionEndingEarly(t *testing.T) {
	l := newLocal(t)
	put(t, l, "a", "0123456789", "text/plain")
	section, err := l.GetRange(t.Context(), "a", 2, 6)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = section.Body.Close() }()
	if err := os.Truncate(filepath.Join(l.Dir(), "objects", "a"), 4); err != nil {
		t.Fatal(err)
	}
	if body, err := io.ReadAll(section.Body); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("read %q, err = %v, want io.ErrUnexpectedEOF", body, err)
	}
}

// errorOf returns the error of a call that also returns a value, closing the value's body if it has one.
func errorOf[T any](value T, err error) error {
	switch v := any(value).(type) {
	case objectstore.Object:
		if v.Body != nil {
			_ = v.Body.Close()
		}
	case objectstore.Section:
		if v.Body != nil {
			_ = v.Body.Close()
		}
	}
	return err
}
