package mail_test

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/zeyrie/crowzex/pkg/mail"
)

func TestIsPermanent(t *testing.T) {
	cause := errors.New("no such user")
	permanent := &mail.PermanentError{Err: cause}
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"other error", cause, false},
		{"permanent", permanent, true},
		{"wrapped permanent", fmt.Errorf("send welcome mail: %w", permanent), true},
	}
	for _, tt := range tests {
		if got := mail.IsPermanent(tt.err); got != tt.want {
			t.Errorf("%s: IsPermanent = %v, want %v", tt.name, got, tt.want)
		}
	}
	if !errors.Is(permanent, cause) {
		t.Error("PermanentError hides its cause")
	}
}

func TestRefusalsCarryTheReplyCode(t *testing.T) {
	smtp := newSMTP(t, &fakeSMTP{replies: map[string]string{"RCPT": "550 5.1.1 no such user"}}, mail.SMTPOptions{TLS: mail.TLSNone})
	openShip := newOpenShip(t, respond(http.StatusForbidden, `{"error":"domain not verified"}`))

	for want, mailer := range map[int]mail.Mailer{550: smtp, http.StatusForbidden: openShip} {
		err := mailer.Send(t.Context(), testMessage)
		reply, ok := errors.AsType[*mail.ReplyError](err)
		if !ok || reply.Code != want {
			t.Errorf("error = %v, want a ReplyError with code %d", err, want)
		}
	}
}
