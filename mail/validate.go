package mail

import (
	"fmt"
	netmail "net/mail"
	"strings"
	"unicode"
)

// validate checks everything that ends up in a header or an SMTP command, so a line break in user input can't
// add headers, recipients or commands. Errors name the field but not its value, which may be personal data.
func (m Message) validate() error {
	if err := validateAddress("to", m.To); err != nil {
		return err
	}
	if err := validateLine("subject", m.Subject); err != nil {
		return err
	}
	if m.Text == "" {
		return fmt.Errorf("%w text: must not be empty", ErrInvalid)
	}
	return nil
}

func (s Sender) validate() error {
	if err := validateAddress("sender address", s.Address); err != nil {
		return err
	}
	if err := validateLine("sender name", s.Name); err != nil {
		return err
	}
	if s.ReplyTo == "" {
		return nil
	}
	return validateAddress("reply-to", s.ReplyTo)
}

// validateAddress accepts only a bare address: what the parser understood must be exactly what was given.
func validateAddress(field, address string) error {
	if err := validateLine(field, address); err != nil {
		return err
	}
	parsed, err := netmail.ParseAddress(address)
	if err != nil || parsed.Address != address {
		return fmt.Errorf("%w %s: must be a bare email address", ErrInvalid, field)
	}
	return nil
}

func validateLine(field, value string) error {
	if strings.ContainsFunc(value, unicode.IsControl) {
		return fmt.Errorf("%w %s: must not contain line breaks or control characters", ErrInvalid, field)
	}
	return nil
}
