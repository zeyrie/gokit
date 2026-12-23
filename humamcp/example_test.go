package humamcp_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeyrie/crowzex/pkg/humamcp"
)

type greetInput struct {
	Name string `path:"name" doc:"Who to greet."`
}

type greetOutput struct {
	Body struct {
		Message string `json:"message"`
	}
}

func greet(_ context.Context, in *greetInput) (*greetOutput, error) {
	out := &greetOutput{}
	out.Body.Message = "Hello, " + in.Name + "!"
	return out, nil
}

func verify(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	if token != "secret" {
		return nil, auth.ErrInvalidToken
	}
	return &auth.TokenInfo{UserID: "ada", Expiration: time.Now().Add(time.Hour)}, nil
}

type withToken struct{ token string }

func (t withToken) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+t.token)
	return http.DefaultTransport.RoundTrip(r)
}

func Example() {
	// The API, mounted at /api.
	router := chi.NewRouter()
	config := huma.DefaultConfig("Greeter", "1.0.0")
	config.CreateHooks = nil // no $schema links
	var api huma.API
	router.Route("/api", func(r chi.Router) { api = humachi.New(r, config) })
	huma.Register(api, huma.Operation{
		OperationID: "get-greeting", Method: http.MethodGet, Path: "/greetings/{name}", Summary: "Greet someone",
		Metadata: map[string]any{humamcp.MetadataKey: humamcp.Tool{Name: "greet"}},
	}, greet)

	// The MCP server, on the same router.
	server, err := humamcp.New(router, api.OpenAPI(), humamcp.Options{
		Name:        "greeter",
		ResourceURL: "https://greeter.example.com/mcp",
		PathPrefix:  "/api",
		Verifier:    verify,
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	router.Handle("/mcp", server.Handler())
	router.Handle(server.MetadataPath(), server.MetadataHandler())
	web := httptest.NewServer(router)
	defer web.Close()

	// An agent.
	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "agent", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   web.URL + "/mcp",
		HTTPClient: &http.Client{Transport: withToken{"secret"}},
	}, nil)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer func() { _ = session.Close() }()

	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "greet", Arguments: map[string]any{"name": "Ada"}})
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(result.Content[0].(*mcp.TextContent).Text)
	// Output: {"message":"Hello, Ada!"}
}
