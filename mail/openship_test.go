package mail_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/zeyrie/crowzex/pkg/mail"
)

const testKey = "not-a-real-key"

func newOpenShip(t *testing.T, handler http.HandlerFunc) *mail.OpenShip {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	m, err := mail.NewOpenShip(mail.OpenShipOptions{
		BaseURL: srv.URL + "/", APIKey: testKey, Sender: testSender, Client: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func respond(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func TestOpenShipRequest(t *testing.T) {
	m := newOpenShip(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/mail/send" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+testKey {
			t.Errorf("Authorization = %q", got)
		}
		var got map[string]any
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		want := map[string]any{
			"from": "noreply@example.com", "fromName": "Example", "replyTo": []any{"help@example.com"},
			"to": []any{"ada@example.com"}, "subject": "Grüße", "text": "Hi Ada", "html": "<p>Hi Ada</p>",
			"idempotencyKey": "email-7",
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("body = %v\nwant %v", got, want)
		}
		respond(http.StatusAccepted, `{"id":"msg_1","state":"queued"}`)(w, r)
	})
	msg := testMessage
	msg.IdempotencyKey = "email-7"
	if err := m.Send(t.Context(), msg); err != nil {
		t.Fatal(err)
	}
}

func TestOpenShipAcceptsOK(t *testing.T) {
	m := newOpenShip(t, respond(http.StatusOK, `{"id":"msg_1"}`))
	if err := m.Send(t.Context(), testMessage); err != nil {
		t.Fatal(err)
	}
}

func TestOpenShipClassifiesResponses(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		body      string
		permanent bool
	}{
		{"bad key", http.StatusUnauthorized, `{"error":"invalid key"}`, true},
		{"unverified domain", http.StatusForbidden, `{"error":"domain not verified"}`, true},
		{"reused idempotency key", http.StatusConflict, `{"error":"key reused"}`, true},
		{"rejected message", http.StatusUnprocessableEntity, `{"error":"bad from"}`, true},
		{"rate limited", http.StatusTooManyRequests, `{"error":"slow down"}`, false},
		{"server error", http.StatusInternalServerError, ``, false},
		{"bad gateway", http.StatusBadGateway, `oops`, false},
		{"receipt without ID", http.StatusAccepted, `{"state":"queued"}`, false},
		{"receipt isn't JSON", http.StatusOK, `<html>Sign in</html>`, false},
		{"receipt over the size limit", http.StatusOK, `{"id":"` + strings.Repeat("x", 1<<20) + `"}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newOpenShip(t, respond(tt.status, tt.body))
			checkFailure(t, m.Send(t.Context(), testMessage), tt.permanent)
		})
	}
}

func TestOpenShipErrorsAreShortAndHideTheKey(t *testing.T) {
	m := newOpenShip(t, respond(http.StatusUnauthorized, "bad key "+testKey+strings.Repeat("é", 10_000)))
	err := m.Send(t.Context(), testMessage)
	checkFailure(t, err, true)
	if strings.Contains(err.Error(), testKey) {
		t.Errorf("error contains the API key: %v", err)
	}
	if len(err.Error()) > 500 {
		t.Errorf("error is %d bytes long", len(err.Error()))
	}
}

func TestOpenShipDoesNotFollowRedirects(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the message was sent to another server")
	}))
	defer other.Close()
	m := newOpenShip(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	})
	checkFailure(t, m.Send(t.Context(), testMessage), true)
}

func TestOpenShipNetworkErrorIsRetryable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // nothing is listening any more
	m, err := mail.NewOpenShip(mail.OpenShipOptions{BaseURL: srv.URL, APIKey: testKey, Sender: testSender})
	if err != nil {
		t.Fatal(err)
	}
	err = m.Send(t.Context(), testMessage)
	checkFailure(t, err, false)
	if strings.Contains(err.Error(), testKey) {
		t.Errorf("error contains the API key: %v", err)
	}
}

func TestNewOpenShipRejectsBadOptions(t *testing.T) {
	const base = "https://mail.example.com"
	tests := map[string]mail.OpenShipOptions{
		"no base URL":           {APIKey: testKey, Sender: testSender},
		"relative base URL":     {BaseURL: "mail.example.com", APIKey: testKey, Sender: testSender},
		"other scheme":          {BaseURL: "ftp://mail.example.com", APIKey: testKey, Sender: testSender},
		"no key":                {BaseURL: base, Sender: testSender},
		"line break in the key": {BaseURL: base, APIKey: testKey + "\n", Sender: testSender},
		"no sender":             {BaseURL: base, APIKey: testKey},
	}
	for name, opts := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := mail.NewOpenShip(opts)
			if !errors.Is(err, mail.ErrInvalid) {
				t.Fatalf("error = %v, want ErrInvalid", err)
			}
			if strings.Contains(err.Error(), testKey) {
				t.Errorf("error contains the API key: %v", err)
			}
		})
	}
}
