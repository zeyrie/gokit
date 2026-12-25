package objectstore

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // MD5 checks content against Content-MD5, as S3 does; it isn't used for security
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	// localMeta is the directory, inside the root, that holds the driver's own files. Keys can't start with it.
	localMeta = ".objectstore"
	// localTemp holds files being written, until they are renamed into place.
	localTemp = localMeta + "/tmp"
	// localTypes mirrors the objects' paths with files holding their content types.
	localTypes = localMeta + "/types"
	// defaultContentType is reported for a file that was put in the directory by other means than Put.
	defaultContentType = "application/octet-stream"
	// renameAttempts bounds the retries when a concurrent Delete removes a directory a Put has just created.
	renameAttempts = 5
)

// Local is a store in a directory on disk, for development and tests. It behaves like S3 for every operation:
// ranges, Stat, checksum verification on upload, and ErrNotFound.
//
// Each object is a plain file at its key below the directory, so "videos/a.mp4" is videos/a.mp4 and can be opened
// with any program. Content types are kept in a hidden directory, .objectstore, that mirrors the objects' paths.
// A file copied into the directory by other means is an object too, with the content type
// "application/octet-stream".
//
// Writes go to a temporary file that is renamed into place when complete, so a reader sees either the old object
// or the new one, never part of one. Keys can't reach outside the directory: a key must be a slash-separated
// relative path without empty, "." or ".." elements and must not start with ".objectstore", or the error wraps
// ErrInvalidKey; files are opened with os.Root, so a symbolic link inside the directory can't lead outside it
// either. Since keys are paths, "a" and "a/b" can't both hold objects, as they can in S3. Delete removes
// directories it leaves empty.
//
// Local is not for production. It has none of a storage service's durability, replication or access control,
// serves one machine only, and has no time limits of its own beyond the caller's context. Content and content
// type are two files replaced one after the other, so while the same key is being replaced a reader can briefly
// get the new content with the old content type.
type Local struct {
	dir string
}

var (
	_ Store         = (*Local)(nil)
	_ RangeReader   = (*Local)(nil)
	_ Stater        = (*Local)(nil)
	_ OptionsPutter = (*Local)(nil)
)

// NewLocal returns a store in the directory dir, creating it if needed.
func NewLocal(dir string) (*Local, error) {
	if dir == "" {
		return nil, errors.New("objectstore: the directory is required")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("objectstore: %w", err)
	}
	if err := os.MkdirAll(abs, 0o750); err != nil {
		return nil, fmt.Errorf("objectstore: %w", err)
	}
	l := &Local{dir: abs}
	if err := l.Check(context.Background()); err != nil {
		return nil, err
	}
	return l, nil
}

// Check reports whether the directory exists and the driver's own files can be written in it.
func (l *Local) Check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("objectstore: check %s: %w", l.dir, err)
	}
	root, err := os.OpenRoot(l.dir)
	if err != nil {
		return fmt.Errorf("objectstore: check: %w", err)
	}
	defer func() { _ = root.Close() }()
	for _, dir := range []string{localTemp, localTypes} {
		if err := root.MkdirAll(filepath.FromSlash(dir), 0o750); err != nil {
			return fmt.Errorf("objectstore: check %s: %w", l.dir, err)
		}
	}
	return nil
}

// Dir returns the directory's absolute path.
func (l *Local) Dir() string { return l.dir }

// Put implements Store.
func (l *Local) Put(ctx context.Context, key string, body io.ReadSeeker, contentType string) error {
	return l.PutWithOptions(ctx, key, body, PutOptions{ContentType: contentType})
}

// PutWithOptions implements OptionsPutter. It verifies every checksum in opts.
func (l *Local) PutWithOptions(ctx context.Context, key string, body io.ReadSeeker, opts PutOptions) error {
	fail := func(err error) error { return fmt.Errorf("objectstore: put %q: %w", key, err) }
	name, err := localName(key)
	if err != nil {
		return fail(err)
	}
	if err := opts.validate(); err != nil {
		return fail(err)
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	root, err := os.OpenRoot(l.dir)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = root.Close() }()

	content, err := writeTemp(ctx, root, body, opts)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = root.Remove(content) }() // fails once renamed
	contentType, err := writeTemp(ctx, root, strings.NewReader(opts.ContentType), PutOptions{})
	if err != nil {
		return fail(err)
	}
	defer func() { _ = root.Remove(contentType) }()

	if err := renameIntoPlace(root, contentType, typeName(name)); err != nil {
		return fail(err)
	}
	if err := renameIntoPlace(root, content, name); err != nil {
		return fail(err)
	}
	return nil
}

// writeTemp writes body to a new temporary file and verifies the checksums in opts. It returns the file's name.
func writeTemp(ctx context.Context, root *os.Root, body io.Reader, opts PutOptions) (_ string, err error) {
	if err := root.MkdirAll(filepath.FromSlash(localTemp), 0o750); err != nil {
		return "", err
	}
	random := make([]byte, 16)
	_, _ = rand.Read(random)
	name := filepath.Join(filepath.FromSlash(localTemp), hex.EncodeToString(random))
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer func() {
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = root.Remove(name)
		}
	}()

	type check struct {
		hash hash.Hash
		want []byte
	}
	var checks []check
	writers := []io.Writer{f}
	if opts.MD5 != nil {
		checks = append(checks, check{md5.New(), opts.MD5}) //nolint:gosec // see the import
	}
	if opts.SHA256 != nil {
		checks = append(checks, check{sha256.New(), opts.SHA256})
	}
	for _, c := range checks {
		writers = append(writers, c.hash)
	}
	if _, err := io.Copy(io.MultiWriter(writers...), contextReader{ctx: ctx, r: body}); err != nil {
		return "", err
	}
	for _, c := range checks {
		if !bytes.Equal(c.hash.Sum(nil), c.want) {
			return "", ErrChecksumMismatch
		}
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	return name, nil
}

// renameIntoPlace moves a temporary file to name, creating the directories it needs. A concurrent Delete can
// remove a directory that has just been created, because it is empty until the rename; then it is tried again.
func renameIntoPlace(root *os.Root, temp, name string) error {
	var err error
	for range renameAttempts {
		if dir := filepath.Dir(name); dir != "." {
			if err = root.MkdirAll(dir, 0o750); err != nil {
				return err
			}
		}
		if err = root.Rename(temp, name); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return err
}

// Get implements Store.
func (l *Local) Get(ctx context.Context, key string) (Object, error) {
	f, info, err := l.open(ctx, key)
	if err != nil {
		return Object{}, fmt.Errorf("objectstore: get %q: %w", key, err)
	}
	return Object{
		Body:        readCloser{Reader: contextReader{ctx: ctx, r: f}, Closer: f},
		ContentType: info.ContentType,
		Size:        info.Size,
	}, nil
}

// GetRange implements RangeReader.
func (l *Local) GetRange(ctx context.Context, key string, offset, length int64) (Section, error) {
	if err := checkRange(offset, length); err != nil {
		return Section{}, fmt.Errorf("objectstore: get range %q: %w", key, err)
	}
	f, info, err := l.open(ctx, key)
	if err != nil {
		return Section{}, fmt.Errorf("objectstore: get range %q: %w", key, err)
	}
	if offset >= info.Size {
		_ = f.Close()
		return Section{}, fmt.Errorf("objectstore: get range %q: %w", key, &RangeError{Offset: offset, Size: info.Size})
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		_ = f.Close()
		return Section{}, fmt.Errorf("objectstore: get range %q: %w", key, err)
	}
	section := Section{Offset: offset, Length: rangeEnd(offset, length, info.Size) - offset, Info: info}
	section.Body = readCloser{Reader: contextReader{ctx: ctx, r: io.LimitReader(f, section.Length)}, Closer: f}
	return section, nil
}

// Stat implements Stater.
func (l *Local) Stat(ctx context.Context, key string) (Info, error) {
	f, info, err := l.open(ctx, key)
	if err != nil {
		return Info{}, fmt.Errorf("objectstore: stat %q: %w", key, err)
	}
	_ = f.Close()
	return info, nil
}

// open opens the object under key and describes it.
func (l *Local) open(ctx context.Context, key string) (*os.File, Info, error) {
	name, err := localName(key)
	if err != nil {
		return nil, Info{}, err
	}
	if err := ctx.Err(); err != nil {
		return nil, Info{}, err
	}
	root, err := os.OpenRoot(l.dir)
	if err != nil {
		return nil, Info{}, err
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(name)
	if err != nil {
		if isMissingFile(err) {
			return nil, Info{}, ErrNotFound
		}
		return nil, Info{}, err
	}
	stat, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, Info{}, err
	}
	if !stat.Mode().IsRegular() { // e.g. the directory of "a/b" when asked for "a"
		_ = f.Close()
		return nil, Info{}, ErrNotFound
	}
	info := Info{Size: stat.Size(), ContentType: defaultContentType, ModTime: stat.ModTime()}
	if contentType, err := root.ReadFile(typeName(name)); err == nil {
		info.ContentType = string(contentType)
	} else if !isMissingFile(err) {
		_ = f.Close()
		return nil, Info{}, err
	}
	return f, info, nil
}

// Delete implements Store.
func (l *Local) Delete(ctx context.Context, key string) error {
	fail := func(err error) error { return fmt.Errorf("objectstore: delete %q: %w", key, err) }
	name, err := localName(key)
	if err != nil {
		return fail(err)
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	root, err := os.OpenRoot(l.dir)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = root.Close() }()
	for _, file := range []string{name, typeName(name)} {
		stat, err := root.Lstat(file)
		if isMissingFile(err) || err == nil && stat.IsDir() { // a directory isn't an object
			continue
		}
		if err != nil {
			return fail(err)
		}
		if err := root.Remove(file); err != nil && !isMissingFile(err) {
			return fail(err)
		}
		removeEmptyParents(root, file)
	}
	return nil
}

// removeEmptyParents removes the directories above name that are empty, up to the root or the driver's own
// directory. Symbolic links aren't followed or removed.
func removeEmptyParents(root *os.Root, name string) {
	stop := map[string]bool{".": true, localMeta: true, filepath.FromSlash(localTypes): true}
	for dir := filepath.Dir(name); !stop[dir]; dir = filepath.Dir(dir) {
		if stat, err := root.Lstat(dir); err != nil || !stat.IsDir() {
			return
		}
		if root.Remove(dir) != nil { // not empty
			return
		}
	}
}

// localName returns the file name, relative to the root, of the object under key.
func localName(key string) (string, error) {
	if key == "." || !fs.ValidPath(key) {
		return "", fmt.Errorf("%w: it must be a relative path without empty, \".\" or \"..\" elements", ErrInvalidKey)
	}
	if first, _, _ := strings.Cut(key, "/"); first == localMeta {
		return "", fmt.Errorf("%w: %s is reserved", ErrInvalidKey, localMeta)
	}
	name, err := filepath.Localize(key)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidKey, err)
	}
	return name, nil
}

// typeName returns the name of the file that holds the content type of the object in the file name.
func typeName(name string) string {
	return filepath.Join(filepath.FromSlash(localTypes), name)
}

// isMissingFile reports an error for a file that doesn't exist, or for a path through something that isn't a
// directory, which can't lead to a file either.
func isMissingFile(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// contextReader stops reading once its context ends.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
