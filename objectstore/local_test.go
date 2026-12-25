package objectstore_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	conformance{store: newLocal(t), verifiesSHA256: true}.run(t)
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
	content, err := os.ReadFile(filepath.Join(l.Dir(), "videos", "a.mp4"))
	if err != nil || string(content) != "movie" {
		t.Errorf("file holds %q, err = %v", content, err)
	}
	// A file put there by other means is an object too.
	if err := os.WriteFile(filepath.Join(l.Dir(), "copied"), []byte("data"), 0o600); err != nil {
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
		".objectstore/types/x", ".objectstore",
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
	if err := os.Symlink(outside, filepath.Join(l.Dir(), "dirlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(l.Dir(), "filelink")); err != nil {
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
	if err := os.Symlink("target", filepath.Join(l.Dir(), "insidelink")); err != nil {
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
	entries, err := os.ReadDir(filepath.Join(l.Dir(), ".objectstore", "tmp"))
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
	if _, err := os.Stat(filepath.Join(l.Dir(), "a", "b")); !errors.Is(err, os.ErrNotExist) {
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
