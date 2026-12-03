// Package clientip finds the address a request came from, for the per-IP
// login limit (Phase 5 step 6).
//
// Behind a reverse proxy (Caddy in Phase 6) every request arrives from the
// proxy, and the client's address is in X-Forwarded-For. That header is
// written by whoever sends the request, so it is read only when the request
// comes from a proxy listed in TRUSTED_PROXIES, and then from the right: each
// trusted proxy appends the address it received the request from, so the
// first entry from the right that is not a trusted proxy is the client. The
// entries left of it were sent by the client and could say anything.
package clientip

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// Resolver reads the client address of a request.
type Resolver struct {
	trusted []netip.Prefix
}

// New parses a comma-separated list of proxy addresses or CIDR ranges
// ("172.18.0.0/16, 10.0.0.5"). An empty list trusts no proxy: the address
// is always the connection's own.
func New(list string) (*Resolver, error) {
	r := &Resolver{}
	for _, item := range strings.Split(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if strings.Contains(item, "/") {
			p, err := netip.ParsePrefix(item)
			if err != nil {
				return nil, fmt.Errorf("TRUSTED_PROXIES: %q is not an address or CIDR range", item)
			}
			r.trusted = append(r.trusted, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(item)
		if err != nil {
			return nil, fmt.Errorf("TRUSTED_PROXIES: %q is not an address or CIDR range", item)
		}
		a = a.Unmap()
		r.trusted = append(r.trusted, netip.PrefixFrom(a, a.BitLen()))
	}
	return r, nil
}

func (r *Resolver) isTrusted(a netip.Addr) bool {
	for _, p := range r.trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// Key is the client address of req, as a rate-limit key. IPv4 addresses are
// used as they are. IPv6 addresses are cut to their /64, because one home or
// phone connection usually gets a whole /64 and could change the rest freely.
func (r *Resolver) Key(req *http.Request) string {
	return keyOf(r.addr(req))
}

func (r *Resolver) addr(req *http.Request) netip.Addr {
	remote := parseHostPort(req.RemoteAddr)
	if !remote.IsValid() || !r.isTrusted(remote) {
		return remote
	}
	var hops []string
	for _, v := range req.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(v, ",")...)
	}
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			// A trusted proxy wrote something unreadable: count the request
			// against the proxy itself rather than guess.
			return remote
		}
		a = a.Unmap()
		if !r.isTrusted(a) {
			return a
		}
	}
	return remote
}

func parseHostPort(s string) netip.Addr {
	host, _, err := net.SplitHostPort(s)
	if err != nil {
		host = s
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return a.Unmap()
}

func keyOf(a netip.Addr) string {
	switch {
	case !a.IsValid():
		return "unknown"
	case a.Is4():
		return a.String()
	default:
		p, _ := a.Prefix(64)
		return p.String()
	}
}
