package mail

import (
	"context"
	"fmt"
	"log/slog"
)

// LogOptions configures the log driver.
type LogOptions struct {
	// Logger receives every message at info level. Required.
	Logger *slog.Logger
}

// Log is a Mailer that writes messages to a logger instead of sending them.
//
// WARNING: it logs the recipient, the subject and the whole text body. Sign-in links, one-time codes and
// anything else in the message are exposed to everyone who can read the logs, and stay there for as long as
// the logs are kept. It lets a server work before email is set up. Outside development, warn loudly at
// start-up when it is in use, and restrict who can read the logs.
type Log struct {
	logger *slog.Logger
}

var _ Mailer = (*Log)(nil)

// NewLog returns a log driver.
func NewLog(opts LogOptions) (*Log, error) {
	if opts.Logger == nil {
		return nil, fmt.Errorf("mail: log: %w logger: must not be nil", ErrInvalid)
	}
	return &Log{logger: opts.Logger}, nil
}

// Send implements Mailer.
func (l *Log) Send(ctx context.Context, msg Message) error {
	if err := msg.validate(); err != nil {
		return &PermanentError{Err: fmt.Errorf("mail: log: %w", err)}
	}
	l.logger.InfoContext(ctx, "email logged, not sent", "to", msg.To, "subject", msg.Subject, "text", msg.Text)
	return nil
}
