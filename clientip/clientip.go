// Package clientip finds out which IP address an HTTP request really comes from when the server may sit behind
// reverse proxies.
//
//	resolver := clientip.NewResolver([]netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")})
//	ip := resolver.ClientIP(r)
//	key := clientip.Network(ip).String() // for a rate limiter
//
// Every proxy appends the address it was contacted from to the X-Forwarded-For header, so only the end of the
// header is trustworthy: anyone can send a header that already has values in it. A Resolver therefore starts at
// the connection's own address and walks the header from the right for as long as the addresses belong to proxies
// it trusts. The first other address is the client. Without trusted proxies the header is ignored.
package clientip

import (
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

const forwardedFor = "X-Forwarded-For"

// ipv6Network is the size of the network an IPv6 customer usually gets, so all its addresses are one caller.
const ipv6Network = 64

// Resolver finds client addresses. The zero value trusts no proxy.
type Resolver struct {
	trusted []netip.Prefix
}

// NewResolver returns a Resolver that believes the proxies in the trusted networks. Trust only networks where
// nobody but your proxies can reach the server from: any other machine in them can claim to be any client.
func NewResolver(trusted []netip.Prefix) Resolver {
	return Resolver{trusted: slices.Clone(trusted)}
}

// ClientIP returns the address of r's client, or the zero Addr if the connection has none (such as a Unix socket).
// IPv4 addresses are in their plain form, and IPv6 ones have no zone.
//
// If a trusted proxy passes on something that isn't an address, the result is that proxy's own address: what is
// further left can't be trusted.
func (r Resolver) ClientIP(req *http.Request) netip.Addr {
	client := parse(req.RemoteAddr)
	hops := strings.Split(strings.Join(req.Header.Values(forwardedFor), ","), ",")
	for _, hop := range slices.Backward(hops) {
		if !r.trusts(client) {
			return client
		}
		previous := parse(strings.TrimSpace(hop))
		if !previous.IsValid() {
			return client
		}
		client = previous
	}
	return client
}

func (r Resolver) trusts(ip netip.Addr) bool {
	return slices.ContainsFunc(r.trusted, func(network netip.Prefix) bool { return network.Contains(ip) })
}

// Network returns the network that should count as one caller, for example in a rate limiter: the address itself
// for IPv4, and its /64 for IPv6, because one customer has a whole /64 to pick addresses from. It returns the zero
// Prefix for the zero Addr.
func Network(ip netip.Addr) netip.Prefix {
	ip = plain(ip)
	bits := ip.BitLen()
	if ip.Is6() {
		bits = ipv6Network
	}
	network, err := ip.Prefix(bits)
	if err != nil {
		return netip.Prefix{}
	}
	return network
}

// parse reads an address with or without a port; some proxies add one. It returns the zero Addr for anything else.
func parse(s string) netip.Addr {
	if withPort, err := netip.ParseAddrPort(s); err == nil {
		return plain(withPort.Addr())
	}
	ip, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(s, "["), "]"))
	if err != nil {
		return netip.Addr{}
	}
	return plain(ip)
}

func plain(ip netip.Addr) netip.Addr { return ip.Unmap().WithZone("") }
