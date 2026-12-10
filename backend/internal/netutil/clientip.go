// Package netutil resolves the client address of a request that may have passed through reverse proxies.
package netutil

import (
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
)

// DefaultTrustedProxies are the networks a request may arrive from through a reverse proxy we run
// ourselves: loopback and private ranges (the bundled nginx container, Docker networks, a host proxy).
const DefaultTrustedProxies = "127.0.0.0/8,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,::1/128,fc00::/7"

var (
	trustedMu sync.RWMutex
	trusted   = mustParseCIDRs(DefaultTrustedProxies)
)

func mustParseCIDRs(list string) []*net.IPNet {
	nets, err := ParseCIDRs(list)
	if err != nil {
		panic(err)
	}
	return nets
}

// ParseCIDRs parses a comma-separated list of CIDRs or bare IPs.
func ParseCIDRs(list string) ([]*net.IPNet, error) {
	var nets []*net.IPNet
	for _, item := range strings.Split(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if !strings.Contains(item, "/") {
			if ip := net.ParseIP(item); ip != nil && ip.To4() != nil {
				item += "/32"
			} else {
				item += "/128"
			}
		}
		_, n, err := net.ParseCIDR(item)
		if err != nil {
			return nil, err
		}
		nets = append(nets, n)
	}
	return nets, nil
}

// SetTrustedProxies sets the trusted proxy list (TRUSTED_PROXIES): the given networks are trusted in
// addition to DefaultTrustedProxies, so adding a CDN's ranges can never un-trust the bundled nginx (which
// would put every client in one rate-limit bucket). An invalid or empty list is an error; the caller
// must refuse to start rather than run with a trust list the operator did not intend.
func SetTrustedProxies(list string) error {
	nets, err := ParseCIDRs(list)
	if err != nil {
		return fmt.Errorf("TRUSTED_PROXIES=%q: %w", list, err)
	}
	if len(nets) == 0 {
		return fmt.Errorf("TRUSTED_PROXIES=%q lists no networks", list)
	}
	nets = append(mustParseCIDRs(DefaultTrustedProxies), nets...)
	trustedMu.Lock()
	trusted = nets
	trustedMu.Unlock()
	return nil
}

// resetTrustedProxies restores the default list (tests).
func resetTrustedProxies() {
	trustedMu.Lock()
	trusted = mustParseCIDRs(DefaultTrustedProxies)
	trustedMu.Unlock()
}

func isTrusted(ip net.IP) bool {
	trustedMu.RLock()
	defer trustedMu.RUnlock()
	for _, n := range trusted {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func parseIP(s string) net.IP {
	s = strings.TrimSpace(s)
	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	return net.ParseIP(strings.Trim(s, "[]"))
}

// ClientIP returns the address that rate limits and logs should attribute r to.
//
// X-Forwarded-For is written by the client first and appended to by each proxy, so only the entries
// added by proxies we trust are believable. The peer address is used as-is unless it is a trusted
// proxy; then the header is walked from the right and the first address that is not a trusted proxy
// is the client. Taking the leftmost entry instead (as this code used to) lets any client pick its own
// address and walk straight past a per-IP limit.
func ClientIP(r *http.Request) string {
	peer := parseIP(r.RemoteAddr)
	if peer == nil {
		return r.RemoteAddr
	}
	if !isTrusted(peer) {
		return peer.String()
	}
	// All header lines, not just the first: a proxy that adds its own line instead of merging must not
	// leave the client-written first line as the only one consulted.
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		ip := parseIP(hops[i])
		if ip == nil {
			// Garbage in the chain: everything to its left is unverifiable, stop at what we know.
			break
		}
		if !isTrusted(ip) {
			return ip.String()
		}
		peer = ip
	}
	return peer.String()
}
