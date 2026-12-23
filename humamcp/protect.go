package humamcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/auth"
)

// protect puts the Host, Origin and token checks, in that order, in front of next.
func protect(next http.Handler, resource *url.URL, metadataURL string, opts Options) (http.Handler, error) {
	origins := http.NewCrossOriginProtection()
	for _, origin := range append([]string{resource.Scheme + "://" + resource.Host}, opts.TrustedOrigins...) {
		if err := origins.AddTrustedOrigin(origin); err != nil {
			return nil, fmt.Errorf("option TrustedOrigins: %w", err)
		}
	}
	hosts, err := newHostSet(append([]string{resource.Host}, opts.AllowedHosts...))
	if err != nil {
		return nil, fmt.Errorf("option AllowedHosts: %w", err)
	}

	next = captureOrigin(opts.ForwardHeaders, next)
	if opts.HTTPMiddleware != nil {
		next = opts.HTTPMiddleware(next)
	}
	next = auth.RequireBearerToken(hideUnexpectedErrors(opts.Verifier, opts.Logger), &auth.RequireBearerTokenOptions{
		ResourceMetadataURL:    metadataURL,
		AllowMissingExpiration: opts.AllowMissingExpiration,
	})(next)
	if metadataURL == "" {
		next = challengeMissingToken(opts.Name, next)
	}
	return checkHost(hosts, origins.Handler(next)), nil
}

// hideUnexpectedErrors keeps internal failures, like a lost database connection, out of the response: the SDK
// would send their text to the client.
func hideUnexpectedErrors(verify auth.TokenVerifier, logger *slog.Logger) auth.TokenVerifier {
	return func(ctx context.Context, token string, req *http.Request) (*auth.TokenInfo, error) {
		info, err := verify(ctx, token, req)
		if err != nil && !errors.Is(err, auth.ErrInvalidToken) && !errors.Is(err, auth.ErrOAuth) {
			logger.ErrorContext(ctx, "mcp: token verification failed", "error", err)
			return nil, errors.New("token verification failed")
		}
		return info, err
	}
}

// challengeMissingToken answers requests without a bearer token. The SDK does this too, but it leaves out the
// required WWW-Authenticate header when there is no metadata URL to put in it.
func challengeMissingToken(realm string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fields := strings.Fields(r.Header.Get("Authorization"))
		if len(fields) != 2 || !strings.EqualFold(fields[0], "bearer") {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf("Bearer realm=%q", realm))
			http.Error(w, "no bearer token", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// hostSet holds lower-case host names without ports. DNS rebinding changes the name, never the port.
type hostSet map[string]struct{}

func newHostSet(hosts []string) (hostSet, error) {
	set := hostSet{}
	for _, h := range hosts {
		name := hostname(h)
		if name == "" || strings.ContainsAny(h, "/*@ ") {
			return nil, fmt.Errorf("%q isn't a host name", h)
		}
		set[name] = struct{}{}
	}
	return set, nil
}

// checkHost rejects requests for any other host, which is how a DNS rebinding attack arrives.
func checkHost(allowed hostSet, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := hostname(r.Host)
		_, ok := allowed[host]
		if ok || (isLoopback(host) && arrivedOnLoopback(r)) {
			next.ServeHTTP(w, r)
			return
		}
		http.Error(w, "host not allowed", http.StatusForbidden)
	})
}

func arrivedOnLoopback(r *http.Request) bool {
	addr, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	return ok && addr != nil && isLoopback(hostname(addr.String()))
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

// hostname returns the lower-case name in a "host" or "host:port" value.
func hostname(hostport string) string {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = strings.Trim(hostport, "[]")
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}
