package mail_test

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	netmail "net/mail"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeyrie/crowzex/pkg/mail"
)

var (
	testSender  = mail.Sender{Address: "noreply@example.com", Name: "Example", ReplyTo: "help@example.com"}
	testMessage = mail.Message{To: "ada@example.com", Subject: "Grüße", Text: "Hi Ada", HTML: "<p>Hi Ada</p>"}
)

func newSMTP(t *testing.T, server *fakeSMTP, opts mail.SMTPOptions) *mail.SMTP {
	t.Helper()
	server.start(t)
	opts.Host, opts.Port, opts.Sender = "127.0.0.1", server.port, testSender
	m, err := mail.NewSMTP(opts)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSMTPDelivers(t *testing.T) {
	server := &fakeSMTP{}
	m := newSMTP(t, server, mail.SMTPOptions{TLS: mail.TLSNone})
	if err := m.Send(t.Context(), testMessage); err != nil {
		t.Fatal(err)
	}

	commands, messages := server.received()
	for _, want := range []string{"MAIL FROM:<noreply@example.com>", "RCPT TO:<ada@example.com>"} {
		if !slices.Contains(commands, want) {
			t.Errorf("commands = %q, missing %q", commands, want)
		}
	}
	if len(messages) != 1 {
		t.Fatalf("server received %d messages, want 1", len(messages))
	}
	got, err := netmail.ReadMessage(strings.NewReader(messages[0]))
	if err != nil {
		t.Fatal(err)
	}
	for header, want := range map[string]string{
		"From":     `"Example" <noreply@example.com>`,
		"To":       "<ada@example.com>",
		"Reply-To": "<help@example.com>",
		"Subject":  testMessage.Subject,
	} {
		if value := decodeHeader(t, got.Header.Get(header)); value != want {
			t.Errorf("%s = %q, want %q", header, value, want)
		}
	}
	want := map[string]string{"text/plain": testMessage.Text, "text/html": testMessage.HTML}
	parts := readParts(t, got)
	for mediaType, body := range want {
		if parts[mediaType] != body {
			t.Errorf("%s part = %q, want %q", mediaType, parts[mediaType], body)
		}
	}
}

func decodeHeader(t *testing.T, value string) string {
	t.Helper()
	decoded, err := new(mime.WordDecoder).DecodeHeader(value)
	if err != nil {
		t.Fatal(err)
	}
	return decoded
}

func readParts(t *testing.T, msg *netmail.Message) map[string]string {
	t.Helper()
	_, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	parts := map[string]string{}
	r := multipart.NewReader(msg.Body, params["boundary"])
	for {
		part, err := r.NextRawPart()
		if errors.Is(err, io.EOF) {
			return parts
		}
		if err != nil {
			t.Fatal(err)
		}
		mediaType, _, err := mime.ParseMediaType(part.Header.Get("Content-Type"))
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(quotedprintable.NewReader(part))
		if err != nil {
			t.Fatal(err)
		}
		parts[mediaType] = strings.TrimSpace(string(body))
	}
}

func TestSMTPClassifiesReplies(t *testing.T) {
	tests := []struct {
		name      string
		step      string
		reply     string
		permanent bool
	}{
		{"greeting 4xx", "greeting", "421 too busy", false},
		{"greeting 5xx", "greeting", "554 no service", true},
		{"sender 4xx", "MAIL", "451 4.3.0 try later", false},
		{"sender 5xx", "MAIL", "550 5.7.1 sender denied", true},
		{"recipient 4xx", "RCPT", "450 4.2.1 greylisted", false},
		{"recipient 5xx", "RCPT", "550 5.1.1 no such user", true},
		{"data 4xx", "DATA", "451 4.3.0 try later", false},
		{"data 5xx", "DATA", "554 5.5.1 no", true},
		{"message 4xx", "message", "452 4.3.1 disk full", false},
		{"message 5xx", "message", "554 5.7.1 looks like spam", true},
		{"connection lost before the message", "RCPT", hangUp, false},
		{"connection lost after the message", "message", hangUp, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := &fakeSMTP{replies: map[string]string{tt.step: tt.reply}}
			m := newSMTP(t, server, mail.SMTPOptions{TLS: mail.TLSNone})
			checkFailure(t, m.Send(t.Context(), testMessage), tt.permanent)
		})
	}
}

func checkFailure(t *testing.T, err error, permanent bool) {
	t.Helper()
	if err == nil {
		t.Fatal("Send succeeded, want an error")
	}
	if mail.IsPermanent(err) != permanent {
		t.Errorf("IsPermanent = %v, want %v (%v)", !permanent, permanent, err)
	}
}

func TestSMTPSucceedsOnceAccepted(t *testing.T) {
	for _, reply := range []string{hangUp, "421 closing", "500 what"} {
		server := &fakeSMTP{replies: map[string]string{"QUIT": reply}}
		m := newSMTP(t, server, mail.SMTPOptions{TLS: mail.TLSNone})
		if err := m.Send(t.Context(), testMessage); err != nil {
			t.Errorf("QUIT answered with %q: %v; a retry would deliver twice", reply, err)
		}
	}
}

func TestSMTPConnectionRefusedIsRetryable(t *testing.T) {
	server := &fakeSMTP{}
	var m *mail.SMTP
	t.Run("server lifetime", func(t *testing.T) { m = newSMTP(t, server, mail.SMTPOptions{TLS: mail.TLSNone}) })
	checkFailure(t, m.Send(t.Context(), testMessage), false)
}

func TestSMTPEncryptsAndAuthenticates(t *testing.T) {
	serverTLS, clientTLS := testTLS(t)
	servers := map[mail.TLSMode]*fakeSMTP{
		"":               {startTLS: serverTLS, extensions: []string{"STARTTLS", "AUTH PLAIN LOGIN"}},
		mail.TLSStartTLS: {startTLS: serverTLS, extensions: []string{"STARTTLS", "AUTH PLAIN LOGIN"}},
		mail.TLSImplicit: {implicitTLS: serverTLS, extensions: []string{"AUTH PLAIN LOGIN"}},
	}
	for mode, server := range servers {
		t.Run("mode "+string(mode), func(t *testing.T) {
			m := newSMTP(t, server, mail.SMTPOptions{
				TLS: mode, TLSConfig: clientTLS, Username: "user", Password: "not-a-real-password",
			})
			if err := m.Send(t.Context(), testMessage); err != nil {
				t.Fatal(err)
			}
			commands, messages := server.received()
			want := "AUTH PLAIN " + base64.StdEncoding.EncodeToString([]byte("\x00user\x00not-a-real-password"))
			if !slices.Contains(commands, want) {
				t.Errorf("commands = %q, missing %q", commands, want)
			}
			if len(messages) != 1 {
				t.Errorf("server received %d messages, want 1", len(messages))
			}
		})
	}
}

func TestSMTPAuthenticationFailure(t *testing.T) {
	serverTLS, clientTLS := testTLS(t)
	tests := []struct {
		name      string
		reply     string
		permanent bool
	}{
		{"rejected credentials", "535 5.7.8 bad credentials", true},
		{"temporary failure", "454 4.7.0 try later", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := &fakeSMTP{
				implicitTLS: serverTLS,
				extensions:  []string{"AUTH PLAIN"},
				replies:     map[string]string{"AUTH": tt.reply},
			}
			m := newSMTP(t, server, mail.SMTPOptions{
				TLS: mail.TLSImplicit, TLSConfig: clientTLS, Username: "user", Password: "not-a-real-password",
			})
			err := m.Send(t.Context(), testMessage)
			checkFailure(t, err, tt.permanent)
			if strings.Contains(err.Error(), "not-a-real-password") {
				t.Errorf("error contains the password: %v", err)
			}
			if _, messages := server.received(); len(messages) != 0 {
				t.Errorf("server received %d messages, want none", len(messages))
			}
		})
	}
}

func TestSMTPRefusesInsecureConnections(t *testing.T) {
	serverTLS, _ := testTLS(t)
	tests := []struct {
		name   string
		server *fakeSMTP
		opts   mail.SMTPOptions
	}{
		{"STARTTLS not offered", &fakeSMTP{}, mail.SMTPOptions{}},
		{
			"untrusted certificate",
			&fakeSMTP{startTLS: serverTLS, extensions: []string{"STARTTLS"}},
			mail.SMTPOptions{},
		},
		{
			"sign-in not offered",
			&fakeSMTP{},
			mail.SMTPOptions{TLS: mail.TLSNone, Username: "user", Password: "not-a-real-password"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newSMTP(t, tt.server, tt.opts)
			checkFailure(t, m.Send(t.Context(), testMessage), false)
			commands, _ := tt.server.received()
			for _, command := range commands {
				if strings.HasPrefix(command, "MAIL") || strings.HasPrefix(command, "AUTH") {
					t.Errorf("client sent %q", command)
				}
			}
		})
	}
}

func TestSMTPStopsWhenTheContextEnds(t *testing.T) {
	server := &fakeSMTP{replies: map[string]string{"RCPT": silence}}
	m := newSMTP(t, server, mail.SMTPOptions{TLS: mail.TLSNone})
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)

	start := time.Now()
	err := m.Send(ctx, testMessage)
	checkFailure(t, err, false)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("Send returned after %v", elapsed)
	}
}

func TestSMTPTimeout(t *testing.T) {
	server := &fakeSMTP{replies: map[string]string{"greeting": silence}}
	m := newSMTP(t, server, mail.SMTPOptions{TLS: mail.TLSNone, Timeout: 50 * time.Millisecond})
	checkFailure(t, m.Send(t.Context(), testMessage), false)
}

func TestSMTPConcurrentSends(t *testing.T) {
	const sends = 10
	server := &fakeSMTP{extensions: []string{"AUTH PLAIN"}}
	m := newSMTP(t, server, mail.SMTPOptions{TLS: mail.TLSNone, Username: "user", Password: "not-a-real-password"})
	var wg sync.WaitGroup
	for range sends {
		wg.Go(func() {
			if err := m.Send(t.Context(), testMessage); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if _, messages := server.received(); len(messages) != sends {
		t.Errorf("server received %d messages, want %d", len(messages), sends)
	}
}

func TestNewSMTPRejectsBadOptions(t *testing.T) {
	tests := map[string]mail.SMTPOptions{
		"no host":                   {Sender: testSender},
		"no sender":                 {Host: "smtp.example.com"},
		"unknown TLS mode":          {Host: "smtp.example.com", Sender: testSender, TLS: "ssl3"},
		"bad port":                  {Host: "smtp.example.com", Sender: testSender, Port: 70000},
		"negative timeout":          {Host: "smtp.example.com", Sender: testSender, Timeout: -1},
		"password without username": {Host: "smtp.example.com", Sender: testSender, Password: "x"},
	}
	for name, opts := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := mail.NewSMTP(opts); !errors.Is(err, mail.ErrInvalid) {
				t.Errorf("error = %v, want ErrInvalid", err)
			}
		})
	}
}
