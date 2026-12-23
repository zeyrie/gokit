package humamcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"
)

// location says where an argument goes in the HTTP request. The order decides who keeps a shared name.
type location int

const (
	inPath location = iota
	inQuery
	inHeader
	inBodyField // one field of the JSON object body
	inBody      // the whole body
)

func (l location) String() string {
	switch l {
	case inPath:
		return "path"
	case inQuery:
		return "query"
	case inHeader:
		return "header"
	default:
		return "body"
	}
}

// argument maps a tool argument to its place in the HTTP request.
type argument struct {
	name string // in the tool's input schema
	key  string // in the HTTP request
	in   location
	// explode and deepObject are the parameter's OpenAPI serialization.
	explode    bool
	deepObject bool
	// nullable arguments send an explicit null; for the others null means "not given".
	nullable bool
}

const jsonType = "application/json"

// inputBuilder collects an operation's arguments and their schema.
type inputBuilder struct {
	schemas    *schemaBuilder
	arguments  []argument
	properties map[string]any
	required   []string
}

// buildInput merges op's parameters and body into one list of arguments and one object schema.
func buildInput(op *huma.Operation, registry huma.Registry, opts Options) ([]argument, json.RawMessage, error) {
	b := &inputBuilder{schemas: newSchemaBuilder(registry), properties: map[string]any{}}
	if err := b.addParameters(op.Parameters, opts); err != nil {
		return nil, nil, err
	}
	if op.RequestBody != nil {
		if err := b.addBody(op.RequestBody); err != nil {
			return nil, nil, fmt.Errorf("request body: %w", err)
		}
	}
	root := map[string]any{"type": "object", "properties": b.properties, "additionalProperties": false}
	if len(b.required) > 0 {
		root["required"] = b.required
	}
	schema, err := b.schemas.encode(root)
	return b.arguments, schema, err
}

func (b *inputBuilder) add(a argument, schema map[string]any, required bool) {
	a.name = b.freeName(a)
	b.properties[a.name] = schema
	if required {
		b.required = append(b.required, a.name)
	}
	b.arguments = append(b.arguments, a)
}

// freeName is the argument's own name, prefixed with its location if another argument has it already.
func (b *inputBuilder) freeName(a argument) string {
	name := a.key
	for {
		if _, taken := b.properties[name]; !taken {
			return name
		}
		name = a.in.String() + "_" + name
	}
}

func (b *inputBuilder) addParameters(params []*huma.Param, opts Options) error {
	for _, in := range []location{inPath, inQuery, inHeader} {
		for _, p := range params {
			if p.Ref != "" {
				return fmt.Errorf("parameter reference %q isn't supported", p.Ref)
			}
			if p.In != in.String() || (in == inHeader && !isArgumentHeader(p.Name, opts)) {
				continue
			}
			schema, err := b.schemas.convert(p.Schema)
			if err != nil {
				return fmt.Errorf("parameter %q: %w", p.Name, err)
			}
			if p.Description != "" && schema["description"] == nil {
				schema["description"] = p.Description
			}
			b.add(argument{key: p.Name, in: in, explode: explodes(p), deepObject: p.Style == "deepObject"}, schema, p.Required)
		}
	}
	return nil
}

// isArgumentHeader leaves out headers the caller's request provides and those OpenAPI says to ignore.
func isArgumentHeader(name string, opts Options) bool {
	return !opts.forwards(name) && !strings.EqualFold(name, "Accept") && !strings.EqualFold(name, "Content-Type")
}

// explodes applies OpenAPI's default. Huma always sets the field on query parameters it documents.
func explodes(p *huma.Param) bool {
	if p.Explode != nil {
		return *p.Explode
	}
	return p.In == "query" && (p.Style == "" || p.Style == "form")
}

// addBody adds one argument per field of an object body, which language models fill in more reliably than a
// nested object. A body whose fields aren't all known stays whole.
func (b *inputBuilder) addBody(body *huma.RequestBody) error {
	media := body.Content[jsonType]
	if media == nil {
		return errors.New("no application/json form")
	}
	resolved, err := b.schemas.resolve(media.Schema)
	if err != nil {
		return err
	}
	if !hasFixedFields(resolved) {
		schema, err := b.schemas.convert(media.Schema)
		if err != nil {
			return err
		}
		nullable, err := b.schemas.acceptsNull(resolved)
		if err != nil {
			return err
		}
		b.add(argument{key: "body", in: inBody, nullable: nullable}, schema, body.Required)
		return nil
	}

	// The converted schema lacks the fields Huma hides from the document; the original doesn't tell.
	converted, err := b.schemas.convert(resolved)
	if err != nil {
		return err
	}
	fields, _ := converted["properties"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		field := resolved.Properties[name]
		schema, ok := fields[name].(map[string]any)
		if !ok || field.ReadOnly { // read-only: e.g. Huma's $schema link
			continue
		}
		nullable, err := b.schemas.acceptsNull(field)
		if err != nil {
			return fmt.Errorf("field %q: %w", name, err)
		}
		required := body.Required && slices.Contains(resolved.Required, name)
		b.add(argument{key: name, in: inBodyField, nullable: nullable}, schema, required)
	}
	return nil
}

func hasFixedFields(s *huma.Schema) bool {
	return s != nil && s.Type == huma.TypeObject && !s.Nullable && len(s.Properties) > 0 &&
		s.AdditionalProperties == false && s.Not == nil && len(s.OneOf)+len(s.AnyOf)+len(s.AllOf) == 0
}
