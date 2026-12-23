package humamcp

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

// Server is an MCP server for one API. It is safe for concurrent use.
type Server struct {
	handler      http.Handler
	metadata     http.Handler
	metadataPath string
}

// New returns an MCP server with a tool for every suitable operation in spec. Calls run through api, which must
// serve the operations below [Options.PathPrefix]; that is usually the root router, so its middleware applies.
func New(api http.Handler, spec *huma.OpenAPI, opts Options) (*Server, error) {
	if api == nil || spec == nil {
		return nil, errors.New("humamcp: an API handler and an OpenAPI document are required")
	}
	opts, err := opts.withDefaults()
	if err != nil {
		return nil, fmt.Errorf("humamcp: %w", err)
	}
	resource, err := url.Parse(opts.ResourceURL)
	if err != nil {
		return nil, fmt.Errorf("humamcp: option ResourceURL: %w", err)
	}
	tools, err := buildTools(spec, opts)
	if err != nil {
		return nil, fmt.Errorf("humamcp: %w", err)
	}

	s := &Server{metadata: http.NotFoundHandler(), metadataPath: metadataPath(resource)}
	metadataURL := ""
	if len(opts.AuthorizationServers) > 0 {
		s.metadata = metadataHandler(opts)
		metadataURL = resource.Scheme + "://" + resource.Host + s.metadataPath
	}
	s.handler, err = protect(streamable(newMCPServer(api, tools, opts), opts), resource, metadataURL, opts)
	if err != nil {
		return nil, fmt.Errorf("humamcp: %w", err)
	}
	return s, nil
}

// Handler serves the MCP endpoint. Mount it at the path of [Options.ResourceURL].
func (s *Server) Handler() http.Handler { return s.handler }

// MetadataHandler serves the OAuth protected resource metadata (RFC 9728). Mount it at [Server.MetadataPath].
// Without [Options.AuthorizationServers] it answers 404, because MCP requires the metadata to name one.
func (s *Server) MetadataHandler() http.Handler { return s.metadata }

// MetadataPath is the well-known path that belongs to [Options.ResourceURL].
func (s *Server) MetadataPath() string { return s.metadataPath }

func newMCPServer(api http.Handler, tools map[string]*tool, opts Options) *mcp.Server {
	server := mcp.NewServer(
		&mcp.Implementation{Name: opts.Name, Title: opts.Title, Version: opts.Version},
		&mcp.ServerOptions{
			Instructions: opts.Instructions,
			Logger:       warningsOnly(opts.Logger),
			// The tools are fixed and the server is stateless, so it never announces changes.
			Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
			SetCacheable: private,
			// A page cursor names the last tool, which could be a hidden one, so there is only one page.
			PageSize: max(len(tools), 1),
		})
	c := caller{api: api, prefix: opts.PathPrefix, maxResponse: opts.MaxResponseBytes, apiContext: opts.APIContext, logger: opts.Logger}
	for _, t := range tools {
		server.AddTool(t.definition, c.handler(t))
	}
	middleware := []mcp.Middleware{recoverPanics(opts.Logger), offerVisible(tools, opts.Visible)}
	server.AddReceivingMiddleware(append(middleware, opts.Middleware...)...)
	return server
}

func streamable(server *mcp.Server, opts Options) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless:                    true, // the go-sdk serves protocol 2026-07-28 only without sessions
		Logger:                       warningsOnly(opts.Logger),
		MaxRequestBodyBytes:          opts.MaxRequestBytes,
		PropagateRequestCancellation: true,
		// checkHost replaces it: the SDK's check rejects a proxy on the same machine that forwards the public
		// Host, and does nothing off loopback.
		DisableLocalhostProtection: true,
	})
}

func metadataPath(resource *url.URL) string {
	return "/.well-known/oauth-protected-resource" + strings.TrimSuffix(resource.EscapedPath(), "/")
}

func metadataHandler(opts Options) http.Handler {
	name := opts.Title
	if name == "" {
		name = opts.Name
	}
	return auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
		Resource:               opts.ResourceURL,
		ResourceName:           name,
		AuthorizationServers:   opts.AuthorizationServers,
		ScopesSupported:        opts.Scopes,
		BearerMethodsSupported: []string{"header"},
	})
}
