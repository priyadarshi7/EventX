// Package clientip answers "who is really calling?" behind proxies, without letting the
// caller lie about it.
//
// X-Forwarded-For is just a header: ANY client can send "X-Forwarded-For: 1.2.3.4" and,
// if the server believes it, pick its own identity and dodge every per-IP limit. The
// rule that makes it safe is a trust boundary:
//
//  1. Believe the header only when the TCP peer is a proxy WE run (a trusted CIDR).
//  2. Then walk the list from the RIGHT (the end our own proxies appended to) and take
//     the first address that is not one of our proxies. Everything further left was
//     written by the client and is ignored.
//
// Copy of services/gateway/internal/clientip (separate Go modules; it moves to a shared module if a third service needs it).
package clientip

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// ParseCIDRs reads "10.0.0.0/8, 127.0.0.1/32, ::1/128". A bare address is a single host.
func ParseCIDRs(csv string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, part := range strings.Split(csv, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if !strings.Contains(part, "/") {
			a, err := netip.ParseAddr(part)
			if err != nil {
				return nil, fmt.Errorf("trusted proxy %q: %w", part, err)
			}
			out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(part)
		if err != nil {
			return nil, fmt.Errorf("trusted proxy %q: %w", part, err)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

func contains(nets []netip.Prefix, a netip.Addr) bool {
	for _, n := range nets {
		if n.Contains(a) {
			return true
		}
	}
	return false
}

// Resolve returns the best-known real client address as text. It never returns an empty
// string and never returns a value the client could choose when no proxy is trusted.
func Resolve(r *http.Request, trusted []netip.Prefix) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	peer = peer.Unmap()
	if !contains(trusted, peer) {
		return peer.String() // a direct client: its own header proves nothing
	}

	var hops []string
	for _, v := range r.Header.Values("X-Forwarded-For") {
		for _, h := range strings.Split(v, ",") {
			if h = strings.TrimSpace(h); h != "" {
				hops = append(hops, h)
			}
		}
	}
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(hops[i])
		if err != nil {
			return peer.String() // garbage where an address must be: trust nothing to its left
		}
		a = a.Unmap()
		if !contains(trusted, a) {
			return a.String()
		}
	}
	return peer.String() // every hop was one of ours: the client IS the proxy (e.g. local tools)
}

// RateKey is what limits are counted against. An IPv6 customer controls a whole /64, so
// counting single addresses would let one household rotate through 2^64 identities.
func RateKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	a = a.Unmap()
	if a.Is6() {
		p, _ := a.Prefix(64)
		return p.String()
	}
	return a.String()
}
