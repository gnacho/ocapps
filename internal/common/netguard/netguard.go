// Package netguard: mitigates SSRF in outgoing connections (merge of
// ocnews/internal/netguard and ocnotes/internal/netguard - identical). The
// http.Transport resolves the host and rejects destinations to private IPs,
// loopback, link-local or cloud metadata before connecting. It is used in ALL
// the clients that fetch user-controlled URLs (imgproxy, feed fetcher,
// extractor, favicons).
package netguard

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"syscall"
	"time"
)

// DefaultTimeout is the timeout of the SafeClient with no arguments.
const DefaultTimeout = 30 * time.Second

// extraBlocked are ranges the net.IP predicates do not cover but that must
// never be reached from a server-side fetch: CGNAT (often the tailnet or the
// provider's internal network), "this network", IETF protocol assignments,
// benchmarking, reserved/broadcast, and the IPv6 translation prefixes that
// embed an IPv4 (NAT64, 6to4, Teredo) and could tunnel to an internal host.
var extraBlocked = mustCIDRs(
	"0.0.0.0/8",
	"100.64.0.0/10",
	"192.0.0.0/24",
	"198.18.0.0/15",
	"240.0.0.0/4",
	"64:ff9b::/96",
	"64:ff9b:1::/48",
	"2002::/16",
	"2001::/32",
)

func mustCIDRs(cidrs ...string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			panic(err)
		}
		out = append(out, n)
	}
	return out
}

// isBlockedIP decides whether an IP must not be reached (SSRF).
func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	// IPv4-mapped IPv6 (::ffff:a.b.c.d) -> analyze the underlying IPv4
	if v4 := ip.To4(); v4 != nil {
		if v4.IsLoopback() || v4.IsPrivate() || v4.IsLinkLocalUnicast() ||
			v4.IsLinkLocalMulticast() || v4.IsUnspecified() || v4.IsMulticast() {
			return true
		}
		ip = v4
	}
	for _, n := range extraBlocked {
		if n.Contains(ip) {
			return true
		}
	}
	// Cloud metadata (169.254.169.254) is covered by IsLinkLocalUnicast.
	return false
}

// controlBlocked runs on the socket right before connect(2), with the address
// that is ACTUALLY being dialed (already resolved). Checking here instead of
// (only) before the dial closes the DNS rebinding window: a name that resolved
// to a public IP during the check and to 127.0.0.1 a millisecond later is
// still refused, because the dialer resolves again and this hook sees the
// final IP. It also covers every redirect hop, since each one dials anew.
func controlBlocked(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("invalid address %q: %w", address, err)
	}
	ip := net.ParseIP(host)
	if ip == nil || isBlockedIP(ip) {
		return fmt.Errorf("blocked destination (SSRF): %s", address)
	}
	return nil
}

// CheckURL validates a URL before fetching it: only http/https and whose host
// does not resolve to blocked IPs. Useful to reject early in handlers that
// receive user URLs (in addition to the protection in Dial).
func CheckURL(u *url.URL) error {
	if u == nil {
		return fmt.Errorf("nil url")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("scheme not allowed: %q", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("url without host")
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return fmt.Errorf("resolve %q: %w", host, err)
	}
	for _, ip := range ips {
		if isBlockedIP(ip) {
			return fmt.Errorf("blocked destination (SSRF): %s -> %s", host, ip)
		}
	}
	return nil
}

// SafeTransport returns an http.Transport with SSRF protection and a
// reasonable dial timeout. The early resolution gives a clear error for names
// that only point to internal addresses; the authoritative check is the
// dialer Control hook (controlBlocked), which sees the IP really dialed.
func SafeTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: controlBlocked}
	return &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("invalid address %q: %w", addr, err)
			}
			if ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host); err != nil {
				return nil, fmt.Errorf("resolve %q: %w", host, err)
			} else {
				for _, ip := range ips {
					if isBlockedIP(ip) {
						return nil, fmt.Errorf("blocked destination (SSRF): %s -> %s", host, ip)
					}
				}
			}
			return dialer.DialContext(ctx, network, addr)
		},
		MaxIdleConns:          20,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
	}
}

// SafeClient returns an http.Client with the safe transport and the default
// timeout (30 s).
func SafeClient() *http.Client {
	return Client(DefaultTimeout)
}

// Client returns an http.Client with the safe transport and its own timeout.
func Client(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: SafeTransport()}
}

// ClientAllowLocal returns a client whose transport allows loopback/local.
// Tests ONLY (httptest listens on 127.0.0.1), never in production.
func ClientAllowLocal(timeout time.Duration) *http.Client {
	t := SafeTransport()
	t.DialContext = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	return &http.Client{Timeout: timeout, Transport: t}
}
