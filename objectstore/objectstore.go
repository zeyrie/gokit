// Package objectstore keeps files ("objects") under string keys in S3 or any S3-compatible service, such as
// Cloudflare R2, MinIO or SeaweedFS.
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
// Code that uses a store should depend on the Store interface, so its tests can use a fake.
package objectstore

import (
	"context"
	"errors"
	"io"
)

// ErrNotFound is wrapped by Get's error when there is no object under the key.
var ErrNotFound = errors.New("object not found")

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
