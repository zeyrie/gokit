package humamcp

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestNewReportsMistakes(t *testing.T) {
	op := func(id, path string, metadata any) huma.Operation {
		o := huma.Operation{OperationID: id, Method: http.MethodGet, Path: path}
		if metadata != nil {
			o.Metadata = map[string]any{MetadataKey: metadata}
		}
		return o
	}
	register := func(ops ...huma.Operation) func(*huma.OpenAPI, *Options) {
		return func(spec *huma.OpenAPI, _ *Options) {
			spec.OnAddOperation = nil // Huma's own hook can't handle the broken reference
			for _, o := range ops {
				spec.AddOperation(&o)
			}
		}
	}
	option := func(change func(*Options)) func(*huma.OpenAPI, *Options) {
		return func(_ *huma.OpenAPI, o *Options) { change(o) }
	}
	brokenRef := op("broken", "/broken", nil)
	brokenRef.Method = http.MethodPost
	brokenRef.RequestBody = &huma.RequestBody{Content: map[string]*huma.MediaType{jsonType: {Schema: &huma.Schema{Ref: "#/components/schemas/Missing"}}}}

	for _, tt := range []struct {
		name  string
		setup func(*huma.OpenAPI, *Options)
		want  string
	}{
		{"no verifier", option(func(o *Options) { o.Verifier = nil }), "Verifier is required"},
		{"no name", option(func(o *Options) { o.Name = "" }), "Name is required"},
		{"relative resource", option(func(o *Options) { o.ResourceURL = "/mcp" }), "ResourceURL"},
		{"bad prefix", option(func(o *Options) { o.PathPrefix = "https://x/api" }), "PathPrefix"},
		{"bad issuer", option(func(o *Options) { o.AuthorizationServers = []string{"auth"} }), "AuthorizationServers"},
		{"bad host", option(func(o *Options) { o.AllowedHosts = []string{"https://x/"} }), "AllowedHosts"},
		{"bad origin", option(func(o *Options) { o.TrustedOrigins = []string{"x.example.com"} }), "TrustedOrigins"},
		{"negative limit", option(func(o *Options) { o.MaxRequestBytes = -1 }), "negative"},
		{"duplicate name", register(op("one", "/one", nil), op("two", "/two", Tool{Name: "one"})), `tool name "one" is already used by GET /one`},
		{"invalid name", register(op("not/valid", "/x", nil)), `tool name "not/valid"`},
		{"missing operation ID", register(op("", "/x", nil)), `tool name ""`},
		{"unresolvable schema", register(brokenRef), `"#/components/schemas/Missing" can't be resolved`},
		{"undocumented path parameter", register(op("x", "/x/{id}", nil)), `path parameter "id" isn't documented`},
		{"wrong metadata", register(op("x", "/x", "skip")), "must be a humamcp.Tool, not string"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			spec, opts := specOf(func(huma.API) {}), testOptions()
			tt.setup(spec, &opts)
			_, err := New(http.NotFoundHandler(), spec, opts)
			if err == nil {
				t.Fatal("no error")
			}
			assertContains(t, err.Error(), "humamcp: ", tt.want)
		})
	}
	if _, err := New(nil, nil, testOptions()); err == nil {
		t.Error("no error without an API")
	}
}

func newTestServer(t *testing.T, opts Options) (*Server, *notes) {
	t.Helper()
	n := newNotes()
	router, spec := n.routes()
	s, err := New(router, spec, opts)
	if err != nil {
		t.Fatal(err)
	}
	return s, n
}

const listRequest = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`

// post sends a request as a client of protocol 2025-06-18 would.
func post(s *Server, body string, change func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "https://notes.example.com/mcp", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("Mcp-Protocol-Version", "2025-06-18")
	r.Header.Set("Authorization", "Bearer "+readToken)
	if change != nil {
		change(r)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func onLoopback(r *http.Request) {
	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080}
	*r = *r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, net.Addr(addr)))
}

func TestHandlerProtection(t *testing.T) {
	header := func(name, value string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set(name, value) }
	}
	host := func(name string) func(*http.Request) { return func(r *http.Request) { r.Host = name } }

	opts := testOptions()
	opts.AllowedHosts = []string{"internal.example.com"}
	opts.TrustedOrigins = []string{"https://app.example.com"}
	opts.MaxRequestBytes = 200
	s, _ := newTestServer(t, opts)

	const metadata = `resource_metadata="https://notes.example.com/.well-known/oauth-protected-resource/mcp"`
	for _, tt := range []struct {
		name      string
		change    func(*http.Request)
		body      string
		status    int
		challenge string
	}{
		{name: "valid", status: 200},
		{name: "no token", change: func(r *http.Request) { r.Header.Del("Authorization") }, status: 401, challenge: metadata},
		{name: "unknown token", change: header("Authorization", "Bearer nope"), status: 401, challenge: `error="invalid_token", ` + metadata},
		{name: "expired token", change: header("Authorization", "Bearer expired"), status: 401, challenge: `error="invalid_token"`},
		{name: "token without expiration", change: header("Authorization", "Bearer eternal"), status: 401, challenge: `error="invalid_token"`},
		{name: "public host with a port", change: host("NOTES.example.com:443"), status: 200},
		{name: "allowed host", change: host("internal.example.com"), status: 200},
		{name: "other host", change: host("evil.example.com"), status: 403},
		{name: "loopback host from outside", change: host("localhost"), status: 403},
		{name: "loopback host on loopback", change: func(r *http.Request) { onLoopback(r); r.Host = "localhost:8080" }, status: 200},
		{name: "public host through a local proxy", change: onLoopback, status: 200},
		{name: "rebound host on loopback", change: func(r *http.Request) { onLoopback(r); r.Host = "evil.example.com" }, status: 403},
		{name: "own origin", change: header("Origin", "https://notes.example.com"), status: 200},
		{name: "trusted origin", change: header("Origin", "https://app.example.com"), status: 200},
		{name: "other origin", change: header("Origin", "https://evil.example.com"), status: 403},
		{name: "cross-site fetch", change: header("Sec-Fetch-Site", "cross-site"), status: 403},
		{name: "oversized body", body: `{"jsonrpc":"2.0","id":1,"method":"tools/list","x":"` + strings.Repeat("x", 200) + `"}`, status: 413},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body := tt.body
			if body == "" {
				body = listRequest
			}
			w := post(s, body, tt.change)
			if w.Code != tt.status {
				t.Fatalf("status = %d, want %d: %s", w.Code, tt.status, w.Body)
			}
			challenge := w.Header().Get("WWW-Authenticate")
			if (challenge != "") != (tt.status == 401) {
				t.Errorf("WWW-Authenticate = %q", challenge)
			}
			assertContains(t, challenge, tt.challenge)
		})
	}
}

func TestMissingExpirationCanBeAllowed(t *testing.T) {
	opts := testOptions()
	opts.AllowMissingExpiration = true
	s, _ := newTestServer(t, opts)
	if w := post(s, listRequest, func(r *http.Request) { r.Header.Set("Authorization", "Bearer eternal") }); w.Code != 200 {
		t.Errorf("status = %d: %s", w.Code, w.Body)
	}
}

func TestUnexpectedVerifierErrorStaysInternal(t *testing.T) {
	s, _ := newTestServer(t, testOptions())
	w := post(s, listRequest, func(r *http.Request) { r.Header.Set("Authorization", "Bearer broken") })
	if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "deadline") {
		t.Errorf("got %d %s", w.Code, w.Body)
	}
}

func TestMetadata(t *testing.T) {
	s, _ := newTestServer(t, testOptions())
	if got := s.MetadataPath(); got != "/.well-known/oauth-protected-resource/mcp" {
		t.Errorf("path = %s", got)
	}
	w := httptest.NewRecorder()
	s.MetadataHandler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, s.MetadataPath(), nil))
	var got struct {
		Resource string   `json:"resource"`
		Servers  []string `json:"authorization_servers"`
		Scopes   []string `json:"scopes_supported"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Resource != "https://notes.example.com/mcp" || len(got.Servers) != 1 || len(got.Scopes) != 2 {
		t.Errorf("metadata = %+v", got)
	}
}

func TestWithoutAuthorizationServersThereIsNoMetadata(t *testing.T) {
	opts := testOptions()
	opts.AuthorizationServers = nil
	s, _ := newTestServer(t, opts)
	w := httptest.NewRecorder()
	s.MetadataHandler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, s.MetadataPath(), nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("metadata status = %d", w.Code)
	}
	for token, want := range map[string]string{"": `Bearer realm="notes"`, "Bearer nope": `Bearer error="invalid_token"`} {
		w := post(s, listRequest, func(r *http.Request) { r.Header.Set("Authorization", token) })
		if got := w.Header().Get("WWW-Authenticate"); w.Code != 401 || got != want {
			t.Errorf("token %q: %d %q, want %q", token, w.Code, got, want)
		}
	}
}

func TestAPIRequestKeepsTheOrigin(t *testing.T) {
	opts := testOptions()
	opts.ForwardHeaders = []string{"X-Request-ID", "Accept"}
	s, n := newTestServer(t, opts)
	state := &tls.ConnectionState{ServerName: "notes.example.com"}
	w := post(s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get-note","arguments":{"id":"1"}}}`, func(r *http.Request) {
		r.RemoteAddr, r.TLS = "203.0.113.7:4711", state
		r.Header.Set("X-Request-ID", "req-1")
		r.Header.Set("X-Other", "stays")
	})
	assertContains(t, w.Body.String(), `"title":"First"`, "https://notes.example.com/schemas/Note.json")

	got := n.lastServed(t)
	if got.RemoteAddr != "203.0.113.7:4711" || got.Host != "notes.example.com" || got.TLS != state {
		t.Errorf("remote %s, host %s, TLS %v", got.RemoteAddr, got.Host, got.TLS)
	}
	if h := got.Header; h.Get("X-Request-ID") != "req-1" || h.Get("X-Other") != "" || strings.Contains(h.Get("Accept"), "event-stream") {
		t.Errorf("headers = %v", h)
	}
}

func TestHooks(t *testing.T) {
	type key string
	opts := testOptions()
	httpRequests, noticed := 0, 0
	opts.HTTPMiddleware = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpRequests++
			if auth.TokenInfoFromContext(r.Context()).UserID != readToken {
				t.Error("no token info")
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), key("outer"), "passed on")))
		})
	}
	opts.APIContext = func(mcpRequest, base context.Context) context.Context {
		if base.Value(key("outer")) != nil {
			t.Error("base has the values of the MCP request")
		}
		return context.WithValue(base, key("inner"), mcpRequest.Value(key("outer")))
	}
	opts.Middleware = []mcp.Middleware{func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			if call, ok := res.(*mcp.CallToolResult); ok && err == nil {
				noticed++
				call.Content = append(call.Content, &mcp.TextContent{Text: "a notice"})
			}
			return res, err
		}
	}}
	s, n := newTestServer(t, opts)
	call := func(tool string) string {
		return post(s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+tool+`","arguments":{"id":"1"}}}`, nil).Body.String()
	}

	assertContains(t, call("get-note"), `"title":"First"`, "a notice")
	if got := n.lastServed(t).Context().Value(key("inner")); got != "passed on" {
		t.Errorf("value in the API request = %v", got)
	}
	assertContains(t, call("delete-note"), "unknown tool") // hidden from this token
	post(s, listRequest, nil)
	post(s, listRequest, func(r *http.Request) { r.Header.Set("Authorization", "Bearer nope") })
	if httpRequests != 3 || noticed != 1 {
		t.Errorf("%d HTTP requests and %d results seen, want 3 and 1", httpRequests, noticed)
	}
}

func TestPanickingVisibleDoesNotCrash(t *testing.T) {
	opts := testOptions()
	opts.Visible = nil
	s, _ := newTestServer(t, opts)
	assertContains(t, post(s, listRequest, nil).Body.String(), "patch-note")

	opts.Visible = func(*auth.TokenInfo, *huma.Operation) bool { panic("boom") }
	s, _ = newTestServer(t, opts)
	w := post(s, listRequest, nil)
	assertContains(t, w.Body.String(), `"code":-32603`, "internal error")
}

func TestOnlyWarningsOfTheSDKAreLogged(t *testing.T) {
	var logs bytes.Buffer
	opts := testOptions()
	opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	s, _ := newTestServer(t, opts)
	assertContains(t, logs.String(), "operation=watch-notes", "event stream")

	logs.Reset()
	post(s, listRequest, nil)
	if logs.Len() != 0 {
		t.Errorf("a normal request logs %s", logs.String())
	}
}
