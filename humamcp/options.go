package humamcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Limits used when [Options] leaves them at zero.
const (
	DefaultMaxRequestBytes  = 4 << 20
	DefaultMaxResponseBytes = 1 << 20
)

// Options configure a [Server]. Name, ResourceURL and Verifier are required.
type Options struct {
	// Name identifies the server to clients; Title is its display name and Version its version.
	Name    string
	Title   string
	Version string
	// Instructions tell the agent how to use the server.
	Instructions string

	// ResourceURL is the public URL of the MCP endpoint, e.g. "https://example.com/mcp".
	ResourceURL string
	// PathPrefix is where the API handler serves the operations, e.g. "/api/v1" when the operation "/meta" is
	// reached at "/api/v1/meta".
	PathPrefix string

	// Verifier checks the bearer token of every MCP request. It should return an error wrapping
	// [auth.ErrInvalidToken] for a bad token; the text of that error is sent to the client, that of any other
	// error is only logged.
	Verifier auth.TokenVerifier
	// AllowMissingExpiration accepts tokens for which Verifier reports no expiration. By default they are
	// rejected.
	AllowMissingExpiration bool
	// Visible reports whether the caller is offered op's tool. A hidden tool is indistinguishable from one that
	// doesn't exist. This only narrows what is offered: the API still checks every call. Nil offers everything.
	Visible func(info *auth.TokenInfo, op *huma.Operation) bool

	// AuthorizationServers are the OAuth issuers whose tokens the server accepts. Without any, clients can't
	// sign in by themselves, and no protected resource metadata is served.
	AuthorizationServers []string
	// Scopes are advertised in the protected resource metadata. They aren't required of a token.
	Scopes []string

	// AllowedHosts are accepted in the Host header besides the host of ResourceURL. Ports are ignored. Requests
	// that arrive over a loopback connection may also name a loopback host.
	AllowedHosts []string
	// TrustedOrigins ("https://app.example.com") may call the endpoint from a browser besides the origin of
	// ResourceURL. They usually need CORS headers as well, which are up to the caller.
	TrustedOrigins []string

	// ForwardHeaders are copied from the MCP request to the API request, besides Authorization, which always
	// is. Header parameters with these names aren't tool arguments.
	ForwardHeaders []string
	// APIContext returns the context for the API request that a tool call makes. It gets the context of the MCP
	// request, and base, which has that one's cancellation but none of its values; it adds to base what the API
	// needs, such as a request ID. Unlike a header, nobody outside the process can set such a value. Nil adds nothing.
	APIContext func(mcpRequest, base context.Context) context.Context

	// HTTPMiddleware wraps the handling of MCP requests whose token is valid; [auth.TokenInfoFromContext] returns what
	// Verifier found. It runs once per HTTP request, whatever is in it, so it is the place for a rate limit.
	HTTPMiddleware func(http.Handler) http.Handler
	// Middleware wraps the handling of MCP messages, the first one outermost, for example to add something to every
	// [mcp.CallToolResult]. It never sees calls to hidden tools.
	Middleware []mcp.Middleware

	// MaxRequestBytes limits the MCP request body ([DefaultMaxRequestBytes] if zero).
	MaxRequestBytes int64
	// MaxResponseBytes limits the API response body a tool returns ([DefaultMaxResponseBytes] if zero). A
	// longer body is left out and reported.
	MaxResponseBytes int64

	// Logger receives panics, unexpected verifier errors and the operations left out. Nil discards them.
	Logger *slog.Logger
}

// MetadataKey is the key in [huma.Operation].Metadata that holds an operation's [Tool].
const MetadataKey = "humamcp"

// Tool changes how one operation is offered. Zero fields keep the default.
type Tool struct {
	Name        string
	Title       string
	Description string
	// Annotations replace the ones derived from the HTTP method as a whole.
	Annotations *mcp.ToolAnnotations
	// Skip leaves the operation out.
	Skip bool
}

// withDefaults checks o and fills in what was left at zero.
func (o Options) withDefaults() (Options, error) {
	var errs []error
	if o.Name == "" {
		errs = append(errs, errors.New("option Name is required"))
	}
	if o.Verifier == nil {
		errs = append(errs, errors.New("option Verifier is required"))
	}
	if err := checkURL(o.ResourceURL); err != nil {
		errs = append(errs, fmt.Errorf("option ResourceURL: %w", err))
	}
	if o.PathPrefix != "" && (!strings.HasPrefix(o.PathPrefix, "/") || strings.ContainsAny(o.PathPrefix, "?#")) {
		errs = append(errs, fmt.Errorf("option PathPrefix: %q must be a path starting with a slash", o.PathPrefix))
	}
	for _, issuer := range o.AuthorizationServers {
		if err := checkURL(issuer); err != nil {
			errs = append(errs, fmt.Errorf("option AuthorizationServers: %w", err))
		}
	}
	if o.MaxRequestBytes < 0 || o.MaxResponseBytes < 0 {
		errs = append(errs, errors.New("options MaxRequestBytes and MaxResponseBytes can't be negative"))
	}
	if err := errors.Join(errs...); err != nil {
		return Options{}, err
	}

	o.PathPrefix = strings.TrimSuffix(o.PathPrefix, "/")
	o.ForwardHeaders = append(slices.Clone(o.ForwardHeaders), "Authorization")
	if o.MaxRequestBytes == 0 {
		o.MaxRequestBytes = DefaultMaxRequestBytes
	}
	if o.MaxResponseBytes == 0 {
		o.MaxResponseBytes = DefaultMaxResponseBytes
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	return o, nil
}

// forwards reports whether the header is copied from the MCP request.
func (o Options) forwards(header string) bool {
	return slices.ContainsFunc(o.ForwardHeaders, func(h string) bool { return strings.EqualFold(h, header) })
}

func checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("%q must be an absolute http or https URL", raw)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%q can't have user info, a query or a fragment", raw)
	}
	return nil
}
