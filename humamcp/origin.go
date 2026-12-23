package humamcp

import (
	"context"
	"crypto/tls"
	"net/http"
	"slices"
)

type originKey struct{}

// origin is what an API request inherits from the MCP request that caused it.
type origin struct {
	host       string
	remoteAddr string
	tls        *tls.ConnectionState
	header     http.Header
}

// captureOrigin stores the request's origin in its context. The go-sdk hands the values of that context on to
// the tool handler, because a stateless server connects a new session for every request.
func captureOrigin(forward []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o := origin{host: r.Host, remoteAddr: r.RemoteAddr, tls: r.TLS, header: http.Header{}}
		for _, name := range forward {
			for _, value := range r.Header.Values(name) {
				o.header.Add(name, value)
			}
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), originKey{}, o)))
	})
}

func originFrom(ctx context.Context) origin {
	o, _ := ctx.Value(originKey{}).(origin)
	return o
}

// applyTo makes r look as if the MCP client had sent it. Headers that r already has describe its own body and
// response, so they stay.
func (o origin) applyTo(r *http.Request) {
	r.Host, r.RemoteAddr, r.TLS = o.host, o.remoteAddr, o.tls
	for name, values := range o.header {
		if _, set := r.Header[name]; !set {
			r.Header[name] = slices.Clone(values)
		}
	}
}

// withoutValues keeps a context's cancellation but drops its values: routers like chi keep their routing state
// there and would route the API request as the MCP endpoint.
type withoutValues struct{ context.Context }

func (withoutValues) Value(any) any { return nil }
