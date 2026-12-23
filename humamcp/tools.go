package humamcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// tool is one API operation offered as an MCP tool.
type tool struct {
	operation  *huma.Operation
	definition *mcp.Tool
	arguments  []argument
	path       []pathPart
}

// buildTools returns the tools for spec by name. It reports every problem, not just the first.
func buildTools(spec *huma.OpenAPI, opts Options) (map[string]*tool, error) {
	var registry huma.Registry
	if spec.Components != nil {
		registry = spec.Components.Schemas
	}
	tools := map[string]*tool{}
	var errs []error
	for _, op := range operations(spec) {
		settings, err := settingsOf(op)
		if err != nil {
			errs = append(errs, describe(op, err))
			continue
		}
		if settings.Skip {
			continue
		}
		if reason := unsuitable(op, opts); reason != "" {
			opts.Logger.Info("mcp: operation isn't offered as a tool", "operation", op.OperationID, "reason", reason)
			continue
		}
		t, err := newTool(op, settings, registry, opts)
		if err != nil {
			errs = append(errs, describe(op, err))
			continue
		}
		name := t.definition.Name
		if other, taken := tools[name]; taken {
			errs = append(errs, describe(op, fmt.Errorf("tool name %q is already used by %s %s", name, other.operation.Method, other.operation.Path)))
			continue
		}
		tools[name] = t
	}
	return tools, errors.Join(errs...)
}

func describe(op *huma.Operation, err error) error {
	return fmt.Errorf("operation %s %s: %w", op.Method, op.Path, err)
}

// operations lists the operations that can be tools in a stable order.
func operations(spec *huma.OpenAPI) []*huma.Operation {
	var ops []*huma.Operation
	for _, path := range slices.Sorted(maps.Keys(spec.Paths)) {
		item := spec.Paths[path]
		for _, op := range []*huma.Operation{item.Get, item.Post, item.Put, item.Patch, item.Delete} {
			if op != nil {
				ops = append(ops, op)
			}
		}
	}
	return ops
}

func settingsOf(op *huma.Operation) (Tool, error) {
	value, ok := op.Metadata[MetadataKey]
	if !ok {
		return Tool{}, nil
	}
	settings, ok := value.(Tool)
	if !ok {
		return Tool{}, fmt.Errorf("metadata %q must be a humamcp.Tool, not %T", MetadataKey, value)
	}
	return settings, nil
}

// unsuitable says why a call to op can't be built from JSON arguments or end with one readable result. It
// returns "" if it can.
func unsuitable(op *huma.Operation, opts Options) string {
	if op.RequestBody != nil && op.RequestBody.Content[jsonType] == nil {
		return "the request body has no JSON form"
	}
	for _, p := range op.Parameters {
		if p.In == "cookie" && p.Required && !opts.forwards("Cookie") {
			return fmt.Sprintf("the cookie parameter %q is required", p.Name)
		}
	}
	for _, response := range successResponses(op) {
		if response.Content["text/event-stream"] != nil {
			return "the response is an event stream"
		}
		if len(response.Content) > 0 && !slices.ContainsFunc(slices.Collect(maps.Keys(response.Content)), isReadable) {
			return "the response has no JSON or text form"
		}
	}
	return ""
}

// isReadable reports whether a body of this content type makes sense as text.
func isReadable(contentType string) bool {
	media, _, err := mime.ParseMediaType(contentType)
	return err == nil && (strings.HasPrefix(media, "text/") || isJSON(media))
}

func isJSON(media string) bool { return media == jsonType || strings.HasSuffix(media, "+json") }

func newTool(op *huma.Operation, settings Tool, registry huma.Registry, opts Options) (*tool, error) {
	def := &mcp.Tool{
		Name:        orDefault(settings.Name, op.OperationID),
		Title:       orDefault(settings.Title, op.Summary),
		Description: orDefault(settings.Description, strings.TrimSpace(op.Summary+"\n\n"+op.Description)),
		Annotations: settings.Annotations,
	}
	if def.Annotations == nil {
		def.Annotations = annotations(op.Method)
	}
	if err := checkName(def.Name); err != nil {
		return nil, err
	}

	arguments, input, err := buildInput(op, registry, opts)
	if err != nil {
		return nil, err
	}
	def.InputSchema = input
	path, err := parsePath(op.Path, arguments)
	if err != nil {
		return nil, err
	}
	output, err := outputSchema(op, registry)
	if err != nil {
		return nil, fmt.Errorf("response: %w", err)
	}
	if output != nil { // a nil json.RawMessage in the interface would count as a schema
		def.OutputSchema = output
	}
	return &tool{operation: op, definition: def, arguments: arguments, path: path}, nil
}

func orDefault(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

// checkName applies MCP's rules. The go-sdk only logs a violation.
func checkName(name string) error {
	valid := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_-.", r)
	}
	if name == "" || len(name) > 128 || strings.ContainsFunc(name, func(r rune) bool { return !valid(r) }) {
		return fmt.Errorf("tool name %q must be 1 to 128 letters, digits, underscores, hyphens or dots", name)
	}
	return nil
}

// annotations describes what the HTTP method promises. PUT and PATCH overwrite data, which is what MCP calls
// destructive; POST only adds.
func annotations(method string) *mcp.ToolAnnotations {
	hints := func(readOnly, destructive, idempotent bool) *mcp.ToolAnnotations {
		openWorld := false
		return &mcp.ToolAnnotations{
			ReadOnlyHint: readOnly, DestructiveHint: &destructive, IdempotentHint: idempotent, OpenWorldHint: &openWorld,
		}
	}
	switch method {
	case http.MethodGet:
		return hints(true, false, true)
	case http.MethodPut, http.MethodDelete:
		return hints(false, true, true)
	case http.MethodPatch:
		return hints(false, true, false)
	default:
		return hints(false, false, false)
	}
}

// outputSchema describes the structured content. A client may insist on structured content once there is a
// schema, so there is none unless every documented success returns the same kind of JSON object.
func outputSchema(op *huma.Operation, registry huma.Registry) (json.RawMessage, error) {
	responses := successResponses(op)
	if len(responses) != 1 {
		return nil, nil
	}
	media := responses[0].Content[jsonType]
	if media == nil || media.Schema == nil {
		return nil, nil
	}
	b := newSchemaBuilder(registry)
	b.open = true
	resolved, err := b.resolve(media.Schema)
	if err != nil {
		return nil, err
	}
	root, err := b.convert(resolved)
	if err != nil || root["type"] != huma.TypeObject {
		return nil, err
	}
	return b.encode(root)
}

// successResponses returns the documented 2xx and 3xx responses.
func successResponses(op *huma.Operation) []*huma.Response {
	var found []*huma.Response
	for _, status := range slices.Sorted(maps.Keys(op.Responses)) {
		if op.Responses[status] != nil && (strings.HasPrefix(status, "2") || strings.HasPrefix(status, "3")) {
			found = append(found, op.Responses[status])
		}
	}
	return found
}

// documents reports whether op lists a response for exactly this status.
func documents(op *huma.Operation, status int) bool { return op.Responses[strconv.Itoa(status)] != nil }
