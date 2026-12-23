package objectstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

const (
	defaultTimeout = 30 * time.Second
	connectTimeout = 5 * time.Second
)

// S3Options configures the S3 store.
type S3Options struct {
	// Endpoint is the service's http(s) URL, e.g. "https://s3.example.com". Empty means AWS.
	Endpoint string
	// Region is the bucket's region. Required. Services without regions usually accept "us-east-1".
	Region string
	// Bucket has to exist already. Required.
	Bucket string
	// AccessKeyID and SecretAccessKey are the credentials. Required.
	AccessKeyID     string
	SecretAccessKey string
	// PathStyle puts the bucket in the URL's path (s3.example.com/bucket) instead of its host name
	// (bucket.s3.example.com). Many self-hosted services need it.
	PathStyle bool
	// Timeout limits each operation as a whole: retries, and for Get also reading the body. Zero means 30
	// seconds; allow more for large objects.
	Timeout time.Duration
}

// S3 is a Store in one bucket of an S3-compatible service. Failed requests are retried a few times when that can
// help. Its errors never contain the credentials.
type S3 struct {
	client  *s3.Client
	bucket  string
	timeout time.Duration
	redact  redactor
}

var _ Store = (*S3)(nil)

// NewS3 returns an S3 store. It checks the options but doesn't contact the service; Check does.
func NewS3(opts S3Options) (*S3, error) {
	if err := opts.validate(); err != nil {
		return nil, fmt.Errorf("objectstore: %w", err)
	}
	s3Options := s3.Options{
		Region:       opts.Region,
		Credentials:  credentials.NewStaticCredentialsProvider(opts.AccessKeyID, opts.SecretAccessKey, ""),
		UsePathStyle: opts.PathStyle,
		HTTPClient: awshttp.NewBuildableClient().WithDialerOptions(func(d *net.Dialer) {
			d.Timeout = connectTimeout
		}),
		// By default the SDK adds checksums that some S3-compatible services reject or don't return. Uploads
		// are still protected by the SHA-256 in the signature or by TLS.
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	}
	if opts.Endpoint != "" {
		s3Options.BaseEndpoint = &opts.Endpoint
	}
	timeout := opts.Timeout
	if timeout == 0 {
		timeout = defaultTimeout
	}
	return &S3{
		client:  s3.New(s3Options),
		bucket:  opts.Bucket,
		timeout: timeout,
		redact:  newRedactor(opts.AccessKeyID, opts.SecretAccessKey),
	}, nil
}

func (o S3Options) validate() error {
	var errs []error
	for _, required := range []struct{ name, value string }{
		{"region", o.Region},
		{"bucket", o.Bucket},
		{"access key ID", o.AccessKeyID},
		{"secret access key", o.SecretAccessKey},
	} {
		if required.value == "" {
			errs = append(errs, fmt.Errorf("the %s is required", required.name))
		}
	}
	if o.Endpoint != "" && !isEndpoint(o.Endpoint) {
		// The value isn't repeated: a URL can contain a password.
		errs = append(errs, errors.New("the endpoint must be an http(s) URL without user name, query or fragment"))
	}
	if o.Timeout < 0 {
		errs = append(errs, errors.New("the timeout must not be negative"))
	}
	return errors.Join(errs...)
}

func isEndpoint(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" &&
		u.User == nil && u.RawQuery == "" && u.Fragment == ""
}

// Check reports whether the bucket exists and the credentials give access to it. AWS needs the s3:ListBucket
// permission for this; Get needs it too, to tell a missing object from a forbidden one.
func (s *S3) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	if _, err := s.client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: &s.bucket}); err != nil {
		return s.redact.error(fmt.Errorf("objectstore: check bucket %q: %w", s.bucket, err))
	}
	return nil
}

// Put implements Store.
func (s *S3) Put(ctx context.Context, key string, body io.ReadSeeker, contentType string) error {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      &s.bucket,
		Key:         &key,
		Body:        body,
		ContentType: &contentType,
	})
	if err != nil {
		return s.redact.error(fmt.Errorf("objectstore: put %q: %w", key, err))
	}
	return nil
}

// Get implements Store.
func (s *S3) Get(ctx context.Context, key string) (Object, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: &key})
	if err != nil {
		cancel()
		if isMissingObject(err) {
			return Object{}, fmt.Errorf("objectstore: get %q: %w", key, ErrNotFound)
		}
		return Object{}, s.redact.error(fmt.Errorf("objectstore: get %q: %w", key, err))
	}
	return Object{
		Body:        &cancelOnClose{ReadCloser: out.Body, cancel: cancel},
		ContentType: aws.ToString(out.ContentType),
		Size:        aws.ToInt64(out.ContentLength),
	}, nil
}

// Delete implements Store.
func (s *S3) Delete(ctx context.Context, key string) error {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &s.bucket, Key: &key})
	if err != nil && !isMissingObject(err) { // S3 itself succeeds here, but not every compatible service does
		return s.redact.error(fmt.Errorf("objectstore: delete %q: %w", key, err))
	}
	return nil
}

// isMissingObject goes by the error code, not by status 404, which a missing bucket has too.
func isMissingObject(err error) bool {
	apiErr, ok := errors.AsType[smithy.APIError](err)
	return ok && (apiErr.ErrorCode() == "NoSuchKey" || apiErr.ErrorCode() == "NotFound")
}

// cancelOnClose keeps an operation's context alive while its body is being read.
type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

// Close closes the body and releases its context.
func (c *cancelOnClose) Close() error {
	defer c.cancel()
	return c.ReadCloser.Close()
}
