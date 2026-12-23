package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	openShipTimeout       = 30 * time.Second
	openShipResponseLimit = 64 << 10
	openShipDetailLimit   = 300
)

// OpenShipOptions configures the OpenShip driver.
type OpenShipOptions struct {
	// BaseURL is where OpenShip runs, e.g. "https://mail.example.com". Required. Use https: the API key and
	// the messages are sent to it.
	BaseURL string
	// APIKey is sent as a bearer token. Required.
	APIKey string
	// Sender is who messages come from. Its address must be on the domain the key is for.
	Sender Sender
	// Client makes the requests. Nil means a client with a 30-second timeout. Redirects are never followed,
	// whatever the client says, so a message and its key only ever go to BaseURL.
	Client *http.Client
}

// OpenShip is a Mailer that uses the OpenShip sending API (https://openship.io/docs/api/mail).
//
// Rate limiting (429), server errors (5xx), network errors and unreadable receipts are retryable. Every other
// status except 200 and 202 is permanent: a bad key, an unverified domain or a rejected message.
type OpenShip struct {
	endpoint string
	apiKey   string
	sender   Sender
	client   *http.Client
}

var _ Mailer = (*OpenShip)(nil)

// NewOpenShip returns an OpenShip driver. It checks the options but doesn't contact the server.
func NewOpenShip(opts OpenShipOptions) (*OpenShip, error) {
	base, err := url.Parse(opts.BaseURL)
	if err != nil || base.Host == "" || (base.Scheme != "https" && base.Scheme != "http") {
		return nil, fmt.Errorf("mail: openship: %w base URL: must be an absolute http(s) URL", ErrInvalid)
	}
	if opts.APIKey == "" {
		return nil, fmt.Errorf("mail: openship: %w API key: must not be empty", ErrInvalid)
	}
	if err := validateLine("API key", opts.APIKey); err != nil {
		return nil, fmt.Errorf("mail: openship: %w", err)
	}
	if err := opts.Sender.validate(); err != nil {
		return nil, fmt.Errorf("mail: openship: %w", err)
	}
	return &OpenShip{
		endpoint: base.JoinPath("api/mail/send").String(),
		apiKey:   opts.APIKey,
		sender:   opts.Sender,
		client:   withoutRedirects(opts.Client),
	}, nil
}

func withoutRedirects(client *http.Client) *http.Client {
	if client == nil {
		client = &http.Client{Timeout: openShipTimeout}
	}
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

type openShipRequest struct {
	From           string   `json:"from"`
	FromName       string   `json:"fromName,omitempty"`
	To             []string `json:"to"`
	ReplyTo        []string `json:"replyTo,omitempty"`
	Subject        string   `json:"subject"`
	Text           string   `json:"text"`
	HTML           string   `json:"html,omitempty"`
	IdempotencyKey string   `json:"idempotencyKey,omitempty"`
}

// Send implements Mailer.
func (o *OpenShip) Send(ctx context.Context, msg Message) error {
	if err := msg.validate(); err != nil {
		return &PermanentError{Err: fmt.Errorf("mail: openship: %w", err)}
	}
	req, err := o.newRequest(ctx, msg)
	if err != nil {
		return fmt.Errorf("mail: openship: %w", err)
	}
	res, err := o.client.Do(req)
	if err != nil {
		return fmt.Errorf("mail: openship: %w", err)
	}
	defer func() { _ = res.Body.Close() }()

	body, readErr := io.ReadAll(io.LimitReader(res.Body, openShipResponseLimit))
	switch {
	case res.StatusCode == http.StatusOK || res.StatusCode == http.StatusAccepted:
		return o.checkReceipt(body, readErr)
	case res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= http.StatusInternalServerError:
		return o.statusError(res.StatusCode, body)
	default:
		return &PermanentError{Err: o.statusError(res.StatusCode, body)}
	}
}

func (o *OpenShip) newRequest(ctx context.Context, msg Message) (*http.Request, error) {
	body := openShipRequest{
		From:           o.sender.Address,
		FromName:       o.sender.Name,
		To:             []string{msg.To},
		Subject:        msg.Subject,
		Text:           msg.Text,
		HTML:           msg.HTML,
		IdempotencyKey: msg.IdempotencyKey,
	}
	if o.sender.ReplyTo != "" {
		body.ReplyTo = []string{o.sender.ReplyTo}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encode message: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+o.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	return req, nil
}

// checkReceipt makes sure a success response really came from OpenShip and not, say, from a proxy's login page.
// Without a message ID nothing is known to be queued, so the failure is retryable.
func (o *OpenShip) checkReceipt(body []byte, readErr error) error {
	if readErr != nil {
		return fmt.Errorf("mail: openship: read receipt: %w", readErr)
	}
	var receipt struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &receipt); err != nil {
		return fmt.Errorf("mail: openship: decode receipt: %w", err)
	}
	if receipt.ID == "" {
		return errors.New("mail: openship: receipt has no message ID")
	}
	return nil
}

func (o *OpenShip) statusError(status int, body []byte) error {
	return &ReplyError{Code: status, Err: fmt.Errorf("mail: openship: HTTP %d: %q", status, o.detail(body))}
}

// detail shortens a response for an error message. A server may quote the API key back, so it is removed first.
func (o *OpenShip) detail(body []byte) string {
	s := strings.TrimSpace(strings.ReplaceAll(string(body), o.apiKey, "[redacted]"))
	if len(s) > openShipDetailLimit {
		s = strings.ToValidUTF8(s[:openShipDetailLimit], "") + "…"
	}
	return s
}
