package humamcp

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2"
)

type filter struct {
	State string `json:"state,omitempty"`
	Min   int    `json:"min,omitempty"`
}

func requestTools(t *testing.T) map[string]*tool {
	return operationTools(t, Options{}, func(api huma.API) {
		huma.Register(api, huma.Operation{OperationID: "query", Method: http.MethodGet, Path: "/query"}, noop[struct {
			Joined   []string `query:"joined"`
			Exploded []string `query:"exploded,explode"`
			Filter   filter   `query:"filter,deepObject"`
			Limit    int      `query:"limit"`
			Trace    string   `header:"X-Trace"`
		}, struct{}])
		huma.Register(api, huma.Operation{OperationID: "path", Method: http.MethodGet, Path: "/a/{id}/b/{name}"}, noop[struct {
			ID   string `path:"id"`
			Name string `path:"name"`
		}, struct{}])
		huma.Register(api, huma.Operation{OperationID: "shared", Method: http.MethodPut, Path: "/shared/{id}"}, noop[struct {
			ID     string `path:"id"`
			Query  string `query:"id"`
			Header string `header:"id"`
			Body   struct {
				ID string `json:"id"`
			}
		}, struct{}])
		huma.Register(api, huma.Operation{OperationID: "patch", Method: http.MethodPatch, Path: "/patch"}, noop[struct {
			Body struct {
				Title  string  `json:"title,omitempty"`
				Due    *string `json:"due,omitempty" nullable:"true"`
				Anyway any     `json:"anyway,omitempty"`
			}
		}, struct{}])
		huma.Register(api, huma.Operation{OperationID: "optional", Method: http.MethodPost, Path: "/optional"}, noop[struct {
			Body *struct {
				Name string `json:"name"`
			}
		}, struct{}])
		huma.Register(api, huma.Operation{OperationID: "list", Method: http.MethodPost, Path: "/list"}, noop[struct{ Body []int }, struct{}])
	})
}

func newTestRequest(t *testing.T, tl *tool, args string) (*http.Request, error) {
	t.Helper()
	var parsed map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args), &parsed); err != nil {
		t.Fatal(err)
	}
	return tl.newRequest(t.Context(), "/api", parsed)
}

func TestRequestFromArguments(t *testing.T) {
	tools := requestTools(t)
	for _, tt := range []struct {
		name, tool, args string
		target, body     string
		header           [2]string
	}{
		{name: "no arguments", tool: "query", args: `{}`, target: "/api/query"},
		{name: "comma-separated", tool: "query", args: `{"joined":["a","b&c"]}`, target: "/api/query?joined=a%2Cb%26c"},
		{name: "exploded", tool: "query", args: `{"exploded":["a,1","b"]}`, target: "/api/query?exploded=a%2C1&exploded=b"},
		{name: "empty arrays", tool: "query", args: `{"joined":[],"exploded":[]}`, target: "/api/query"},
		{name: "deep object", tool: "query", args: `{"filter":{"state":"open","min":2}}`, target: "/api/query?filter%5Bmin%5D=2&filter%5Bstate%5D=open"},
		{name: "large number", tool: "query", args: `{"limit":9007199254740993}`, target: "/api/query?limit=9007199254740993"},
		{name: "null parameter", tool: "query", args: `{"limit":null}`, target: "/api/query"},
		{name: "header", tool: "query", args: `{"X-Trace":"t 1"}`, target: "/api/query", header: [2]string{"X-Trace", "t 1"}},
		{name: "escaped path", tool: "path", args: `{"id":"x/../y?z","name":"{id} 100%"}`, target: "/api/a/x%2F..%2Fy%3Fz/b/%7Bid%7D%20100%25"},
		{
			name: "shared names", tool: "shared", args: `{"id":"p","query_id":"q","header_id":"h","body_id":"b"}`,
			target: "/api/shared/p?id=q", body: `{"id":"b"}`, header: [2]string{"Id", "h"},
		},
		{name: "null clears a nullable field", tool: "patch", args: `{"due":null}`, target: "/api/patch", body: `{"due":null}`},
		{name: "null reaches an untyped field", tool: "patch", args: `{"anyway":null}`, target: "/api/patch", body: `{"anyway":null}`},
		{name: "null means omitted otherwise", tool: "patch", args: `{"title":null}`, target: "/api/patch", body: `{}`},
		{name: "omitted field", tool: "patch", args: `{"title":"x"}`, target: "/api/patch", body: `{"title":"x"}`},
		{name: "optional body", tool: "optional", args: `{}`, target: "/api/optional"},
		{name: "whole body", tool: "list", args: `{"body":[1,2]}`, target: "/api/list", body: `[1,2]`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, err := newTestRequest(t, tools[tt.tool], tt.args)
			if err != nil {
				t.Fatal(err)
			}
			if r.RequestURI != tt.target || r.URL.RequestURI() != tt.target {
				t.Errorf("target = %s (URL %s), want %s", r.RequestURI, r.URL, tt.target)
			}
			body, _ := io.ReadAll(r.Body)
			if string(body) != tt.body {
				t.Errorf("body = %s, want %s", body, tt.body)
			}
			if hasType := r.Header.Get("Content-Type") != ""; hasType != (tt.body != "") {
				t.Errorf("Content-Type = %q", r.Header.Get("Content-Type"))
			}
			if tt.header[0] != "" && r.Header.Get(tt.header[0]) != tt.header[1] {
				t.Errorf("headers = %v", r.Header)
			}
		})
	}
}

func TestRequestRejectsArguments(t *testing.T) {
	tools := requestTools(t)
	for _, tt := range []struct{ name, tool, args, want string }{
		{"unknown", "optional", `{"name":"x","zeta":1,"alpha":2}`, "unknown arguments: alpha, zeta (known: name)"},
		{"missing path", "path", `{"id":"1"}`, `missing required argument "name"`},
		{"null path", "path", `{"id":null,"name":"x"}`, `missing required argument "id"`},
		{"empty path", "path", `{"id":"","name":"x"}`, `argument "id" can't be ""`},
		{"dot segment", "path", `{"id":"..","name":"x"}`, `argument "id" can't be ".."`},
		{"comma in a joined item", "query", `{"joined":["a,b"]}`, `can't contain a comma`},
		{"deep object", "query", `{"filter":"open"}`, `must be an object`},
		{"header injection", "query", `{"X-Trace":"a\r\nb"}`, `control characters`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := newTestRequest(t, tools[tt.tool], tt.args)
			if err == nil {
				t.Fatal("no error")
			}
			assertContains(t, err.Error(), tt.want)
		})
	}
}

func TestParsePath(t *testing.T) {
	arguments := []argument{{key: "id", in: inPath}, {key: "rest", in: inPath}}
	tl := &tool{}
	var err error
	if tl.path, err = parsePath("/x/{id:[0-9]{2}}/{rest...}", arguments); err != nil {
		t.Fatal(err)
	}
	if got, err := tl.expandPath(map[string]string{"id": "12", "rest": "a"}); err != nil || got != "/x/12/a" {
		t.Errorf("got %q, %v", got, err)
	}
	for _, bad := range []string{"/{id", "/{other}"} {
		if _, err := parsePath(bad, arguments); err == nil {
			t.Errorf("%s: no error", bad)
		}
	}
}
