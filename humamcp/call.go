package humamcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// caller runs tool calls through the API.
type caller struct {
	api         http.Handler
	prefix      string
	maxResponse int64
	apiContext  func(mcpRequest, base context.Context) context.Context // may be nil
	logger      *slog.Logger
}

func (c caller) handler(t *tool) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var args map[string]json.RawMessage
		if raw := req.Params.Arguments; len(raw) > 0 {
			if err := json.Unmarshal(raw, &args); err != nil {
				return errorResult("the arguments must be a JSON object"), nil
			}
		}
		return c.call(ctx, t, args), nil
	}
}

// call runs one tool call. Problems are tool errors, not protocol errors, so that the agent sees and can fix
// them.
func (c caller) call(ctx context.Context, t *tool, args map[string]json.RawMessage) *mcp.CallToolResult {
	// Like net/http, end the request's context when the handler returns.
	apiCtx, cancel := context.WithCancel(withoutValues{ctx})
	defer cancel()
	if c.apiContext != nil {
		apiCtx = c.apiContext(ctx, apiCtx)
	}

	r, err := t.newRequest(apiCtx, c.prefix, args)
	if err != nil {
		return errorResult(err.Error())
	}
	originFrom(ctx).applyTo(r)

	response := newRecorder(c.maxResponse)
	if err := c.serve(ctx, t, response, r); err != nil {
		return errorResult(err.Error())
	}
	return response.result(t.operation)
}

// serve recovers from panics: the go-sdk runs tools in goroutines of its own, where net/http doesn't.
func (c caller) serve(ctx context.Context, t *tool, w http.ResponseWriter, r *http.Request) (err error) {
	defer func() {
		v := recover()
		if v == nil {
			return
		}
		err = errors.New("internal error: the API failed to answer")
		if v != any(http.ErrAbortHandler) { // the documented way to abort silently
			c.logger.ErrorContext(ctx, "mcp: API handler panicked",
				"tool", t.definition.Name, "panic", v, "stack", string(debug.Stack()))
		}
	}()
	c.api.ServeHTTP(w, r)
	return nil
}

// recorder keeps a response in memory, up to a limit.
type recorder struct {
	header http.Header
	sent   http.Header // header as it was when the status was written
	status int
	body   bytes.Buffer
	limit  int64
	tooBig bool
}

func newRecorder(limit int64) *recorder { return &recorder{header: http.Header{}, limit: limit} }

func (r *recorder) Header() http.Header { return r.header }

func (r *recorder) WriteHeader(status int) {
	if r.status != 0 || status < 200 { // already sent, or informational
		return
	}
	r.status, r.sent = status, r.header.Clone()
}

// Write drops what exceeds the limit without an error: the operation has done its work by now, and failing it
// could undo that.
func (r *recorder) Write(p []byte) (int, error) {
	r.WriteHeader(http.StatusOK)
	if r.tooBig || int64(r.body.Len()+len(p)) > r.limit {
		r.tooBig = true
		return len(p), nil
	}
	return r.body.Write(p)
}

func errorResult(message string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: message}}, IsError: true}
}

func statusLine(status int) string {
	return fmt.Sprintf("%d %s", status, http.StatusText(status))
}
