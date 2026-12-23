package mail

import "errors"

// ErrInvalid is wrapped by errors about a message, sender or option that can't be used as given.
var ErrInvalid = errors.New("invalid")

// PermanentError marks a failure that retrying won't fix, such as a rejected recipient or bad credentials.
type PermanentError struct{ Err error }

// Error returns the message of the underlying error.
func (e *PermanentError) Error() string { return e.Err.Error() }

// Unwrap returns the underlying error.
func (e *PermanentError) Unwrap() error { return e.Err }

// IsPermanent reports whether err should not be retried. Any other error, including a network failure or a
// cancelled context, may go away on its own, so sending again later makes sense.
func IsPermanent(err error) bool {
	_, ok := errors.AsType[*PermanentError](err)
	return ok
}
