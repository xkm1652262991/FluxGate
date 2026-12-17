// Package netguard provides SSRF-hardened URL validation and outbound HTTP dialing
// for control-plane probes, model discovery, and webhook delivery.
package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// Policy controls which outbound destinations are allowed.
type Policy struct {
	// AllowPrivate permits RFC1918/loopback/CGNAT addresses (used in local embedded dev/tests).
	// Cloud metadata endpoints (169.254.0.0/16, metadata.google.internal) are ALWAYS blocked.
	AllowPrivate bool
	// AllowHosts lists explicit hostnames (e.g. "mock-upstream", "*.internal") or CIDRs
	// (e.g. "10.0.5.0/24") exempted from the private-network block in production mode.
	AllowHosts []string
}

var (
	metadataPrefixes = mustParsePrefixes(
		"169.254.0.0/16",  // IPv4 link-local & GCP/AWS/Azure IMDS (169.254.169.254)
		"fe80::/10",       // IPv6 link-local
		"fd00:ec2::254/128", // AWS IPv6 IMDS
	)
	privatePrefixes = mustParsePrefixes(
		"0.0.0.0/8",
		"10.0.0.0/8",
		"100.64.0.0/10", // Carrier-grade NAT
		"127.0.0.0/8",
		"172.16.0.0/12",
		"192.0.0.0/24",
		"192.168.0.0/16",
		"198.18.0.0/15",
		"224.0.0.0/4",
		"240.0.0.0/4",
		"::/128",
		"::1/128",
		"fc00::/7",
		"ff00::/8",
	)
	blockedHostnames = map[string]struct{}{
		"metadata":                 {},
		"metadata.google.internal": {},
		"metadata.goog":            {},
		"instance-data":            {},
	}
)

func mustParsePrefixes(cidrs ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		p, err := netip.ParsePrefix(c)
		if err != nil {
			panic(err)
		}
		out = append(out, p)
	}
	return out
}

// ValidateURL performs pre-flight scheme and hostname validation on rawURL.
func (p Policy) ValidateURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("invalid url: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("blocked url scheme %q (only http/https allowed)", u.Scheme)
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return errors.New("url hostname is required")
	}
	if _, blocked := blockedHostnames[host]; blocked {
		return fmt.Errorf("blocked cloud metadata host %q", host)
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return p.checkIP(host, addr)
	}
	return nil
}

func (p Policy) isHostAllowed(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	for _, entry := range p.AllowHosts {
		e := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(entry), "."))
		if e == "" {
			continue
		}
		if e == h {
			return true
		}
		if strings.HasPrefix(e, "*.") && strings.HasSuffix(h, e[1:]) && len(h) > len(e)-1 {
			return true
		}
	}
	return false
}

func (p Policy) isIPExplicitlyAllowed(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, entry := range p.AllowHosts {
		e := strings.TrimSpace(entry)
		if e == "" {
			continue
		}
		if prefix, err := netip.ParsePrefix(e); err == nil {
			if prefix.Contains(addr) {
				return true
			}
			continue
		}
		if allowedIP, err := netip.ParseAddr(e); err == nil {
			if allowedIP.Unmap() == addr {
				return true
			}
		}
	}
	return false
}

func (p Policy) checkIP(host string, addr netip.Addr) error {
	addr = addr.Unmap()
	for _, prefix := range metadataPrefixes {
		if prefix.Contains(addr) {
			return fmt.Errorf("ssrf blocked: link-local/metadata IP %s (%s)", addr, host)
		}
	}
	if p.AllowPrivate || p.isHostAllowed(host) || p.isIPExplicitlyAllowed(addr) {
		return nil
	}
	for _, prefix := range privatePrefixes {
		if prefix.Contains(addr) {
			return fmt.Errorf("ssrf blocked: private/internal IP %s (%s)", addr, host)
		}
	}
	if !addr.IsGlobalUnicast() {
		return fmt.Errorf("ssrf blocked: non-global IP %s (%s)", addr, host)
	}
	return nil
}

// NewSafeHTTPClient builds an *http.Client whose DialContext validates every resolved IP
// before establishing a TCP connection (preventing DNS rebinding and redirect SSRF).
func NewSafeHTTPClient(timeout time.Duration, policy Policy) *http.Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	dialer := &net.Dialer{
		Timeout:   min(timeout, 10*time.Second),
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		MaxIdleConns:          100,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("invalid dial address %q: %w", addr, err)
			}
			lowerHost := strings.ToLower(strings.TrimSuffix(host, "."))
			if _, blocked := blockedHostnames[lowerHost]; blocked {
				return nil, fmt.Errorf("ssrf blocked: cloud metadata host %q", host)
			}

			if ip, err := netip.ParseAddr(host); err == nil {
				if err := policy.checkIP(host, ip); err != nil {
					return nil, err
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
			}

			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("no IP addresses resolved for %q", host)
			}

			var firstErr error
			for _, ip := range ips {
				if err := policy.checkIP(host, ip); err != nil {
					return nil, err
				}
			}
			for _, ip := range ips {
				conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
				if dialErr == nil {
					return conn, nil
				}
				if firstErr == nil {
					firstErr = dialErr
				}
			}
			return nil, firstErr
		},
	}

	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("stopped after 5 redirects")
			}
			return policy.ValidateURL(req.URL.String())
		},
	}
}
