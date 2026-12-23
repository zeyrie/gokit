package objectstore

import "strings"

// redactor removes credentials from error messages. The SDK doesn't put them there, but a service may quote the
// request in its answer.
type redactor struct{ replacer *strings.Replacer }

func newRedactor(secrets ...string) redactor {
	pairs := make([]string, 0, 2*len(secrets))
	for _, secret := range secrets {
		pairs = append(pairs, secret, "[redacted]")
	}
	return redactor{replacer: strings.NewReplacer(pairs...)}
}

// error returns err with a safe message. errors.Is and errors.As still see what it wraps.
func (r redactor) error(err error) error {
	return &redactedError{message: r.replacer.Replace(err.Error()), err: err}
}

type redactedError struct {
	message string
	err     error
}

func (e *redactedError) Error() string { return e.message }
func (e *redactedError) Unwrap() error { return e.err }
