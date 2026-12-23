package clientip_test

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/zeyrie/crowzex/pkg/clientip"
)

func TestClientIP(t *testing.T) {
	proxies := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("fd00::/8")}
	tests := []struct {
		name    string
		trusted []netip.Prefix
		peer    string
		headers []string
		want    string // empty for the zero Addr
	}{
		{"no proxy", nil, "203.0.113.7:4711", nil, "203.0.113.7"},
		{"header ignored without trusted proxies", nil, "203.0.113.7:4711", []string{"198.51.100.1"}, "203.0.113.7"},
		{"header ignored from an untrusted peer", proxies, "203.0.113.7:4711", []string{"198.51.100.1"}, "203.0.113.7"},
		{"behind one proxy", proxies, "10.0.0.1:80", []string{"203.0.113.7"}, "203.0.113.7"},
		{"behind two proxies", proxies, "10.0.0.1:80", []string{"203.0.113.7, 10.0.0.2"}, "203.0.113.7"},
		{"forged first value", proxies, "10.0.0.1:80", []string{"198.51.100.1, 203.0.113.7"}, "203.0.113.7"},
		{"forged trusted value", proxies, "10.0.0.1:80", []string{"10.9.9.9, 203.0.113.7"}, "203.0.113.7"},
		{"forged separate header", proxies, "10.0.0.1:80", []string{"198.51.100.1", "203.0.113.7"}, "203.0.113.7"},
		{"trusted proxy without a header", proxies, "10.0.0.1:80", nil, "10.0.0.1"},
		{"only proxies", proxies, "10.0.0.1:80", []string{"10.0.0.3, 10.0.0.2"}, "10.0.0.3"},
		{"garbage from the client", proxies, "10.0.0.1:80", []string{"<script>, 203.0.113.7"}, "203.0.113.7"},
		{"garbage from a proxy", proxies, "10.0.0.1:80", []string{"203.0.113.7, unknown, 10.0.0.2"}, "10.0.0.2"},
		{"IPv6", proxies, "[fd00::1]:80", []string{"2001:db8::7"}, "2001:db8::7"},
		{"IPv6 in brackets with a port", proxies, "[fd00::1]:80", []string{"[2001:db8::7]:4711"}, "2001:db8::7"},
		{"IPv4 with a port", proxies, "10.0.0.1:80", []string{"203.0.113.7:4711"}, "203.0.113.7"},
		{"IPv4 written as IPv6", proxies, "[::ffff:10.0.0.1]:80", []string{"::ffff:203.0.113.7"}, "203.0.113.7"},
		{"zone", nil, "[fe80::1%eth0]:80", nil, "fe80::1"},
		{"Unix socket", proxies, "@", []string{"203.0.113.7"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tt.peer
			for _, value := range tt.headers {
				r.Header.Add("X-Forwarded-For", value)
			}
			want := netip.Addr{}
			if tt.want != "" {
				want = netip.MustParseAddr(tt.want)
			}
			if got := clientip.NewResolver(tt.trusted).ClientIP(r); got != want {
				t.Errorf("ClientIP = %v, want %v", got, want)
			}
		})
	}
}

func TestNetwork(t *testing.T) {
	for ip, want := range map[string]string{
		"203.0.113.7":              "203.0.113.7/32",
		"::ffff:203.0.113.7":       "203.0.113.7/32",
		"2001:db8:1:2:3:4:5:6":     "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff::1%en0": "2001:db8:1:2::/64",
	} {
		if got := clientip.Network(netip.MustParseAddr(ip)).String(); got != want {
			t.Errorf("Network(%s) = %s, want %s", ip, got, want)
		}
	}
	if got := clientip.Network(netip.Addr{}); got.IsValid() {
		t.Errorf("Network of no address = %v", got)
	}
}
