package mail_test

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// hangUp as a reply makes the fake server close the connection instead of answering; silence makes it wait.
const (
	hangUp  = "hang up"
	silence = "silence"
)

// fakeSMTP is a small SMTP server for tests. It accepts everything unless replies says otherwise.
type fakeSMTP struct {
	// replies overrides the answer to a command ("MAIL", "RCPT", …), the greeting ("greeting") or the end
	// of the message ("message").
	replies map[string]string
	// extensions are advertised in the EHLO answer.
	extensions []string
	// startTLS is used for STARTTLS, implicitTLS from the first byte.
	startTLS, implicitTLS *tls.Config

	port int

	mu       sync.Mutex
	commands []string
	messages []string
}

func (f *fakeSMTP) start(t *testing.T) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f.port = listener.Addr().(*net.TCPAddr).Port
	if f.implicitTLS != nil {
		listener = tls.NewListener(listener, f.implicitTLS)
	}
	var connections sync.WaitGroup
	connections.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			connections.Go(func() { f.serve(conn) })
		}
	})
	t.Cleanup(func() {
		_ = listener.Close()
		connections.Wait()
	})
}

func (f *fakeSMTP) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	if !f.reply(conn, r, "greeting", "220 fake.example.com ESMTP") {
		return
	}
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		f.record(line)
		verb, _, _ := strings.Cut(line, " ")
		switch verb {
		case "EHLO":
			if !f.reply(conn, r, verb, f.ehlo()) {
				return
			}
		case "STARTTLS":
			if !f.reply(conn, r, verb, "220 go ahead") {
				return
			}
			conn = tls.Server(conn, f.startTLS)
			r = bufio.NewReader(conn)
		case "AUTH":
			if !f.reply(conn, r, verb, "235 2.7.0 welcome") {
				return
			}
		case "DATA":
			if !f.reply(conn, r, verb, "354 end with a dot") {
				return
			}
			if f.replies[verb] == "" && (!f.receive(r) || !f.reply(conn, r, "message", "250 2.0.0 queued")) {
				return
			}
		case "QUIT":
			f.reply(conn, r, verb, "221 bye")
			return
		default:
			if !f.reply(conn, r, verb, "250 2.1.0 ok") {
				return
			}
		}
	}
}

func (f *fakeSMTP) ehlo() string {
	lines := append([]string{"fake.example.com"}, f.extensions...)
	last := len(lines) - 1
	return strings.Join(append(prefixed("250-", lines[:last]), "250 "+lines[last]), "\r\n")
}

func prefixed(prefix string, lines []string) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = prefix + line
	}
	return out
}

// reply answers step and reports whether the conversation goes on.
func (f *fakeSMTP) reply(w io.Writer, r io.Reader, step, standard string) bool {
	answer := standard
	if override := f.replies[step]; override != "" {
		answer = override
	}
	switch answer {
	case hangUp:
		return false
	case silence:
		_, _ = io.Copy(io.Discard, r) // until the client gives up
		return false
	}
	_, err := fmt.Fprintf(w, "%s\r\n", answer)
	return err == nil
}

func (f *fakeSMTP) receive(r *bufio.Reader) bool {
	var message strings.Builder
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return false
		}
		if line == ".\r\n" {
			break
		}
		message.WriteString(line)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages = append(f.messages, message.String())
	return true
}

func (f *fakeSMTP) record(command string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commands = append(f.commands, command)
}

func (f *fakeSMTP) received() (commands, messages []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.commands...), append([]string(nil), f.messages...)
}

// testTLS returns a server certificate for 127.0.0.1 and example.com, borrowed from httptest, and a client
// configuration that trusts it.
func testTLS(t *testing.T) (server, client *tls.Config) {
	t.Helper()
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	return &tls.Config{Certificates: srv.TLS.Certificates}, &tls.Config{RootCAs: roots}
}
