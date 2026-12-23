package humamcp

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/sse"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type tree struct {
	Name     string `json:"name"`
	Children []tree `json:"children,omitempty"`
}

func noop[I, O any](context.Context, *I) (*O, error) { return nil, nil }

func decodeSchema(t *testing.T, schema any) map[string]any {
	t.Helper()
	raw, ok := schema.(json.RawMessage)
	if !ok {
		t.Fatalf("schema is %T", schema)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func propertyNames(schema map[string]any) []string {
	properties, _ := schema["properties"].(map[string]any)
	return slices.Sorted(maps.Keys(properties))
}

func TestUnsuitableOperationsAreLeftOut(t *testing.T) {
	setup := func(api huma.API) {
		op := func(id, method string) huma.Operation {
			return huma.Operation{OperationID: id, Method: method, Path: "/" + id}
		}
		huma.Register(api, op("plain", http.MethodGet), noop[struct{}, struct{}])
		sse.Register(api, op("stream", http.MethodGet), map[string]any{"x": tree{}}, func(context.Context, *struct{}, sse.Sender) {})
		huma.Register(api, op("upload", http.MethodPut), noop[struct {
			RawBody []byte `contentType:"text/plain"`
		}, struct{}])
		huma.Register(api, op("form", http.MethodPost), noop[struct {
			RawBody huma.MultipartFormFiles[struct {
				File huma.FormFile `form:"file"`
			}]
		}, struct{}])
		huma.Register(api, op("session", http.MethodGet), noop[struct {
			Session string `cookie:"session" required:"true"`
		}, struct{}])
		huma.Register(api, op("theme", http.MethodGet), noop[struct {
			Theme string `cookie:"theme"`
		}, struct{}])
		download := op("download", http.MethodGet)
		download.Responses = map[string]*huma.Response{"200": {Content: map[string]*huma.MediaType{"image/png": {}}}}
		huma.Register(api, download, noop[struct{}, struct{}])
		markdown := op("markdown", http.MethodGet)
		markdown.Responses = map[string]*huma.Response{"200": {Content: map[string]*huma.MediaType{"text/markdown": {}}}}
		huma.Register(api, markdown, noop[struct{}, struct{}])
		skipped := op("skipped", http.MethodGet)
		skipped.Metadata = map[string]any{MetadataKey: Tool{Skip: true}}
		huma.Register(api, skipped, noop[struct{}, struct{}])
		hidden := op("hidden", http.MethodGet)
		hidden.Hidden = true
		huma.Register(api, hidden, noop[struct{}, struct{}])
	}

	tools := operationTools(t, Options{}, setup)
	if got, want := slices.Sorted(maps.Keys(tools)), []string{"markdown", "plain", "theme"}; !slices.Equal(got, want) {
		t.Errorf("tools = %v, want %v", got, want)
	}
	if n := len(tools["theme"].arguments); n != 0 {
		t.Errorf("an optional cookie became an argument")
	}
	if tools := operationTools(t, Options{ForwardHeaders: []string{"cookie"}}, setup); tools["session"] == nil {
		t.Error("session is left out although cookies are forwarded")
	}
}

func TestInputSchema(t *testing.T) {
	tools := operationTools(t, Options{}, func(api huma.API) {
		huma.Register(api, huma.Operation{OperationID: "flat", Method: http.MethodPost, Path: "/flat/{id}"}, noop[struct {
			ID     string `path:"id" doc:"The ID."`
			Auth   string `header:"Authorization"`
			Accept string `header:"Accept"`
			Body   struct {
				Root   tree    `json:"root"`
				State  *string `json:"state" enum:"open,closed"`
				Secret string  `json:"secret,omitempty" hidden:"true"`
				Note   string  `json:"note,omitempty"`
			}
		}, struct{}])
		huma.Register(api, huma.Operation{OperationID: "shared", Method: http.MethodPost, Path: "/shared/{id}"}, noop[struct {
			Header string `header:"id"`
			Query  string `query:"id"`
			ID     string `path:"id"`
			Body   struct {
				ID string `json:"id"`
			}
		}, struct{}])
		huma.Register(api, huma.Operation{OperationID: "list", Method: http.MethodPost, Path: "/list"}, noop[struct{ Body []tree }, struct{}])
		huma.Register(api, huma.Operation{OperationID: "map", Method: http.MethodPost, Path: "/map"}, noop[struct{ Body map[string]int }, struct{}])
		huma.Register(api, huma.Operation{OperationID: "optional", Method: http.MethodPost, Path: "/optional"}, noop[struct {
			Body *struct {
				Name string `json:"name"`
			}
		}, struct{}])
	})

	for _, tt := range []struct {
		tool     string
		names    []string
		required []any
	}{
		{"flat", []string{"id", "note", "root", "state"}, []any{"id", "root", "state"}},
		{"shared", []string{"body_id", "header_id", "id", "query_id"}, []any{"id", "body_id"}},
		{"list", []string{"body"}, []any{"body"}},
		{"map", []string{"body"}, []any{"body"}},
		{"optional", []string{"name"}, nil},
	} {
		t.Run(tt.tool, func(t *testing.T) {
			schema := decodeSchema(t, tools[tt.tool].definition.InputSchema)
			if got := propertyNames(schema); !slices.Equal(got, tt.names) {
				t.Errorf("properties = %v, want %v", got, tt.names)
			}
			if got, _ := schema["required"].([]any); !slices.Equal(got, tt.required) {
				t.Errorf("required = %v, want %v", got, tt.required)
			}
			if schema["additionalProperties"] != false || schema["type"] != "object" {
				t.Errorf("not a closed object: %v", schema)
			}
		})
	}

	flat := decodeSchema(t, tools["flat"].definition.InputSchema)
	properties := flat["properties"].(map[string]any)
	if ref := properties["root"].(map[string]any)["$ref"]; ref != "#/$defs/Tree" {
		t.Errorf("root refers to %v", ref)
	}
	def := flat["$defs"].(map[string]any)["Tree"].(map[string]any)
	items := def["properties"].(map[string]any)["children"].(map[string]any)["items"].(map[string]any)
	if items["$ref"] != "#/$defs/Tree" || def["additionalProperties"] != false {
		t.Errorf("recursive definition = %v", def)
	}
	if enum := properties["state"].(map[string]any)["enum"].([]any); !slices.Contains(enum, nil) {
		t.Errorf("nullable enum lacks null: %v", enum)
	}
	if got := properties["id"].(map[string]any)["description"]; got != "The ID." {
		t.Errorf("description = %v", got)
	}
}

func TestSchemaKeepsDataAndDropsForeignKeywords(t *testing.T) {
	b := newSchemaBuilder(nil)
	got, err := b.convert(&huma.Schema{
		Type:          "object",
		Default:       map[string]any{"$ref": "data"},
		Discriminator: &huma.Discriminator{PropertyName: "kind"},
		Properties:    map[string]*huma.Schema{"$ref": {Type: "string", Extensions: map[string]any{"x-mcp-header": "Bad Name"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"type": "object", "default": map[string]any{"$ref": "data"},
		"properties": map[string]any{"$ref": map[string]any{"type": "string"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestOutputSchema(t *testing.T) {
	type output struct{ Body tree }
	tools := operationTools(t, Options{}, func(api huma.API) {
		register := func(id string, extra map[string]*huma.Response) {
			huma.Register(api, huma.Operation{OperationID: id, Method: http.MethodGet, Path: "/" + id, Responses: extra}, noop[struct{}, output])
		}
		register("object", nil)
		register("mixed", map[string]*huma.Response{"204": {Description: "Nothing"}})
		huma.Register(api, huma.Operation{OperationID: "array", Method: http.MethodGet, Path: "/array"}, noop[struct{}, struct{ Body []tree }])
		huma.Register(api, huma.Operation{OperationID: "empty", Method: http.MethodDelete, Path: "/empty"}, noop[struct{}, struct{}])
	})
	for _, name := range []string{"mixed", "array", "empty"} {
		if got := tools[name].definition.OutputSchema; got != nil {
			t.Errorf("%s has an output schema: %s", name, got)
		}
	}
	schema := decodeSchema(t, tools["object"].definition.OutputSchema)
	if _, closed := schema["additionalProperties"]; closed || schema["type"] != "object" {
		t.Errorf("output schema must be an open object: %v", schema)
	}
}

func TestAnnotationsFollowTheMethod(t *testing.T) {
	for _, tt := range []struct {
		method                            string
		readOnly, destructive, idempotent bool
	}{
		{http.MethodGet, true, false, true},
		{http.MethodPost, false, false, false},
		{http.MethodPut, false, true, true},
		{http.MethodPatch, false, true, false},
		{http.MethodDelete, false, true, true},
	} {
		a := annotations(tt.method)
		if a.DestructiveHint == nil || a.OpenWorldHint == nil {
			t.Fatalf("%s: hints aren't explicit", tt.method)
		}
		if a.ReadOnlyHint != tt.readOnly || *a.DestructiveHint != tt.destructive || a.IdempotentHint != tt.idempotent || *a.OpenWorldHint {
			t.Errorf("%s: %+v (destructive %v)", tt.method, a, *a.DestructiveHint)
		}
	}
}

func TestMetadataOverridesTheDefinition(t *testing.T) {
	custom := &mcp.ToolAnnotations{ReadOnlyHint: true}
	tools := operationTools(t, Options{}, func(api huma.API) {
		huma.Register(api, huma.Operation{
			OperationID: "post-search", Method: http.MethodPost, Path: "/search", Summary: "Search", Description: "Long.",
			Metadata: map[string]any{MetadataKey: Tool{Name: "search", Title: "Find", Description: "Finds.", Annotations: custom}},
		}, noop[struct{}, struct{}])
		huma.Register(api, huma.Operation{OperationID: "default", Method: http.MethodGet, Path: "/default", Summary: "Short", Description: "Long."}, noop[struct{}, struct{}])
	})
	if d := tools["search"].definition; d.Title != "Find" || d.Description != "Finds." || d.Annotations != custom {
		t.Errorf("overridden definition = %+v", d)
	}
	if d := tools["default"].definition; d.Title != "Short" || d.Description != "Short\n\nLong." {
		t.Errorf("default definition = %+v", d)
	}
}
