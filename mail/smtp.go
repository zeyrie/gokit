package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/textproto"
	"time"

	netmail "net/mail"

	gomail "github.com/wneessen/go-mail"
)

const smtpTimeout = 30 * time.Second

// TLSMode is how an SMTP connection is encrypted.
type TLSMode string

const (
	// TLSStartTLS connects in plain text and upgrades with STARTTLS before anything else is sent. If the server
	// doesn't offer STARTTLS, sending fails; it never falls back to plain text. This is the default.
	TLSStartTLS TLSMode = "starttls"
	// TLSImplicit uses TLS from the first byte.
	TLSImplicit TLSMode = "tls"
	// TLSNone doesn't encrypt. It is meant for a relay on the same machine or a trusted private network.
	// Passwords are still never sent in the clear, except to localhost: elsewhere the server must offer a
	// challenge-response mechanism (SCRAM or CRAM-MD5).
	TLSNone TLSMode = "none"
)

// SMTPOptions configures the SMTP driver.
type SMTPOptions struct {
	// Host is the relay's host name. Required.
	Host string
	// Port defaults to the usual one for the TLS mode: 587 for starttls, 465 for tls and 25 for none.
	Port int
	// TLS defaults to TLSStartTLS.
	TLS TLSMode
	// TLSConfig is optional, for example to trust a private certificate authority. The server name defaults to
	// Host and the minimum version to TLS 1.2.
	TLSConfig *tls.Config
	// Username and Password sign in to the relay. Leave both empty for a relay that doesn't need it.
	Username string
	Password string
	// Timeout limits a whole Send, from connecting to the server's final answer. It defaults to 30 seconds.
	Timeout time.Duration
	// Sender is who messages come from.
	Sender Sender
}

// SMTP is a Mailer that uses an SMTP relay. Every Send opens its own connection.
//
// The server's reply code decides whether a failure is permanent, at every step of the conversation:
//
//   - 5xx is permanent.
//   - 4xx is retryable, and so is any failure without a reply code: network and TLS errors, timeouts, and a
//     server that doesn't offer STARTTLS or a usable way to sign in.
//
// Failed authentication follows the same rule. Rejected credentials (535) are permanent: they stay wrong until
// someone changes the configuration, and repeating them can get the account or the IP address locked out. The
// cost is that messages sent while the password is wrong aren't retried once it's fixed, so callers should make
// permanent failures visible. A temporary authentication failure (454) is retryable.
//
// Once the server has accepted a message, Send succeeds even if closing the connection fails, because a retry
// would deliver it twice. If the connection breaks before the server's answer arrives, Send can't know whether
// the message was accepted. It returns a retryable error, so a duplicate is possible but a lost message isn't.
type SMTP struct {
	host    string
	sender  Sender
	timeout time.Duration
	tls     *tls.Config // nil unless TLS starts with the connection
	options []gomail.Option
}

var _ Mailer = (*SMTP)(nil)

// NewSMTP returns an SMTP driver. It checks the options but doesn't connect.
func NewSMTP(opts SMTPOptions) (*SMTP, error) {
	if err := opts.Sender.validate(); err != nil {
		return nil, fmt.Errorf("mail: smtp: %w", err)
	}
	if opts.Username == "" && opts.Password != "" {
		return nil, fmt.Errorf("mail: smtp: %w username: must not be empty when there is a password", ErrInvalid)
	}
	if opts.Timeout < 0 {
		return nil, fmt.Errorf("mail: smtp: %w timeout: must not be negative", ErrInvalid)
	}
	if opts.Timeout == 0 {
		opts.Timeout = smtpTimeout
	}
	tlsConfig := opts.tlsConfig()
	s := &SMTP{host: opts.Host, sender: opts.Sender, timeout: opts.Timeout}

	var port int
	var encryption gomail.Option
	switch opts.TLS {
	case "", TLSStartTLS:
		port, encryption = 587, gomail.WithTLSPolicy(gomail.TLSMandatory)
	case TLSImplicit:
		port, encryption = 465, gomail.WithSSL()
		s.tls = tlsConfig
	case TLSNone:
		port, encryption = 25, gomail.WithTLSPolicy(gomail.NoTLS)
	default:
		return nil, fmt.Errorf("mail: smtp: %w TLS mode %q: must be starttls, tls or none", ErrInvalid, opts.TLS)
	}
	if opts.Port != 0 {
		port = opts.Port
	}

	s.options = []gomail.Option{
		gomail.WithPort(port),
		encryption,
		gomail.WithTLSConfig(tlsConfig),
		gomail.WithTimeout(opts.Timeout),
		// NOOP and RSET are for reused connections. Here they'd only add ways to fail.
		gomail.WithoutNoop(),
		gomail.WithoutRset(),
	}
	if opts.Username != "" {
		s.options = append(s.options, authOptions(opts.Username, opts.Password)...)
	}
	if _, err := gomail.NewClient(s.host, s.options...); err != nil {
		return nil, fmt.Errorf("mail: smtp: %w options: %w", ErrInvalid, err)
	}
	return s, nil
}

func (o SMTPOptions) tlsConfig() *tls.Config {
	config := &tls.Config{MinVersion: tls.VersionTLS12}
	if o.TLSConfig != nil {
		config = o.TLSConfig.Clone()
	}
	if config.ServerName == "" {
		config.ServerName = o.Host
	}
	if config.MinVersion == 0 {
		config.MinVersion = tls.VersionTLS12
	}
	return config
}

// authOptions prefers the strongest mechanism the server offers. go-mail's own discovery isn't used because it
// takes a connection made by a custom dialer for an unencrypted one. PLAIN and LOGIN check for encryption
// themselves.
func authOptions(username, password string) []gomail.Option {
	return []gomail.Option{
		gomail.WithOpportunisticSMTPAuth(
			gomail.SMTPAuthSCRAMSHA256PLUS, gomail.SMTPAuthSCRAMSHA256,
			gomail.SMTPAuthSCRAMSHA1PLUS, gomail.SMTPAuthSCRAMSHA1,
			gomail.SMTPAuthCramMD5, gomail.SMTPAuthPlain, gomail.SMTPAuthLogin,
		),
		gomail.WithUsername(username),
		gomail.WithPassword(password),
	}
}

// Send implements Mailer.
func (s *SMTP) Send(ctx context.Context, msg Message) error {
	if err := msg.validate(); err != nil {
		return &PermanentError{Err: fmt.Errorf("mail: smtp: %w", err)}
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	m := s.compose(msg)
	err := s.deliver(ctx, m)
	if err == nil || m.IsDelivered() {
		return nil
	}
	code := replyCode(err)
	if code != 0 {
		err = &ReplyError{Code: code, Err: err}
	}
	if code >= 500 && code <= 599 {
		return &PermanentError{Err: fmt.Errorf("mail: smtp: %w", err)}
	}
	if ctx.Err() != nil {
		return fmt.Errorf("mail: smtp: %w: %w", ctx.Err(), err)
	}
	return fmt.Errorf("mail: smtp: %w", err)
}

// compose builds the MIME message. The addresses were validated, so they are set without parsing them again.
func (s *SMTP) compose(msg Message) *gomail.Msg {
	m := gomail.NewMsg(gomail.WithNoDefaultUserAgent())
	m.FromMailAddress(&netmail.Address{Name: s.sender.Name, Address: s.sender.Address})
	m.ToMailAddress(&netmail.Address{Address: msg.To})
	if s.sender.ReplyTo != "" {
		m.ReplyToMailAddress(&netmail.Address{Address: s.sender.ReplyTo})
	}
	m.Subject(msg.Subject)
	m.SetBodyString(gomail.TypeTextPlain, msg.Text)
	if msg.HTML != "" {
		m.AddAlternativeString(gomail.TypeTextHTML, msg.HTML)
	}
	return m
}

// deliver sends m over a new connection. go-mail only watches the context while dialing, so deliver closes the
// connection when ctx ends, which interrupts whatever go-mail is waiting for.
func (s *SMTP) deliver(ctx context.Context, m *gomail.Msg) error {
	stop := func() bool { return true }
	dial := func(dialCtx context.Context, network, address string) (net.Conn, error) {
		conn, err := s.dial(dialCtx, network, address)
		if err != nil {
			return nil, err
		}
		stop = context.AfterFunc(ctx, func() { _ = conn.Close() })
		return conn, nil
	}
	defer func() { stop() }()

	options := append([]gomail.Option{gomail.WithDialContextFunc(dial)}, s.options...)
	client, err := gomail.NewClient(s.host, options...)
	if err != nil {
		return err
	}
	return client.DialAndSendWithContext(ctx, m)
}

func (s *SMTP) dial(ctx context.Context, network, address string) (net.Conn, error) {
	if s.tls == nil {
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	return (&tls.Dialer{Config: s.tls}).DialContext(ctx, network, address)
}

// replyCode returns the SMTP reply code that caused err, or 0 if the server didn't send one.
func replyCode(err error) int {
	if sendErr, ok := errors.AsType[*gomail.SendError](err); ok {
		return sendErr.ErrorCode()
	}
	if reply, ok := errors.AsType[*textproto.Error](err); ok {
		return reply.Code
	}
	return 0
}
