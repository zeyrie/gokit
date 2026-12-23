package clientip_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"

	"github.com/zeyrie/crowzex/pkg/clientip"
)

func Example() {
	resolver := clientip.NewResolver([]netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")})

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.0.0.1:4711"                                // the proxy
	r.Header.Set("X-Forwarded-For", "198.51.100.1, 2001:db8::42") // the client made up the first value

	ip := resolver.ClientIP(r)
	fmt.Println(ip, clientip.Network(ip))
	// Output: 2001:db8::42 2001:db8::/64
}
