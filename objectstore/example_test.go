package objectstore_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/zeyrie/gokit/objectstore"
)

func ExampleNewS3() {
	_, err := objectstore.NewS3(objectstore.S3Options{
		Endpoint:    "https://s3.example.com",
		Region:      "eu-central-1",
		Bucket:      "files",
		AccessKeyID: "key-id",
	})
	fmt.Println(err)
	// Output: objectstore: the secret access key is required
}

// GetRange gives what an HTTP 206 answer needs, and a *RangeError what a 416 answer needs.
func ExampleLocal_GetRange() {
	dir, err := os.MkdirTemp("", "objectstore-example")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	store, err := objectstore.NewLocal(dir)
	if err != nil {
		panic(err)
	}
	ctx := context.Background()
	if err := store.Put(ctx, "videos/a.mp4", strings.NewReader("0123456789"), "video/mp4"); err != nil {
		panic(err)
	}

	section, err := store.GetRange(ctx, "videos/a.mp4", 2, 5) // Range: bytes=2-6
	if err != nil {
		panic(err)
	}
	defer func() { _ = section.Body.Close() }()
	body, _ := io.ReadAll(section.Body)
	fmt.Println("Content-Range:", section.ContentRange())
	fmt.Println("Content-Type:", section.ContentType)
	fmt.Printf("%s\n", body)

	_, err = store.GetRange(ctx, "videos/a.mp4", 10, objectstore.ToEnd) // Range: bytes=10-
	if rangeErr, ok := errors.AsType[*objectstore.RangeError](err); ok {
		fmt.Printf("416, Content-Range: bytes */%d\n", rangeErr.Size)
	}
	// Output:
	// Content-Range: bytes 2-6/10
	// Content-Type: video/mp4
	// 23456
	// 416, Content-Range: bytes */10
}

// A checksum the store verifies on upload, here the SHA-256 that names a content-addressed object.
func ExampleOptionsPutter() {
	dir, err := os.MkdirTemp("", "objectstore-example")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	var store objectstore.OptionsPutter
	if store, err = objectstore.NewLocal(dir); err != nil {
		panic(err)
	}

	content := []byte("hello")
	sum := sha256.Sum256(content)
	key := "blobs/" + hex.EncodeToString(sum[:])
	opts := objectstore.PutOptions{ContentType: "text/plain", SHA256: sum[:]}
	fmt.Println(store.PutWithOptions(context.Background(), key, bytes.NewReader(content), opts))

	err = store.PutWithOptions(context.Background(), key, strings.NewReader("corrupted"), opts)
	fmt.Println(errors.Is(err, objectstore.ErrChecksumMismatch))
	// Output:
	// <nil>
	// true
}
