package objectstore

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	"github.com/aws/smithy-go/middleware"
)

const (
	defaultTimeout = 30 * time.Second
	connectTimeout = 5 * time.Second
)

// NoTimeout is the value of S3Options.PutTimeout or GetTimeout that leaves those operations without a time limit
// of their own: only the caller's context ends them.
const NoTimeout time.Duration = -1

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
	// seconds. It applies to every operation unless PutTimeout or GetTimeout replaces it, so with just Timeout
	// set, allow enough for the largest objects.
	Timeout time.Duration
	// PutTimeout, unless zero, replaces Timeout for Put and PutWithOptions, so uploads of large objects can be
	// given longer than quick operations such as Stat. NoTimeout leaves the limit to the caller's context.
	PutTimeout time.Duration
	// GetTimeout, unless zero, replaces Timeout for Get and GetRange, including the time it takes to read the
	// body. NoTimeout leaves the limit to the caller's context, e.g. that of an HTTP request whose client reads
	// a long video slowly. Check, Stat and Delete always use Timeout.
	GetTimeout time.Duration
}

// S3 is a Store in one bucket of an S3-compatible service. Failed requests are retried a few times when that can
// help. Its errors never contain the credentials.
type S3 struct {
	client     *s3.Client
	bucket     string
	timeout    time.Duration // for Check, Stat and Delete
	putTimeout time.Duration // NoTimeout for none
	getTimeout time.Duration // NoTimeout for none
	redact     redactor
}

var (
	_ Store         = (*S3)(nil)
	_ RangeReader   = (*S3)(nil)
	_ Stater        = (*S3)(nil)
	_ OptionsPutter = (*S3)(nil)
)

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
	timeout := cmp.Or(opts.Timeout, defaultTimeout)
	return &S3{
		client:     s3.New(s3Options),
		bucket:     opts.Bucket,
		timeout:    timeout,
		putTimeout: cmp.Or(opts.PutTimeout, timeout),
		getTimeout: cmp.Or(opts.GetTimeout, timeout),
		redact:     newRedactor(opts.AccessKeyID, opts.SecretAccessKey),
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
	if o.PutTimeout < 0 && o.PutTimeout != NoTimeout {
		errs = append(errs, errors.New("the put timeout must not be negative, except NoTimeout"))
	}
	if o.GetTimeout < 0 && o.GetTimeout != NoTimeout {
		errs = append(errs, errors.New("the get timeout must not be negative, except NoTimeout"))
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
	ctx, cancel := withTimeout(ctx, s.timeout)
	defer cancel()
	if _, err := s.client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: &s.bucket}); err != nil {
		return s.redact.error(fmt.Errorf("objectstore: check bucket %q: %w", s.bucket, err))
	}
	return nil
}

// Put implements Store.
func (s *S3) Put(ctx context.Context, key string, body io.ReadSeeker, contentType string) error {
	return s.PutWithOptions(ctx, key, body, PutOptions{ContentType: contentType})
}

// PutWithOptions implements OptionsPutter. It sends the MD5 digest as Content-MD5 and signs the request with the
// SHA-256 digest; see PutOptions.
func (s *S3) PutWithOptions(ctx context.Context, key string, body io.ReadSeeker, opts PutOptions) error {
	if err := opts.validate(); err != nil {
		return fmt.Errorf("objectstore: put %q: %w", key, err)
	}
	ctx, cancel := withTimeout(ctx, s.putTimeout)
	defer cancel()
	input := &s3.PutObjectInput{
		Bucket:      &s.bucket,
		Key:         &key,
		Body:        body,
		ContentType: &opts.ContentType,
	}
	if opts.MD5 != nil {
		input.ContentMD5 = aws.String(base64.StdEncoding.EncodeToString(opts.MD5))
	}
	var optFns []func(*s3.Options)
	if opts.SHA256 != nil {
		optFns = append(optFns, withPayloadHash(hex.EncodeToString(opts.SHA256)))
	}
	if _, err := s.client.PutObject(ctx, input, optFns...); err != nil {
		if isChecksumMismatch(err) {
			return s.redact.error(fmt.Errorf("objectstore: put %q: %w: %w", key, ErrChecksumMismatch, err))
		}
		return s.redact.error(fmt.Errorf("objectstore: put %q: %w", key, err))
	}
	return nil
}

// withPayloadHash signs the request with the caller's SHA-256 digest of the body instead of the one the SDK
// would compute (over plain HTTP) or UNSIGNED-PAYLOAD (over HTTPS). The SDK reads the hash from a stack value,
// which it clears when an operation starts, so it is set in the operation's own stack.
func withPayloadHash(hash string) func(*s3.Options) {
	return func(o *s3.Options) {
		o.APIOptions = append(o.APIOptions, func(stack *middleware.Stack) error {
			return stack.Initialize.Add(middleware.InitializeMiddlewareFunc("objectstorePayloadHash",
				func(ctx context.Context, in middleware.InitializeInput, next middleware.InitializeHandler) (
					middleware.InitializeOutput, middleware.Metadata, error,
				) {
					return next.HandleInitialize(v4.SetPayloadHash(ctx, hash), in)
				}), middleware.After)
		})
	}
}

// Get implements Store.
func (s *S3) Get(ctx context.Context, key string) (Object, error) {
	ctx, cancel := withTimeout(ctx, s.getTimeout)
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

// GetRange implements RangeReader with an HTTP Range request. An answer with a range other than the one asked for
// (or less of it at the end of the object) is an error. If the service ignores the range and sends the whole
// object, the driver reads and discards the bytes before the offset; if it doesn't say how long the object is
// then, that is an error too.
func (s *S3) GetRange(ctx context.Context, key string, offset, length int64) (Section, error) {
	if err := checkRange(offset, length); err != nil {
		return Section{}, fmt.Errorf("objectstore: get range %q: %w", key, err)
	}
	httpRange := fmt.Sprintf("bytes=%d-", offset)
	if length != ToEnd && length <= math.MaxInt64-offset {
		httpRange += strconv.FormatInt(offset+length-1, 10)
	}
	opCtx, cancel := withTimeout(ctx, s.getTimeout)
	out, err := s.client.GetObject(opCtx, &s3.GetObjectInput{Bucket: &s.bucket, Key: &key, Range: &httpRange})
	if err != nil {
		cancel()
		if isMissingObject(err) {
			return Section{}, fmt.Errorf("objectstore: get range %q: %w", key, ErrNotFound)
		}
		if isInvalidRange(err) {
			return Section{}, s.rangeError(ctx, key, offset, err)
		}
		return Section{}, s.redact.error(fmt.Errorf("objectstore: get range %q: %w", key, err))
	}
	info := Info{ContentType: aws.ToString(out.ContentType), ModTime: aws.ToTime(out.LastModified)}
	section := Section{Info: info}
	if contentRange := aws.ToString(out.ContentRange); contentRange != "" {
		first, last, size, ok := parseContentRange(contentRange)
		switch {
		case !ok || first != offset || last != rangeEnd(offset, length, size)-1:
			err = fmt.Errorf("the service answered with another range, %q", contentRange)
		case out.ContentLength != nil && *out.ContentLength != last-first+1:
			err = fmt.Errorf("the service answered with range %q but %d bytes", contentRange, *out.ContentLength)
		}
		if err != nil {
			_ = out.Body.Close()
			cancel()
			return Section{}, s.redact.error(fmt.Errorf("objectstore: get range %q: %w", key, err))
		}
		section.Offset, section.Length, section.Size = first, last-first+1, size
		section.Body = &cancelOnClose{
			ReadCloser: readCloser{Reader: exactly(out.Body, section.Length), Closer: out.Body},
			cancel:     cancel,
		}
		return section, nil
	}
	// The whole object came back.
	if out.ContentLength == nil {
		_ = out.Body.Close()
		cancel()
		return Section{}, fmt.Errorf("objectstore: get range %q: the service ignored the range and didn't say how long the object is", key)
	}
	section.Size = *out.ContentLength
	if offset >= section.Size {
		_ = out.Body.Close()
		cancel()
		return Section{}, fmt.Errorf("objectstore: get range %q: %w", key, &RangeError{Offset: offset, Size: section.Size})
	}
	if _, err := io.CopyN(io.Discard, out.Body, offset); err != nil {
		_ = out.Body.Close()
		cancel()
		return Section{}, s.redact.error(fmt.Errorf("objectstore: get range %q: %w", key, err))
	}
	section.Offset = offset
	section.Length = rangeEnd(offset, length, section.Size) - offset
	section.Body = &cancelOnClose{
		ReadCloser: readCloser{Reader: exactly(out.Body, section.Length), Closer: out.Body},
		cancel:     cancel,
	}
	return section, nil
}

// rangeError builds the error for a range the service refused as unsatisfiable. The object's size comes from
// the answer's Content-Range header ("bytes */1000") if the service sent one, or else from a HEAD request.
func (s *S3) rangeError(ctx context.Context, key string, offset int64, err error) error {
	if respErr, ok := errors.AsType[*awshttp.ResponseError](err); ok && respErr.Response != nil {
		if size, ok := strings.CutPrefix(respErr.Response.Header.Get("Content-Range"), "bytes */"); ok {
			if n, err := strconv.ParseInt(size, 10, 64); err == nil && n >= 0 {
				return fmt.Errorf("objectstore: get range %q: %w", key, &RangeError{Offset: offset, Size: n})
			}
		}
	}
	info, statErr := s.Stat(ctx, key)
	if statErr != nil {
		return statErr
	}
	return fmt.Errorf("objectstore: get range %q: %w", key, &RangeError{Offset: offset, Size: info.Size})
}

// Stat implements Stater with a HEAD request. A missing object takes a second request, about the bucket, to tell
// it from a missing bucket.
func (s *S3) Stat(ctx context.Context, key string) (Info, error) {
	ctx, cancel := withTimeout(ctx, s.timeout)
	defer cancel()
	out, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &s.bucket, Key: &key})
	if err != nil {
		if !isMissingObject(err) {
			return Info{}, s.redact.error(fmt.Errorf("objectstore: stat %q: %w", key, err))
		}
		// An answer to HEAD has no body to say what is missing, so a missing bucket looks the same as a missing
		// object. Asking about the bucket tells them apart.
		if _, err := s.client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: &s.bucket}); err != nil {
			return Info{}, s.redact.error(fmt.Errorf("objectstore: stat %q: bucket %q: %w", key, s.bucket, err))
		}
		return Info{}, fmt.Errorf("objectstore: stat %q: %w", key, ErrNotFound)
	}
	return Info{
		Size:        aws.ToInt64(out.ContentLength),
		ContentType: aws.ToString(out.ContentType),
		ModTime:     aws.ToTime(out.LastModified),
	}, nil
}

// Delete implements Store.
func (s *S3) Delete(ctx context.Context, key string) error {
	ctx, cancel := withTimeout(ctx, s.timeout)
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

// isInvalidRange reports the service's refusal of a range that starts past the end of the object.
func isInvalidRange(err error) bool {
	if apiErr, ok := errors.AsType[smithy.APIError](err); ok && apiErr.ErrorCode() == "InvalidRange" {
		return true
	}
	respErr, ok := errors.AsType[*awshttp.ResponseError](err)
	return ok && respErr.HTTPStatusCode() == http.StatusRequestedRangeNotSatisfiable
}

// isChecksumMismatch reports the service's refusal of an upload whose content doesn't match its Content-MD5 or
// its signed SHA-256.
func isChecksumMismatch(err error) bool {
	apiErr, ok := errors.AsType[smithy.APIError](err)
	return ok && (apiErr.ErrorCode() == "BadDigest" || apiErr.ErrorCode() == "XAmzContentSHA256Mismatch")
}

// parseContentRange parses the value of a Content-Range header such as "bytes 0-99/1000".
func parseContentRange(s string) (first, last, size int64, ok bool) {
	rest, ok := strings.CutPrefix(s, "bytes ")
	if !ok {
		return 0, 0, 0, false
	}
	span, total, ok := strings.Cut(rest, "/")
	if !ok {
		return 0, 0, 0, false
	}
	from, to, ok := strings.Cut(span, "-")
	if !ok {
		return 0, 0, 0, false
	}
	var errs [3]error
	first, errs[0] = strconv.ParseInt(from, 10, 64)
	last, errs[1] = strconv.ParseInt(to, 10, 64)
	size, errs[2] = strconv.ParseInt(total, 10, 64)
	if errors.Join(errs[:]...) != nil || first < 0 || last < first || size <= last {
		return 0, 0, 0, false
	}
	return first, last, size, true
}

// withTimeout limits ctx to timeout, unless that is NoTimeout.
func withTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout == NoTimeout {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, timeout)
}

// exactly returns a reader of the next n bytes of r that fails with io.ErrUnexpectedEOF if r ends before them.
func exactly(r io.Reader, n int64) io.Reader { return &exactReader{r: r, remaining: n} }

type exactReader struct {
	r         io.Reader
	remaining int64
}

func (e *exactReader) Read(p []byte) (int, error) {
	if e.remaining <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > e.remaining {
		p = p[:e.remaining]
	}
	n, err := e.r.Read(p)
	e.remaining -= int64(n)
	if errors.Is(err, io.EOF) && e.remaining > 0 {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

type readCloser struct {
	io.Reader
	io.Closer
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
