package objectstore_test

import (
	"fmt"

	"github.com/zeyrie/crowzex/pkg/objectstore"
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
