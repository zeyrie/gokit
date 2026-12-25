// Package objectstore keeps files ("objects") under string keys in S3 or any S3-compatible service, such as
// Cloudflare R2, MinIO or SeaweedFS, or in a directory on disk for development and tests.
//
//	store, err := objectstore.NewS3(objectstore.S3Options{
//		Endpoint:        "https://s3.example.com", // empty for AWS
//		Region:          "eu-central-1",
//		Bucket:          "files",
//		AccessKeyID:     keyID,
//		SecretAccessKey: secret,
//	})
//	…
//	err = store.Put(ctx, "reports/42", file, "application/pdf")
//	object, err := store.Get(ctx, "reports/42")
//	if errors.Is(err, objectstore.ErrNotFound) {
//		// There is no such object.
//	}
//	defer object.Body.Close()
//
// Code that uses a store should depend on the Store interface, so its tests can use a fake, or on an interface
// of its own that lists just the methods it calls.
//
// # Beyond Store
//
// Both drivers, S3 and Local, also have methods the Store interface leaves out, each with a small interface of
// its own:
//
//   - GetRange (RangeReader) reads part of an object, for answering HTTP Range requests. The Section it returns
//     has what a 206 answer needs; a range that starts past the end comes back as a *RangeError.
//   - Stat (Stater) returns an object's size, content type and modification time without reading it.
//   - PutWithOptions (OptionsPutter) stores an object with an MD5 or SHA-256 checksum that is verified on upload;
//     a mismatch comes back as ErrChecksumMismatch.
//
// # Drivers
//
// S3 talks to an S3-compatible service. Local keeps objects as files in a directory with the same semantics for
// every operation, so development and tests need no service; its keys are file paths, which differs from S3 in
// ways its documentation lists. It is not meant for production.
package objectstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

// ErrNotFound is wrapped by the error of Get, GetRange and Stat when there is no object under the key.
var ErrNotFound = errors.New("object not found")

// ErrRangeNotSatisfiable is wrapped by GetRange's error when the range starts at or past the end of the object.
// The error is a *RangeError, which also tells the object's size.
var ErrRangeNotSatisfiable = errors.New("range not satisfiable")

// ErrChecksumMismatch is wrapped by PutWithOptions's error when the content doesn't match a checksum in
// PutOptions. Nothing is stored then; an object already under the key stays as it was.
var ErrChecksumMismatch = errors.New("checksum mismatch")

// ErrInvalidKey is wrapped by Local's errors for keys it can't store as a file, e.g. "../a" or one with an element
// longer than the file system allows: see Local. S3 passes keys on to the service unchanged.
var ErrInvalidKey = errors.New("invalid key")

// ToEnd is the length to give GetRange to read from the offset to the end of the object.
const ToEnd int64 = -1

// Object is a stored object, ready to be read.
type Object struct {
	// Body streams the content. The caller closes it.
	Body        io.ReadCloser
	ContentType string
	Size        int64 // in bytes
}

// Store keeps objects. Implementations are safe for concurrent use.
type Store interface {
	// Put stores everything from body's current position under key, replacing any object already there. When it
	// fails, the object may still have been stored: the answer can get lost on its way back. The body has to be
	// seekable, because it is read to find its size and to sign the request, and again for every retry.
	Put(ctx context.Context, key string, body io.ReadSeeker, contentType string) error
	// Get opens the object under key. The error wraps ErrNotFound if there is none.
	Get(ctx context.Context, key string) (Object, error)
	// Delete removes the object under key. Deleting an object that doesn't exist succeeds, so it can be repeated
	// safely.
	Delete(ctx context.Context, key string) error
}

// Info describes a stored object.
type Info struct {
	Size        int64 // in bytes
	ContentType string
	// ModTime is when the object was last stored. S3 keeps it to the second.
	ModTime time.Time
}

// Section is part of an object, ready to be read.
type Section struct {
	// Body streams the bytes of the section. The caller closes it.
	Body io.ReadCloser
	// Offset is the position of Body's first byte in the object.
	Offset int64
	// Length is the number of bytes in Body. It is less than the length asked for when the range runs past the
	// end of the object, and never zero.
	Length int64
	// Info describes the whole object: Size is the size of the object, not of the section.
	Info
}

// ContentRange returns the value of the HTTP Content-Range header for the section, e.g. "bytes 0-99/1000".
func (s Section) ContentRange() string {
	return fmt.Sprintf("bytes %d-%d/%d", s.Offset, s.Offset+s.Length-1, s.Size)
}

// RangeError reports a range that starts at or past the end of the object. It wraps ErrRangeNotSatisfiable.
// An HTTP server answers it with 416 and the header "Content-Range: bytes */Size".
type RangeError struct {
	Offset int64 // the offset asked for
	Size   int64 // the object's size in bytes
}

// Error implements error.
func (e *RangeError) Error() string {
	return fmt.Sprintf("%s: offset %d, object size %d", ErrRangeNotSatisfiable, e.Offset, e.Size)
}

// Unwrap returns ErrRangeNotSatisfiable, so errors.Is finds it.
func (e *RangeError) Unwrap() error { return ErrRangeNotSatisfiable }

// PutOptions are the details of an object to store with PutWithOptions.
type PutOptions struct {
	ContentType string
	// MD5, when set, is the MD5 digest of the content: the 16 bytes, not their hex or base64 form. The store
	// refuses the upload if the content doesn't match. S3 sends it as Content-MD5, which S3-compatible services
	// verify.
	MD5 []byte
	// SHA256, when set, is the SHA-256 digest of the content: the 32 bytes. The store refuses the upload if the
	// content doesn't match. S3 signs the request with it (the x-amz-content-sha256 header of Signature Version
	// 4), which every S3-compatible service accepts; whether it also checks the content against it depends on
	// the service. AWS does. Local always checks.
	SHA256 []byte
}

func (o PutOptions) validate() error {
	var errs []error
	if o.MD5 != nil && len(o.MD5) != 16 {
		errs = append(errs, fmt.Errorf("the MD5 digest has %d bytes instead of 16", len(o.MD5)))
	}
	if o.SHA256 != nil && len(o.SHA256) != 32 {
		errs = append(errs, fmt.Errorf("the SHA-256 digest has %d bytes instead of 32", len(o.SHA256)))
	}
	return errors.Join(errs...)
}

// RangeReader reads part of an object. S3 and Local implement it.
type RangeReader interface {
	// GetRange opens length bytes of the object under key, starting at offset (0 is the first byte), or the
	// rest of the object when length is ToEnd. Only the range is fetched, unless a service ignores ranges: then
	// S3 reads and discards the bytes before the offset. A range that runs past the end is cut short; the body
	// never has more than Section.Length bytes. The error wraps ErrNotFound if there is no object, and is a
	// *RangeError if offset is at or past the end (for an empty object, always). A negative offset, a zero
	// length or a negative length other than ToEnd is a mistake, reported with an error that wraps neither.
	//
	// Ranges counted from the end ("the last 500 bytes") need the size first: get it from Stat.
	GetRange(ctx context.Context, key string, offset, length int64) (Section, error)
}

// Stater describes objects without reading them. S3 and Local implement it.
type Stater interface {
	// Stat returns the size, content type and modification time of the object under key. The error wraps
	// ErrNotFound if there is none.
	Stat(ctx context.Context, key string) (Info, error)
}

// OptionsPutter stores objects with options. S3 and Local implement it.
type OptionsPutter interface {
	// PutWithOptions is Put with options: it stores everything from body's current position under key,
	// replacing any object already there, and verifies the checksums in opts. The error wraps
	// ErrChecksumMismatch if the content doesn't match them.
	PutWithOptions(ctx context.Context, key string, body io.ReadSeeker, opts PutOptions) error
}

// checkRange reports a range GetRange can't serve whatever the object.
func checkRange(offset, length int64) error {
	if offset < 0 || length == 0 || length < ToEnd {
		return fmt.Errorf("invalid range: offset %d, length %d", offset, length)
	}
	return nil
}

// rangeEnd returns the position after the last byte of the range in an object of the given size.
func rangeEnd(offset, length, size int64) int64 {
	if length == ToEnd || length > size-offset {
		return size
	}
	return offset + length
}
