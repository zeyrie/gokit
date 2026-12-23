package humamcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	legacyVersion  = "2025-06-18"
	currentVersion = "2026-07-28"
)

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// serve runs the notes API and its MCP server on one router, as an application would.
func serve(t *testing.T) (url string, n *notes) {
	t.Helper()
	n = newNotes()
	router, spec := n.routes()
	s, err := New(router, spec, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	router.Handle("/mcp", s.Handler())
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return srv.URL + "/mcp", n
}

func connect(t *testing.T, url, token, version string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	session, err := client.Connect(t.Context(),
		&mcp.StreamableClientTransport{Endpoint: url, HTTPClient: &http.Client{Transport: bearer(token)}},
		&mcp.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	if got := session.InitializeResult().ProtocolVersion; got != version {
		t.Fatalf("negotiated %s, want %s", got, version)
	}
	return session
}

func forEachVersion(t *testing.T, run func(t *testing.T, version string)) {
	for _, version := range []string{legacyVersion, currentVersion} {
		t.Run(version, func(t *testing.T) { run(t, version) })
	}
}

func callTool(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

func TestToolListDependsOnTheTokenAndIsPrivate(t *testing.T) {
	forEachVersion(t, func(t *testing.T, version string) {
		url, _ := serve(t)
		for token, want := range map[string][]string{
			readToken:  {"get-note", "panic-note", "wait-note"},
			writeToken: {"delete-note", "get-note", "panic-note", "patch-note", "wait-note"},
		} {
			res, err := connect(t, url, token, version).ListTools(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, tool := range res.Tools {
				names = append(names, tool.Name)
			}
			slices.Sort(names)
			if !slices.Equal(names, want) {
				t.Errorf("%s sees %v, want %v", token, names, want)
			}
			if res.CacheScope != "private" || res.NextCursor != "" {
				t.Errorf("cacheScope = %q, nextCursor = %q", res.CacheScope, res.NextCursor)
			}
		}
	})
}

func TestHiddenToolLooksUnknown(t *testing.T) {
	forEachVersion(t, func(t *testing.T, version string) {
		url, n := serve(t)
		session := connect(t, url, readToken, version)
		failure := func(name string) jsonrpc.Error {
			_, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: map[string]any{"bogus": 1}})
			var wire *jsonrpc.Error
			if !errors.As(err, &wire) {
				t.Fatalf("%s: %v", name, err)
			}
			return *wire
		}
		hidden, unknown := failure("patch-note"), failure("no-such-tool")
		if hidden.Code != unknown.Code || hidden.Message != `unknown tool "patch-note"` || unknown.Message != `unknown tool "no-such-tool"` {
			t.Errorf("hidden: %+v, unknown: %+v", hidden, unknown)
		}
		if len(n.served) != 0 {
			t.Error("the call reached the API")
		}
	})
}

func TestReadAndWrite(t *testing.T) {
	forEachVersion(t, func(t *testing.T, version string) {
		url, _ := serve(t)
		session := connect(t, url, writeToken, version)

		patched := func(args map[string]any) note {
			res := callTool(t, session, "patch-note", args)
			if res.IsError {
				t.Fatal(resultText(t, res))
			}
			raw, err := json.Marshal(res.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			var got note
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			return got
		}
		if got := patched(map[string]any{"id": "1", "title": "Renamed"}); got.Title != "Renamed" || got.Due == nil {
			t.Errorf("an omitted field changed: %+v", got)
		}
		if got := patched(map[string]any{"id": "1", "due": nil}); got.Due != nil || got.Title != "Renamed" {
			t.Errorf("null didn't clear the field: %+v", got)
		}

		for _, tt := range []struct {
			tool string
			args map[string]any
			want string
		}{
			{"patch-note", map[string]any{"id": "1", "title": ""}, `"status":422`},
			{"patch-note", map[string]any{"id": "1", "tilte": "x"}, "unknown arguments: tilte"},
			{"get-note", map[string]any{"id": "a/b ?"}, `"status":404`},
			{"panic-note", nil, "internal error"},
		} {
			res := callTool(t, session, tt.tool, tt.args)
			if !res.IsError {
				t.Errorf("%s %v isn't an error", tt.tool, tt.args)
			}
			assertContains(t, resultText(t, res), tt.want)
		}
		if res := callTool(t, session, "delete-note", map[string]any{"id": "1"}); res.IsError || resultText(t, res) != "204 No Content" {
			t.Errorf("delete: %s", resultText(t, res))
		}
	})
}

// A client that goes away cancels the API request from protocol 2026-07-28 on. Before that version a disconnect
// isn't a cancellation, so the request runs to its end.
func TestDisconnect(t *testing.T) {
	for version, wantCanceled := range map[string]bool{legacyVersion: false, currentVersion: true} {
		t.Run(version, func(t *testing.T) {
			url, n := serve(t)
			session := connect(t, url, readToken, version)
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() {
				_, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "wait-note"})
				done <- err
			}()
			<-n.waiting
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Errorf("client error = %v", err)
			}

			// Release a request that isn't canceled, after giving a cancellation time to arrive.
			release := time.AfterFunc(500*time.Millisecond, func() { close(n.release) })
			defer release.Stop()
			if got := <-n.canceled; got != wantCanceled {
				t.Errorf("canceled = %v, want %v", got, wantCanceled)
			}
		})
	}
}
