package mail_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"

	"github.com/zeyrie/crowzex/pkg/mail"
)

func TestLogWritesTheMessage(t *testing.T) {
	var out bytes.Buffer
	m, err := mail.NewLog(mail.LogOptions{Logger: slog.New(slog.NewJSONHandler(&out, nil))})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Send(t.Context(), testMessage); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"to": testMessage.To, "subject": testMessage.Subject, "text": testMessage.Text,
	} {
		if got[key] != want {
			t.Errorf("%s = %v, want %q", key, got[key], want)
		}
	}
}

func TestNewLogNeedsALogger(t *testing.T) {
	if _, err := mail.NewLog(mail.LogOptions{}); !errors.Is(err, mail.ErrInvalid) {
		t.Errorf("error = %v, want ErrInvalid", err)
	}
}
