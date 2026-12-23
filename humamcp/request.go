package humamcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// newRequest builds the HTTP request that a call with these arguments stands for, as a server would receive it.
func (t *tool) newRequest(ctx context.Context, prefix string, args map[string]json.RawMessage) (*http.Request, error) {
	if err := t.rejectUnknown(args); err != nil {
		return nil, err
	}
	parts := requestParts{path: map[string]string{}, query: url.Values{}, header: http.Header{}, fields: map[string]json.RawMessage{}}
	for _, a := range t.arguments {
		value, given := args[a.name]
		if !given || (isNull(value) && !a.nullable) {
			continue
		}
		if err := parts.set(a, value); err != nil {
			return nil, fmt.Errorf("argument %q: %w", a.name, err)
		}
	}
	path, err := t.expandPath(parts.path)
	if err != nil {
		return nil, err
	}
	body, err := parts.encodeBody(t.operation.RequestBody != nil && t.operation.RequestBody.Required)
	if err != nil {
		return nil, err
	}

	target := prefix + path
	if len(parts.query) > 0 {
		target += "?" + parts.query.Encode()
	}
	var reader io.Reader = http.NoBody
	if body != nil {
		reader = bytes.NewReader(body)
	}
	r, err := http.NewRequestWithContext(ctx, t.operation.Method, target, reader)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	r.RequestURI = target
	r.Header = parts.header
	r.Header.Set("Accept", jsonType+", text/*;q=0.5")
	if body != nil {
		r.Header.Set("Content-Type", jsonType)
	}
	return r, nil
}

func (t *tool) rejectUnknown(args map[string]json.RawMessage) error {
	known := make([]string, len(t.arguments))
	for i, a := range t.arguments {
		known[i] = a.name
	}
	var unknown []string
	for name := range args {
		if !slices.Contains(known, name) {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	slices.Sort(unknown)
	if len(known) == 0 {
		return fmt.Errorf("unknown arguments: %s (this tool takes none)", strings.Join(unknown, ", "))
	}
	return fmt.Errorf("unknown arguments: %s (known: %s)", strings.Join(unknown, ", "), strings.Join(known, ", "))
}

// requestParts collects the argument values by where they go.
type requestParts struct {
	path   map[string]string
	query  url.Values
	header http.Header
	fields map[string]json.RawMessage
	body   json.RawMessage
}

func (p *requestParts) set(a argument, value json.RawMessage) error {
	switch a.in {
	case inPath:
		text, err := joined(value)
		p.path[a.key] = text
		return err
	case inQuery:
		return p.setQuery(a, value)
	case inHeader:
		text, err := joined(value)
		if err != nil {
			return err
		}
		if strings.ContainsFunc(text, func(r rune) bool { return r < ' ' && r != '\t' || r == 0x7f }) {
			return errors.New("a header can't contain control characters")
		}
		p.header.Set(a.key, text)
	case inBodyField:
		p.fields[a.key] = value
	case inBody:
		p.body = value
	}
	return nil
}

func (p *requestParts) setQuery(a argument, value json.RawMessage) error {
	if a.deepObject {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(value, &object); err != nil {
			return errors.New("must be an object")
		}
		for key, v := range object {
			if !isNull(v) {
				p.query.Set(a.key+"["+key+"]", plain(v))
			}
		}
		return nil
	}
	if items, isArray := elements(value); isArray && (a.explode || len(items) == 0) {
		for _, item := range items {
			p.query.Add(a.key, plain(item))
		}
		return nil
	}
	text, err := joined(value)
	p.query.Set(a.key, text)
	return err
}

// encodeBody returns nil if there is no body to send. A required one is sent even without any field, so that
// the API reports what is missing.
func (p *requestParts) encodeBody(required bool) ([]byte, error) {
	if p.body != nil {
		return p.body, nil
	}
	if len(p.fields) == 0 && !required {
		return nil, nil
	}
	body, err := json.Marshal(p.fields)
	if err != nil {
		return nil, fmt.Errorf("encode body: %w", err)
	}
	return body, nil
}

func isNull(value json.RawMessage) bool { return string(bytes.TrimSpace(value)) == "null" }

// plain renders a value the way paths, queries and headers carry it: strings without quotes, the rest as JSON.
func plain(value json.RawMessage) string {
	var s string
	if json.Unmarshal(value, &s) == nil && !isNull(value) {
		return s
	}
	return string(bytes.TrimSpace(value))
}

func elements(value json.RawMessage) ([]json.RawMessage, bool) {
	var items []json.RawMessage
	isArray := json.Unmarshal(value, &items) == nil && !isNull(value)
	return items, isArray
}

// joined renders a value as one string, with the items of an array separated by commas. The API splits it
// at every comma, so an item that contains one can't be sent this way.
func joined(value json.RawMessage) (string, error) {
	items, isArray := elements(value)
	if !isArray {
		return plain(value), nil
	}
	texts := make([]string, len(items))
	for i, item := range items {
		texts[i] = plain(item)
		if strings.Contains(texts[i], ",") {
			return "", fmt.Errorf("the item %q can't contain a comma", texts[i])
		}
	}
	return strings.Join(texts, ","), nil
}
