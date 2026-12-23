package humamcp

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/danielgtaylor/huma/v2/sse"
	"github.com/go-chi/chi/v5"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	apiPrefix  = "/api/v1"
	readToken  = "read-token"
	writeToken = "write-token"
)

// notes is a small API behind bearer tokens: reading needs any token, writing the write token.
type notes struct {
	mu     sync.Mutex
	byID   map[string]note
	served []*http.Request // every request that reached the API

	waiting  chan struct{} // receives when wait-note starts
	release  chan struct{} // closed to let wait-note finish
	canceled chan bool     // receives whether wait-note was canceled
}

type note struct {
	ID    string  `json:"id"`
	Title string  `json:"title"`
	Due   *string `json:"due"`
}

type noteOutput struct{ Body note }

type noteID struct {
	ID string `path:"id" doc:"Note ID."`
}

type patchNote struct {
	ID   string `path:"id"`
	Body struct {
		Title string      `json:"title,omitempty" minLength:"1"`
		Due   optionalDue `json:"due,omitempty"`
	}
}

// optionalDue tells an omitted field from an explicit null.
type optionalDue struct {
	Sent, Null bool
	Value      string
}

func (o *optionalDue) UnmarshalJSON(raw []byte) error {
	o.Sent = true
	if string(raw) == "null" {
		o.Null = true
		return nil
	}
	return json.Unmarshal(raw, &o.Value)
}

func (optionalDue) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{Type: huma.TypeString, Nullable: true}
}

func newNotes() *notes {
	due := "monday"
	return &notes{
		byID:     map[string]note{"1": {ID: "1", Title: "First", Due: &due}},
		waiting:  make(chan struct{}, 1),
		release:  make(chan struct{}),
		canceled: make(chan bool, 1),
	}
}

// routes mounts the API below apiPrefix and returns the root router with its OpenAPI document.
func (n *notes) routes() (*chi.Mux, *huma.OpenAPI) {
	root := chi.NewRouter()
	var spec *huma.OpenAPI
	root.Route(apiPrefix, func(r chi.Router) {
		r.Use(n.authorize)
		api := humachi.New(r, huma.DefaultConfig("Notes", "1"))
		n.register(api)
		spec = api.OpenAPI()
	})
	return root, spec
}

func (n *notes) authorize(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.mu.Lock()
		n.served = append(n.served, r)
		n.mu.Unlock()
		allowed := []string{"Bearer " + writeToken}
		if r.Method == http.MethodGet {
			allowed = append(allowed, "Bearer "+readToken)
		}
		if !slices.Contains(allowed, r.Header.Get("Authorization")) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"title":"Forbidden","status":403}`))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (n *notes) lastServed(t *testing.T) *http.Request {
	t.Helper()
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.served) == 0 {
		t.Fatal("no request reached the API")
	}
	return n.served[len(n.served)-1]
}

func (n *notes) register(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "get-note", Method: http.MethodGet, Path: "/notes/{id}", Summary: "Get a note"}, n.get)
	huma.Register(api, huma.Operation{OperationID: "patch-note", Method: http.MethodPatch, Path: "/notes/{id}", Summary: "Change a note"}, n.patch)
	huma.Register(api, huma.Operation{OperationID: "delete-note", Method: http.MethodDelete, Path: "/notes/{id}", Summary: "Delete a note"},
		func(context.Context, *noteID) (*struct{}, error) { return nil, nil })
	huma.Register(api, huma.Operation{OperationID: "panic-note", Method: http.MethodGet, Path: "/panic", Summary: "Panic"},
		func(context.Context, *struct{}) (*noteOutput, error) { panic("secret detail") })
	huma.Register(api, huma.Operation{OperationID: "wait-note", Method: http.MethodGet, Path: "/wait", Summary: "Wait"}, n.wait)
	sse.Register(api, huma.Operation{OperationID: "watch-notes", Method: http.MethodGet, Path: "/watch"},
		map[string]any{"note": note{}}, func(context.Context, *struct{}, sse.Sender) {})
}

func (n *notes) get(_ context.Context, in *noteID) (*noteOutput, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	found, ok := n.byID[in.ID]
	if !ok {
		return nil, huma.Error404NotFound("no such note")
	}
	return &noteOutput{Body: found}, nil
}

func (n *notes) patch(_ context.Context, in *patchNote) (*noteOutput, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	changed, ok := n.byID[in.ID]
	if !ok {
		return nil, huma.Error404NotFound("no such note")
	}
	if in.Body.Title != "" {
		changed.Title = in.Body.Title
	}
	if in.Body.Due.Sent {
		changed.Due = nil
		if !in.Body.Due.Null {
			changed.Due = &in.Body.Due.Value
		}
	}
	n.byID[in.ID] = changed
	return &noteOutput{Body: changed}, nil
}

// wait blocks until the request is canceled or released.
func (n *notes) wait(ctx context.Context, _ *struct{}) (*noteOutput, error) {
	n.waiting <- struct{}{}
	select {
	case <-ctx.Done():
		n.canceled <- true
		return nil, ctx.Err()
	case <-n.release:
		n.canceled <- false
		return &noteOutput{}, nil
	}
}

func verifyTestToken(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	info := &auth.TokenInfo{UserID: token, Scopes: []string{"read"}, Expiration: time.Now().Add(time.Hour)}
	switch token {
	case readToken:
	case writeToken:
		info.Scopes = append(info.Scopes, "write")
	case "expired":
		info.Expiration = time.Now().Add(-time.Hour)
	case "eternal":
		info.Expiration = time.Time{}
	case "broken":
		return nil, context.DeadlineExceeded
	default:
		return nil, auth.ErrInvalidToken
	}
	return info, nil
}

func visibleByScope(info *auth.TokenInfo, op *huma.Operation) bool {
	return op.Method == http.MethodGet || slices.Contains(info.Scopes, "write")
}

func testOptions() Options {
	return Options{
		Name:                 "notes",
		Version:              "1",
		ResourceURL:          "https://notes.example.com/mcp",
		PathPrefix:           apiPrefix,
		Verifier:             verifyTestToken,
		Visible:              visibleByScope,
		AuthorizationServers: []string{"https://auth.example.com"},
		Scopes:               []string{"read", "write"},
	}
}

// operationTools registers operations with setup and returns their tools.
func operationTools(t *testing.T, opts Options, setup func(api huma.API)) map[string]*tool {
	t.Helper()
	tools, err := buildTools(specOf(setup), withTestDefaults(t, opts))
	if err != nil {
		t.Fatal(err)
	}
	return tools
}

func specOf(setup func(api huma.API)) *huma.OpenAPI {
	api := humachi.New(chi.NewRouter(), huma.DefaultConfig("test", "1"))
	setup(api)
	return api.OpenAPI()
}

func withTestDefaults(t *testing.T, opts Options) Options {
	t.Helper()
	if opts.Name == "" {
		forward := opts.ForwardHeaders
		opts = testOptions()
		opts.ForwardHeaders = forward
	}
	opts, err := opts.withDefaults()
	if err != nil {
		t.Fatal(err)
	}
	return opts
}

func resultText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if len(res.Content) != 1 {
		t.Fatalf("result has %d content blocks", len(res.Content))
	}
	return res.Content[0].(*mcp.TextContent).Text
}

func assertContains(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Errorf("%q doesn't contain %q", got, want)
		}
	}
}
