package humamcp

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// pathPart is a piece of a path template: literal text, or a parameter if param is set.
type pathPart struct {
	literal string
	param   string
}

// parsePath splits a path template and checks that the arguments fill it. It understands router-specific
// placeholders such as {id:[0-9]+} and {rest...}.
func parsePath(template string, arguments []argument) ([]pathPart, error) {
	var parts []pathPart
	rest := template
	for {
		start := strings.IndexByte(rest, '{')
		if start < 0 {
			break
		}
		length := closingBrace(rest[start:])
		if length < 0 {
			return nil, fmt.Errorf("path %q has an unclosed placeholder", template)
		}
		name, _, _ := strings.Cut(rest[start+1:start+length], ":")
		name = strings.TrimSuffix(name, "...")
		if !slices.ContainsFunc(arguments, func(a argument) bool { return a.in == inPath && a.key == name }) {
			return nil, fmt.Errorf("path parameter %q isn't documented", name)
		}
		parts = append(parts, pathPart{literal: rest[:start]}, pathPart{param: name})
		rest = rest[start+length+1:]
	}
	return append(parts, pathPart{literal: rest}), nil
}

// closingBrace returns the index of the brace that closes the one s starts with, or -1.
func closingBrace(s string) int {
	depth := 0
	for i := range len(s) {
		switch s[i] {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

// expandPath fills in the path. It refuses values that would make it a different path: an empty one, and the
// dot segments, which routers resolve even when they are escaped.
func (t *tool) expandPath(values map[string]string) (string, error) {
	var path strings.Builder
	for _, part := range t.path {
		if part.param == "" {
			path.WriteString(part.literal)
			continue
		}
		value, given := values[part.param]
		switch {
		case !given:
			return "", fmt.Errorf("missing required argument %q", part.param)
		case value == "" || value == "." || value == "..":
			return "", fmt.Errorf("argument %q can't be %q", part.param, value)
		}
		path.WriteString(url.PathEscape(value))
	}
	return path.String(), nil
}
