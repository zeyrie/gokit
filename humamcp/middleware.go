package humamcp

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// offerVisible leaves hidden tools out of tools/list and answers calls to them exactly like calls to tools that
// don't exist.
func offerVisible(tools map[string]*tool, visible func(*auth.TokenInfo, *huma.Operation) bool) mcp.Middleware {
	offered := func(req mcp.Request, name string) bool {
		t, ok := tools[name]
		return ok && (visible == nil || visible(tokenInfo(req), t.operation))
	}
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if call, ok := req.(*mcp.CallToolRequest); ok && !offered(req, call.Params.Name) {
				return nil, &jsonrpc.Error{
					Code:    jsonrpc.CodeInvalidParams,
					Message: fmt.Sprintf("unknown tool %q", call.Params.Name),
				}
			}
			res, err := next(ctx, method, req)
			if list, ok := res.(*mcp.ListToolsResult); ok && err == nil {
				shown := make([]*mcp.Tool, 0, len(list.Tools))
				for _, t := range list.Tools {
					if offered(req, t.Name) {
						shown = append(shown, t)
					}
				}
				list.Tools = shown
			}
			return res, err
		}
	}
}

func tokenInfo(req mcp.Request) *auth.TokenInfo {
	if extra := req.GetExtra(); extra != nil {
		return extra.TokenInfo
	}
	return nil
}

// recoverPanics keeps a panic, for example in [Options.Visible], from ending the process: the go-sdk handles
// requests in goroutines of its own, where net/http doesn't recover.
func recoverPanics(logger *slog.Logger) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (res mcp.Result, err error) {
			defer func() {
				if v := recover(); v != nil {
					logger.ErrorContext(ctx, "mcp: request panicked", "method", method, "panic", v, "stack", string(debug.Stack()))
					res, err = nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "internal error"}
				}
			}()
			return next(ctx, method, req)
		}
	}
}

// private marks results as cacheable only for the caller: the tool list depends on the token.
func private(_ context.Context, _ mcp.Request, c *mcp.Cacheable) { c.CacheScope = "private" }

// warningsOnly drops the go-sdk's informational records. A stateless server would log several per request.
func warningsOnly(logger *slog.Logger) *slog.Logger {
	return slog.New(warningHandler{logger.Handler()})
}

type warningHandler struct{ slog.Handler }

func (h warningHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= slog.LevelWarn && h.Handler.Enabled(ctx, level)
}

func (h warningHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return warningHandler{h.Handler.WithAttrs(attrs)}
}

func (h warningHandler) WithGroup(name string) slog.Handler {
	return warningHandler{h.Handler.WithGroup(name)}
}
