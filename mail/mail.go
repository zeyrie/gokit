// Package mail sends transactional email through interchangeable drivers: an SMTP relay, the OpenShip
// sending API, or a structured log for when email isn't set up.
//
// Every driver is a Mailer. Choose one at start-up, give it a Sender, and pass it around as an interface:
//
//	mailer, err := mail.NewSMTP(mail.SMTPOptions{
//		Host:   "smtp.example.com",
//		Sender: mail.Sender{Address: "noreply@example.com", Name: "Example"},
//	})
//	…
//	err = mailer.Send(ctx, mail.Message{To: "ada@example.com", Subject: "Hello", Text: "Hi Ada"})
//
// # Retries
//
// Drivers make one attempt per Send and never retry themselves. When Send fails, IsPermanent tells the caller
// (usually a job queue) whether to give up or try again later:
//
//	if mail.IsPermanent(err) {
//		// The message or the credentials were rejected. Sending the same thing again won't help.
//	}
//
// Set Message.IdempotencyKey to the same value on every attempt so providers that support it deliver once.
//
// # Bodies
//
// Templates renders the text and HTML bodies of a message from a pair of template files.
package mail

import "context"

// Message is one email to one recipient, ready to send.
type Message struct {
	// To is the recipient's bare address, e.g. "ada@example.com", without a display name.
	To string
	// Subject is a single line of text.
	Subject string
	// Text is the plain-text body. It is required, so that every message is readable without HTML.
	Text string
	// HTML is an optional alternative to Text.
	HTML string
	// IdempotencyKey identifies the message across retries. It is optional. OpenShip uses it to deliver at
	// most once; SMTP has no such feature, so the SMTP driver ignores it.
	IdempotencyKey string
}

// Sender is who messages come from.
type Sender struct {
	// Address is the bare From address, e.g. "noreply@example.com".
	Address string
	// Name is the optional display name.
	Name string
	// ReplyTo is an optional bare address that replies go to.
	ReplyTo string
}

// Mailer delivers messages.
type Mailer interface {
	// Send makes one attempt to hand msg to the mail provider. A nil error means the provider accepted it, not
	// that it reached the inbox. IsPermanent tells whether a failed Send is worth retrying.
	//
	// Invalid messages fail permanently with ErrInvalid. Implementations are safe for concurrent use.
	Send(ctx context.Context, msg Message) error
}
