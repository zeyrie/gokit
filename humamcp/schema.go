package humamcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"
)

// schemaBuilder turns Huma schemas into self-contained JSON Schemas: MCP clients can't see the OpenAPI
// document, so every component a schema refers to is copied into $defs.
type schemaBuilder struct {
	registry huma.Registry
	defs     map[string]any
	// open drops additionalProperties: false, for output. Clients validate results against tool lists they
	// have cached, so a field added to the API later must not invalidate its responses.
	open bool
}

func newSchemaBuilder(registry huma.Registry) *schemaBuilder {
	return &schemaBuilder{registry: registry, defs: map[string]any{}}
}

// convert returns s as plain JSON values with its references pointing into $defs.
func (b *schemaBuilder) convert(s *huma.Schema) (map[string]any, error) {
	node := map[string]any{}
	if s == nil {
		return node, nil
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return nil, fmt.Errorf("encode schema: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&node); err != nil {
		return nil, fmt.Errorf("decode schema: %w", err)
	}
	return node, b.rewrite(node)
}

// rewrite adapts a schema and its subschemas in place. It only follows keywords that hold schemas, so data
// such as defaults and examples stays as it is.
func (b *schemaBuilder) rewrite(node map[string]any) error {
	delete(node, "discriminator") // OpenAPI only, and it refers to components
	// The go-sdk checks this annotation before it knows whether the caller may see the tool.
	delete(node, "x-mcp-header")
	if b.open && node["additionalProperties"] == false {
		delete(node, "additionalProperties")
	}
	allowNullInEnum(node)

	if ref, ok := node["$ref"].(string); ok {
		local, err := b.define(ref)
		if err != nil {
			return err
		}
		node["$ref"] = local
	}
	for _, sub := range subschemas(node) {
		if err := b.rewrite(sub); err != nil {
			return err
		}
	}
	return nil
}

// allowNullInEnum makes null valid for a nullable enum. Huma accepts it but doesn't list it.
func allowNullInEnum(node map[string]any) {
	types, _ := node["type"].([]any)
	enum, ok := node["enum"].([]any)
	if ok && slices.Contains(types, any("null")) && !slices.Contains(enum, nil) {
		node["enum"] = append(enum, nil)
	}
}

func subschemas(node map[string]any) []map[string]any {
	var subs []map[string]any
	add := func(v any) {
		if sub, ok := v.(map[string]any); ok {
			subs = append(subs, sub)
		}
	}
	for keyword, value := range node {
		switch keyword {
		case "properties", "patternProperties", "dependentSchemas", "$defs":
			named, _ := value.(map[string]any)
			for _, v := range named {
				add(v)
			}
		case "items", "additionalProperties", "not", "contains", "propertyNames", "if", "then", "else":
			add(value)
		case "oneOf", "anyOf", "allOf", "prefixItems":
			list, _ := value.([]any)
			for _, v := range list {
				add(v)
			}
		}
	}
	return subs
}

// define copies the component behind ref into $defs once and returns the reference to the copy.
func (b *schemaBuilder) define(ref string) (string, error) {
	name := ref[strings.LastIndex(ref, "/")+1:]
	local := "#/$defs/" + name
	if _, done := b.defs[name]; done {
		return local, nil
	}
	component, err := b.component(ref)
	if err != nil {
		return "", err
	}
	b.defs[name] = nil // so that recursive schemas end
	b.defs[name], err = b.convert(component)
	return local, err
}

func (b *schemaBuilder) component(ref string) (*huma.Schema, error) {
	if b.registry != nil {
		if s := b.registry.SchemaFromRef(ref); s != nil {
			return s, nil
		}
	}
	return nil, fmt.Errorf("schema reference %q can't be resolved", ref)
}

// resolve follows s to the schema it refers to.
func (b *schemaBuilder) resolve(s *huma.Schema) (*huma.Schema, error) {
	seen := map[string]bool{}
	for s != nil && s.Ref != "" {
		if seen[s.Ref] {
			return nil, fmt.Errorf("schema reference %q refers to itself", s.Ref)
		}
		seen[s.Ref] = true
		var err error
		if s, err = b.component(s.Ref); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// acceptsNull reports whether null is a valid value for s.
func (b *schemaBuilder) acceptsNull(s *huma.Schema) (bool, error) {
	s, err := b.resolve(s)
	if err != nil || s == nil {
		return s == nil, err
	}
	if s.Nullable {
		return true, nil
	}
	for _, option := range slices.Concat(s.OneOf, s.AnyOf) {
		if null, err := b.acceptsNull(option); null || err != nil {
			return null, err
		}
	}
	unrestricted := s.Type == "" && s.Enum == nil && s.Const == nil && s.Not == nil &&
		len(s.OneOf)+len(s.AnyOf)+len(s.AllOf) == 0
	return unrestricted || s.Type == "null", nil
}

// encode finishes a root schema with the collected $defs.
func (b *schemaBuilder) encode(root map[string]any) (json.RawMessage, error) {
	if len(b.defs) > 0 {
		root["$defs"] = b.defs
	}
	raw, err := json.Marshal(root)
	if err != nil {
		return nil, fmt.Errorf("encode schema: %w", err)
	}
	return raw, nil
}
