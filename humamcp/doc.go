// Package humamcp serves a Huma API as an MCP server: every operation becomes a tool, built on the official
// go-sdk (github.com/modelcontextprotocol/go-sdk).
//
// A tool call is turned back into the HTTP request it stands for and runs in-process through the API's own
// http.Handler, with the caller's bearer token. The API therefore stays the only place that validates input
// and checks permissions; MCP can't disagree with it or bypass it.
//
//	server, err := humamcp.New(router, api.OpenAPI(), humamcp.Options{
//		Name:        "example",
//		ResourceURL: "https://example.com/mcp",
//		PathPrefix:  "/api/v1",
//		Verifier:    verifyToken,
//	})
//	if err != nil { … }
//	router.Handle("/mcp", server.Handler())
//	router.Handle(server.MetadataPath(), server.MetadataHandler())
//
// Call [New] after every operation is registered: the tools are fixed from then on.
//
// # Tools
//
// The tool's name is the operation ID, its title the summary, and its description the summary and description.
// Its annotations follow the HTTP method. Put a [Tool] in the operation's Metadata under [MetadataKey] to
// change any of these or to leave the operation out.
//
// Parameters and the fields of a JSON object body are merged into one flat list of arguments. When two share
// a name, the first keeps it (path, then query, header and body) and the others get their location as a prefix:
// "query_id", "header_id", "body_id". A body that isn't a plain object with a fixed set of fields becomes a
// single "body" argument. Unknown arguments are rejected.
//
// An explicit null is sent to the API when the body field accepts null, so it can clear the field. Anywhere
// else null means the same as leaving the argument out, because that is what language models use it for.
//
// # What is left out
//
// These operations aren't offered as tools, and [New] logs each one with the reason:
//
//   - a request body without an application/json form (uploads, multipart forms, plain text)
//   - a response that is an event stream, or that has neither a JSON nor a text form (binary downloads)
//   - a required cookie parameter, unless Cookie is one of [Options.ForwardHeaders]
//
// Optional cookie parameters are never arguments, nor are Accept, Content-Type and Authorization header
// parameters. HEAD, OPTIONS and TRACE operations and operations hidden from the OpenAPI document are ignored.
// Huma can't tell us that a handler returning a [huma.StreamResponse] streams: document its content type, or
// skip it, because a call only returns once the handler does.
//
// # Results
//
// A 2xx response is a successful result holding the body as text and, if it is a JSON object, as structured
// content. A redirect is never followed: it is a successful result naming the location if the operation
// documents that status, and an error otherwise. A 4xx or 5xx response is a tool error holding the body, which
// for Huma is the problem JSON. A panic in the API is logged and becomes a tool error.
//
// # Security
//
// [Server.Handler] checks the Host header (against DNS rebinding), then the Origin (against other websites),
// then the bearer token, and then runs [Options.HTTPMiddleware]. In-process requests carry the original Host, RemoteAddr and TLS state, so rate limits
// and logs see the real client. They don't carry context values, since routers keep their state there: pass on
// what the API needs from outer middleware with [Options.APIContext], and what it needs from the client with
// [Options.ForwardHeaders].
//
// The server is stateless and speaks every protocol version of the go-sdk, 2026-07-28 included. From that
// version on, a client that disconnects cancels its call. Earlier versions define a disconnect not to be a
// cancellation, so there the call runs to its end.
package humamcp
