package humamcp

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func callHandler(t *testing.T, h http.HandlerFunc, logger *slog.Logger) *mcp.CallToolResult {
	t.Helper()
	tl := &tool{
		operation:  &huma.Operation{Method: http.MethodGet, Responses: map[string]*huma.Response{"302": {}}},
		definition: &mcp.Tool{Name: "probe"},
		path:       []pathPart{{literal: "/probe"}},
	}
	c := caller{api: h, maxResponse: 40, logger: logger}
	return c.call(t.Context(), tl, nil)
}

func TestResultFromResponse(t *testing.T) {
	respond := func(status int, contentType, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "/elsewhere")
			if contentType != "" {
				w.Header().Set("Content-Type", contentType)
			}
			w.WriteHeader(http.StatusEarlyHints)
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}
	}
	const problem = `{"status":409,"title":"Conflict"}`
	for _, tt := range []struct {
		name       string
		handler    http.HandlerFunc
		text       string
		isError    bool
		structured string
	}{
		{"object", respond(200, "application/json", `{"a":1}`+"\n"), `{"a":1}`, false, `{"a":1}`},
		{"array", respond(200, "application/json", `[1]`), `[1]`, false, ""},
		{"text", respond(200, "text/markdown; charset=utf-8", "# {hi}"), "# {hi}", false, ""},
		{"no content", respond(204, "", ""), "204 No Content", false, ""},
		{"nothing written", func(http.ResponseWriter, *http.Request) {}, "200 OK", false, ""},
		{"binary", respond(200, "image/png", "\x89PNG"), "200 OK: 4 bytes of image/png, which can't be shown as text", false, ""},
		{"documented redirect", respond(302, "", "ignored"), "302 Found: /elsewhere", false, ""},
		{"undocumented redirect", respond(307, "", ""), "307 Temporary Redirect: /elsewhere", true, ""},
		{"problem", respond(409, "application/problem+json", problem), problem, true, ""},
		{"text error", respond(404, "text/plain", "no route"), "404 Not Found: no route", true, ""},
		{"empty error", respond(502, "", ""), "502 Bad Gateway", true, ""},
		{"at the limit", respond(200, "text/plain", string(bytes.Repeat([]byte("x"), 40))), string(bytes.Repeat([]byte("x"), 40)), false, ""},
		{
			"too long", respond(201, "text/plain", string(bytes.Repeat([]byte("x"), 41))),
			"The call succeeded (201 Created), but its response is left out because it is longer than 40 bytes.", true, "",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			res := callHandler(t, tt.handler, slog.New(slog.DiscardHandler))
			if got := resultText(t, res); got != tt.text || res.IsError != tt.isError {
				t.Errorf("got %q (error %v), want %q (error %v)", got, res.IsError, tt.text, tt.isError)
			}
			structured, _ := res.StructuredContent.(json.RawMessage)
			if string(structured) != tt.structured {
				t.Errorf("structured = %s, want %s", structured, tt.structured)
			}
		})
	}
}

func TestPanicBecomesAToolErrorAndIsLogged(t *testing.T) {
	var logs bytes.Buffer
	res := callHandler(t, func(http.ResponseWriter, *http.Request) { panic("secret detail") }, slog.New(slog.NewTextHandler(&logs, nil)))
	if got := resultText(t, res); !res.IsError || got != "internal error: the API failed to answer" {
		t.Errorf("got %q", got)
	}
	assertContains(t, logs.String(), "secret detail", "tool=probe", "call_test.go")
}
