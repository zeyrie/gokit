package humamcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// result turns the recorded response to op into a tool result.
func (r *recorder) result(op *huma.Operation) *mcp.CallToolResult {
	r.WriteHeader(http.StatusOK) // a handler that writes nothing answers 200
	switch {
	case r.status >= 400:
		return errorResult(r.errorText())
	case r.status >= 300:
		return r.redirectResult(op)
	case r.tooBig:
		// An error, so that clients don't expect structured content; the text says that the call worked.
		return errorResult(fmt.Sprintf("The call succeeded (%s), but its response is left out because it is longer than %d bytes.",
			statusLine(r.status), r.limit))
	}

	body := bytes.TrimSpace(r.body.Bytes())
	res := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: r.successText(body)}}}
	if r.isJSONBody() && bytes.HasPrefix(body, []byte("{")) && json.Valid(body) {
		res.StructuredContent = json.RawMessage(body)
	}
	return res
}

func (r *recorder) successText(body []byte) string {
	switch {
	case len(body) == 0:
		return statusLine(r.status)
	case !r.isText():
		return fmt.Sprintf("%s: %d bytes of %s, which can't be shown as text", statusLine(r.status), r.body.Len(), r.contentType())
	default:
		return string(body)
	}
}

// errorText is the problem JSON as it is. Anything else gets the status in front, because it may not say.
func (r *recorder) errorText() string {
	body := bytes.TrimSpace(r.body.Bytes())
	switch {
	case r.tooBig || len(body) == 0 || !r.isText():
		return statusLine(r.status)
	case r.isJSONBody():
		return string(body)
	default:
		return statusLine(r.status) + ": " + string(body)
	}
}

// redirectResult reports a redirect without following it. One the operation doesn't document comes from
// something in front of it, so the operation didn't run.
func (r *recorder) redirectResult(op *huma.Operation) *mcp.CallToolResult {
	text := statusLine(r.status)
	if location := r.sent.Get("Location"); location != "" {
		text += ": " + location
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: text}},
		IsError: !documents(op, r.status),
	}
}

func (r *recorder) contentType() string {
	if ct := r.sent.Get("Content-Type"); ct != "" {
		return ct
	}
	return "unknown type"
}

func (r *recorder) isText() bool {
	declared := r.sent.Get("Content-Type")
	return (declared == "" || isReadable(declared)) && utf8.Valid(r.body.Bytes())
}

func (r *recorder) isJSONBody() bool {
	media, _, err := mime.ParseMediaType(r.sent.Get("Content-Type"))
	return err == nil && isJSON(media)
}
