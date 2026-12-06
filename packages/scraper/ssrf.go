package scraper

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// Sentinel errors returned by the scraper security and limit guards.
var (
	ErrSSRFBlocked     = errors.New("URL blocked by SSRF policy")
	ErrInvalidURL      = errors.New("invalid URL")
	ErrPayloadTooLarge = errors.New("response payload exceeds maximum allowed size")
	ErrRateLimited     = errors.New("rate limit exceeded")
	ErrTimeout         = errors.New("request timed out")
)

var blockedHostnames = map[string]bool{
	"localhost":                true,
	"localhost.localdomain":    true,
	"ip6-localhost":            true,
	"ip6-loopback":             true,
	"metadata.google.internal": true,
	"metadata.goog":            true,
	"instance-data":            true,
	"host.docker.internal":     true,
	"gateway.docker.internal":  true,
}

// IsBlockedIP reports whether ip belongs to a non-public, loopback, private, link-local,
// CGNAT, cloud-metadata, multicast, or unspecified network range.
func IsBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	// Unmap IPv4-mapped IPv6 addresses (e.g. ::ffff:127.0.0.1 or ::ffff:169.254.169.254)
	// so they cannot bypass IPv4 private/loopback checks.
	addr = addr.Unmap()

	if !addr.IsValid() ||
		addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		addr.IsInterfaceLocalMulticast() {
		return true
	}

	if addr.Is4() {
		b := addr.As4()
		// 0.0.0.0/8 ("this host" network)
		if b[0] == 0 {
			return true
		}
		// 100.64.0.0/10 (RFC 6598 Shared Address Space / CGNAT / Tailscale)
		if b[0] == 100 && b[1] >= 64 && b[1] <= 127 {
			return true
		}
		// 192.0.0.0/24 (IETF Protocol Assignments)
		if b[0] == 192 && b[1] == 0 && b[2] == 0 {
			return true
		}
		// 198.18.0.0/15 (Benchmarking)
		if b[0] == 198 && (b[1] == 18 || b[1] == 19) {
			return true
		}
		// 240.0.0.0/4 (Reserved / Broadcast 255.255.255.255)
		if b[0] >= 240 {
			return true
		}
	}

	if addr.Is6() {
		b := addr.As16()
		// 64:ff9b::/96 (NAT64 well-known prefix — could translate to private IPv4)
		if b[0] == 0x00 && b[1] == 0x64 && b[2] == 0xff && b[3] == 0x9b {
			return true
		}
		// 100::/64 (Discard-Only Address Block)
		if b[0] == 0x01 && b[1] == 0x00 && b[2] == 0x00 && b[3] == 0x00 {
			return true
		}
	}

	return false
}

// ValidateURL parses rawURL and verifies scheme, hostname, and resolved IP addresses against SSRF policy.
func ValidateURL(ctx context.Context, rawURL string, allowPrivate bool) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty URL", ErrInvalidURL)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: scheme %q is not allowed (only http/https)", ErrSSRFBlocked, u.Scheme)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: URLs with embedded credentials are not allowed", ErrSSRFBlocked)
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return nil, fmt.Errorf("%w: missing hostname", ErrInvalidURL)
	}

	if !allowPrivate {
		if isBlockedHostname(host) {
			return nil, fmt.Errorf("%w: hostname %q is not allowed", ErrSSRFBlocked, host)
		}
		if ip := net.ParseIP(host); ip != nil {
			if IsBlockedIP(ip) {
				return nil, fmt.Errorf("%w: IP address %q is private or restricted", ErrSSRFBlocked, ip.String())
			}
			return u, nil
		}
		lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		addrs, err := net.DefaultResolver.LookupIPAddr(lookupCtx, host)
		if err != nil {
			return nil, fmt.Errorf("DNS lookup failed for %q: %w", host, err)
		}
		if len(addrs) == 0 {
			return nil, fmt.Errorf("%w: no IP addresses resolved for %q", ErrSSRFBlocked, host)
		}
		for _, a := range addrs {
			if IsBlockedIP(a.IP) {
				return nil, fmt.Errorf("%w: host %q resolved to restricted IP %s", ErrSSRFBlocked, host, a.IP.String())
			}
		}
	}
	return u, nil
}

func isBlockedHostname(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if blockedHostnames[h] {
		return true
	}
	for _, suffix := range []string{".localhost", ".local", ".localdomain", ".internal", ".home.arpa"} {
		if strings.HasSuffix(h, suffix) {
			return true
		}
	}
	return false
}

// safeDialContext resolves host at connection time, enforces IsBlockedIP on every address
// (mitigating DNS rebinding), and dials the first verified public IP directly.
func safeDialContext(dialer *net.Dialer, allowPrivate bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if allowPrivate {
			return dialer.DialContext(ctx, network, addr)
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid dial address %q", ErrSSRFBlocked, addr)
		}
		if isBlockedHostname(host) {
			return nil, fmt.Errorf("%w: hostname %q is blocked", ErrSSRFBlocked, host)
		}
		if ip := net.ParseIP(host); ip != nil {
			if IsBlockedIP(ip) {
				return nil, fmt.Errorf("%w: IP %s is restricted", ErrSSRFBlocked, ip.String())
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		}

		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("%w: no IPs resolved for %q", ErrSSRFBlocked, host)
		}
		for _, candidate := range ips {
			if IsBlockedIP(candidate.IP) {
				return nil, fmt.Errorf("%w: host %q resolved to restricted IP %s", ErrSSRFBlocked, host, candidate.IP.String())
			}
		}

		var lastErr error
		for _, candidate := range ips {
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(candidate.IP.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
}
