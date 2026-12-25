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
	"sync"
	"syscall"
	"time"
)

const (
	// localObjects, localMeta and localTemp are the directories, side by side in the store's directory, that hold
	// the objects, their content types (at the same paths as the objects), and files being written. Each is
	// opened as an os.Root of its own, so no key can name a file outside the objects.
	localObjects = "objects"
	localMeta    = "meta"
	localTemp    = "tmp"
	// defaultContentType is reported for a file that was put among the objects by other means than Put.
	defaultContentType = "application/octet-stream"
	// staleTemp is the age after which NewLocal removes a temporary file. A file being written gets a new
	// modification time with every write, and is renamed right after its last one, so only a Put whose body has
	// sent nothing for this long can lose its file; that Put then fails, without storing anything.
	staleTemp = 24 * time.Hour
)

// Local is a store in a directory on disk, for development and tests. It has the same semantics as S3 for
// Put, Get, GetRange, Stat and Delete, including checksum verification on upload and ErrNotFound, with the
// differences about keys below.
//
// The directory holds three directories: objects, with each object as a plain file at its key's path (the
// object "videos/a.mp4" is objects/videos/a.mp4 below Dir and can be opened with any program); meta, with the
// content types; and tmp, for files being written. A file copied into objects by other means is an object too,
// with the content type "application/octet-stream".
//
// Keys are paths below objects, which makes them differ from S3 keys:
//
//   - A key must be a slash-separated relative path without empty, "." or ".." elements, and each element must
//     fit the file system's limit on names (usually 255 bytes or characters); otherwise the error wraps ErrInvalidKey. A key
//     that is valid on Unix may be invalid on Windows, e.g. one containing a backslash or a colon.
//   - "a" and "a/b" can't both hold objects.
//   - On a file system that ignores case or normalises Unicode, as macOS's usually does, keys that differ only
//     in case or normalisation ("Clip" and "clip") are the same object.
//
// Every file is opened through os.Root, so neither ".." nor a symbolic link inside objects can lead outside it;
// a link to a file inside objects works.
//
// Writes go to a temporary file that is renamed into place when complete. The content and its content type are
// renamed together while the store holds a lock that its readers also take, so a reader sees an object's content
// and content type from the same Put, the old one or the new one, never part of one. (Should storing the content
// type fail after the content, Put returns an error and the object reads as "application/octet-stream".) Delete
// removes directories it leaves empty, under the same lock. Two cases fall outside this: if the process dies
// between the two renames, the new content keeps the previous content type until the next Put of its key; and a
// symbolic link to a directory, placed inside objects by other means, splits the content of the objects below it
// from their content types, which stay at the link's own path in meta.
//
// Local is not for production. It has none of a storage service's durability, replication or access control,
// serves one machine only, and has no time limits of its own beyond the caller's context. Its lock is held in
// memory: use one Local per directory, as two Locals or two processes writing to one directory don't coordinate.
type Local struct {
	dir string
	// mu is held to change the objects or meta directories (Put's renames, Delete) and shared to read an
	// object's content and content type together.
	mu sync.RWMutex
}

var (
	_ Store         = (*Local)(nil)
	_ RangeReader   = (*Local)(nil)
	_ Stater        = (*Local)(nil)
	_ OptionsPutter = (*Local)(nil)
)

// NewLocal returns a store in the directory dir, creating it and the directories inside it if needed. It removes
// temporary files that a Put left behind more than a day ago, e.g. when its process ended.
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
	if err := l.removeStaleTemp(); err != nil {
		return nil, fmt.Errorf("objectstore: %w", err)
	}
	return l, nil
}

// Check reports whether the directory exists and the directories inside it are there or can be created.
func (l *Local) Check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("objectstore: check %s: %w", l.dir, err)
	}
	root, err := os.OpenRoot(l.dir)
	if err != nil {
		return fmt.Errorf("objectstore: check: %w", err)
	}
	defer func() { _ = root.Close() }()
	for _, dir := range []string{localObjects, localMeta, localTemp} {
		if err := root.Mkdir(dir, 0o750); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("objectstore: check %s: %w", l.dir, err)
		}
	}
	return nil
}

// Dir returns the store's directory as an absolute path. The objects are in its subdirectory "objects".
func (l *Local) Dir() string { return l.dir }

func (l *Local) removeStaleTemp() error {
	r, err := l.openRoots()
	if err != nil {
		return err
	}
	defer r.close()
	entries, err := fs.ReadDir(r.temp.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) > staleTemp {
			_ = r.temp.Remove(entry.Name())
		}
	}
	return nil
}

// localRoots are the three directories of a store, each opened as a root of its own.
type localRoots struct {
	objects, meta, temp *os.Root
}

func (l *Local) openRoots() (*localRoots, error) {
	parent, err := os.OpenRoot(l.dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = parent.Close() }()
	r := &localRoots{}
	for _, d := range []struct {
		name string
		root **os.Root
	}{{localObjects, &r.objects}, {localMeta, &r.meta}, {localTemp, &r.temp}} {
		if *d.root, err = parent.OpenRoot(d.name); err != nil {
			r.close()
			return nil, err
		}
	}
	return r, nil
}

func (r *localRoots) close() {
	for _, root := range []*os.Root{r.objects, r.meta, r.temp} {
		if root != nil {
			_ = root.Close()
		}
	}
}

// Put implements Store.
func (l *Local) Put(ctx context.Context, key string, body io.ReadSeeker, contentType string) error {
	return l.PutWithOptions(ctx, key, body, PutOptions{ContentType: contentType})
}

// PutWithOptions implements OptionsPutter. It verifies every checksum in opts.
func (l *Local) PutWithOptions(ctx context.Context, key string, body io.ReadSeeker, opts PutOptions) error {
	fail := func(err error) error { return fmt.Errorf("objectstore: put %q: %w", key, keyError(err)) }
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
	r, err := l.openRoots()
	if err != nil {
		return fail(err)
	}
	defer r.close()

	content, err := writeTemp(ctx, r.temp, body, opts)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = r.temp.Remove(content) }() // fails once renamed
	contentType, err := writeTemp(ctx, r.temp, strings.NewReader(opts.ContentType), PutOptions{})
	if err != nil {
		return fail(err)
	}
	defer func() { _ = r.temp.Remove(contentType) }()

	l.mu.Lock()
	defer l.mu.Unlock()
	// The content goes first: if it can't be stored, nothing has changed. Its content type follows; were that to
	// fail, the old one is removed, so the object reads as application/octet-stream rather than as another type.
	if err := moveInto(r.temp, content, r.objects, name); err != nil {
		return fail(err)
	}
	if err := storeType(r, contentType, name); err != nil {
		_ = r.meta.Remove(name)
		return fail(err)
	}
	return nil
}

// storeType moves a content type into place, removing what is left in meta from objects that were deleted by
// other means than Delete and are in the way.
func storeType(r *localRoots, temp, name string) error {
	if stat, err := r.meta.Lstat(name); err == nil && stat.IsDir() {
		// The content types of objects below name, which can't exist: name is a file among the objects now.
		if err := r.meta.RemoveAll(name); err != nil {
			return err
		}
	}
	for dir := filepath.Dir(name); dir != "."; dir = filepath.Dir(dir) {
		if stat, err := r.meta.Lstat(dir); err == nil && !stat.IsDir() {
			// The content type of an object dir, which can't exist: dir is a directory among the objects now.
			if err := r.meta.Remove(dir); err != nil {
				return err
			}
		}
	}
	return moveInto(r.temp, temp, r.meta, name)
}

// writeTemp writes body to a new file in the root temp and verifies the checksums in opts. It returns the file's
// name.
func writeTemp(ctx context.Context, temp *os.Root, body io.Reader, opts PutOptions) (_ string, err error) {
	random := make([]byte, 16)
	_, _ = rand.Read(random)
	name := hex.EncodeToString(random)
	f, err := temp.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer func() {
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = temp.Remove(name)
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

// moveInto renames the file temp in the root from to name in the root to, creating the directories it needs.
func moveInto(from *os.Root, temp string, to *os.Root, name string) error {
	dir := filepath.Dir(name)
	if dir != "." {
		if err := to.MkdirAll(dir, 0o750); err != nil {
			return err
		}
	}
	return renameBetween(from, temp, to, dir, filepath.Base(name))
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
	section.Body = readCloser{Reader: contextReader{ctx: ctx, r: exactly(f, section.Length)}, Closer: f}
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
	r, err := l.openRoots()
	if err != nil {
		return nil, Info{}, err
	}
	defer r.close()

	l.mu.RLock()
	defer l.mu.RUnlock()
	f, err := r.objects.Open(name)
	if err != nil {
		if isMissingFile(err) {
			return nil, Info{}, ErrNotFound
		}
		return nil, Info{}, keyError(err)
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
	if typeStat, err := r.meta.Stat(name); err == nil && typeStat.Mode().IsRegular() {
		contentType, err := r.meta.ReadFile(name)
		if err != nil {
			_ = f.Close()
			return nil, Info{}, err
		}
		info.ContentType = string(contentType)
	}
	return f, info, nil
}

// Delete implements Store.
func (l *Local) Delete(ctx context.Context, key string) error {
	fail := func(err error) error { return fmt.Errorf("objectstore: delete %q: %w", key, keyError(err)) }
	name, err := localName(key)
	if err != nil {
		return fail(err)
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	r, err := l.openRoots()
	if err != nil {
		return fail(err)
	}
	defer r.close()

	l.mu.Lock()
	defer l.mu.Unlock()
	for _, root := range []*os.Root{r.objects, r.meta} {
		stat, err := root.Lstat(name)
		if isMissingFile(err) || err == nil && stat.IsDir() { // a directory isn't an object
			continue
		}
		if err != nil {
			return fail(err)
		}
		if err := root.Remove(name); err != nil && !isMissingFile(err) {
			return fail(err)
		}
		removeEmptyParents(root, name)
	}
	return nil
}

// removeEmptyParents removes the directories above name that are empty, up to the root. Symbolic links aren't
// followed or removed.
func removeEmptyParents(root *os.Root, name string) {
	for dir := filepath.Dir(name); dir != "."; dir = filepath.Dir(dir) {
		if stat, err := root.Lstat(dir); err != nil || !stat.IsDir() {
			return
		}
		if root.Remove(dir) != nil { // not empty
			return
		}
	}
}

// localName returns the file name, relative to the objects directory, of the object under key.
func localName(key string) (string, error) {
	if key == "." || !fs.ValidPath(key) {
		return "", fmt.Errorf("%w: it must be a relative path without empty, \".\" or \"..\" elements", ErrInvalidKey)
	}
	name, err := filepath.Localize(key)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidKey, err)
	}
	return name, nil
}

// keyError marks an error about a name the file system can't hold as one about the key.
func keyError(err error) error {
	if errors.Is(err, syscall.ENAMETOOLONG) && !errors.Is(err, ErrInvalidKey) {
		return fmt.Errorf("%w: %w", ErrInvalidKey, err)
	}
	return err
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
