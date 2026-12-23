package mail_test

import (
	"errors"
	"log/slog"
	"net/http"
	"testing"

	"github.com/zeyrie/crowzex/pkg/mail"
)

func TestDriversRejectInvalidMessages(t *testing.T) {
	server := &fakeSMTP{}
	logMailer, err := mail.NewLog(mail.LogOptions{Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	mailers := map[string]mail.Mailer{
		"smtp": newSMTP(t, server, mail.SMTPOptions{TLS: mail.TLSNone}),
		"openship": newOpenShip(t, func(http.ResponseWriter, *http.Request) {
			t.Error("OpenShip received an invalid message")
		}),
		"log": logMailer,
	}
	messages := map[string]mail.Message{
		"no recipient":                 {Text: "x"},
		"not an address":               {To: "ada", Text: "x"},
		"display name in recipient":    {To: "Ada <ada@example.com>", Text: "x"},
		"two recipients":               {To: "ada@example.com, bob@example.com", Text: "x"},
		"line break in recipient":      {To: "ada@example.com\r\nBcc: bob@example.com", Text: "x"},
		"line break after recipient":   {To: "ada@example.com\n", Text: "x"},
		"line break in subject":        {To: "ada@example.com", Subject: "Hi\r\nBcc: bob@example.com", Text: "x"},
		"bare line feed in subject":    {To: "ada@example.com", Subject: "Hi\nBcc: bob@example.com", Text: "x"},
		"control character in subject": {To: "ada@example.com", Subject: "Hi\x00", Text: "x"},
		"no text":                      {To: "ada@example.com", HTML: "<p>x</p>"},
	}
	for driver, m := range mailers {
		for name, msg := range messages {
			t.Run(driver+"/"+name, func(t *testing.T) {
				err := m.Send(t.Context(), msg)
				if !errors.Is(err, mail.ErrInvalid) || !mail.IsPermanent(err) {
					t.Errorf("error = %v, want a permanent ErrInvalid", err)
				}
			})
		}
	}
	if commands, _ := server.received(); len(commands) != 0 {
		t.Errorf("SMTP server received %q", commands)
	}
}

func TestDriversRejectInvalidSenders(t *testing.T) {
	senders := map[string]mail.Sender{
		"no address":             {Name: "Example"},
		"line break in address":  {Address: "noreply@example.com\r\nBcc: bob@example.com"},
		"line break in name":     {Address: "noreply@example.com", Name: "Example\r\nBcc: bob@example.com"},
		"line break in reply-to": {Address: "noreply@example.com", ReplyTo: "help@example.com\nBcc: bob@example.com"},
		"reply-to not bare":      {Address: "noreply@example.com", ReplyTo: "Help <help@example.com>"},
	}
	for name, sender := range senders {
		t.Run(name, func(t *testing.T) {
			if _, err := mail.NewSMTP(mail.SMTPOptions{Host: "smtp.example.com", Sender: sender}); !errors.Is(err, mail.ErrInvalid) {
				t.Errorf("NewSMTP error = %v, want ErrInvalid", err)
			}
			opts := mail.OpenShipOptions{BaseURL: "https://mail.example.com", APIKey: testKey, Sender: sender}
			if _, err := mail.NewOpenShip(opts); !errors.Is(err, mail.ErrInvalid) {
				t.Errorf("NewOpenShip error = %v, want ErrInvalid", err)
			}
		})
	}
}
