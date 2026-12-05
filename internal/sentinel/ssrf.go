package sentinel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// ErrSSRFBlocked is returned when a target URL resolves to a private, loopback, link-local,
// cloud-metadata, or otherwise disallowed network destination while private URLs are not opted in.
var ErrSSRFBlocked = errors.New("ssrf blocked")

var sentinelBlockedCIDRs = mustParseSentinelCIDRs([]string{
	"0.0.0.0/8",      // RFC 1122 "this network"
	"10.0.0.0/8",     // RFC 1918 private
	"100.64.0.0/10",  // RFC 6598 CGNAT / Tailscale
	"127.0.0.0/8",    // IPv4 loopback
	"169.254.0.0/16", // Link-local / Cloud metadata (AWS/GCP/Azure IMDS)
	"172.16.0.0/12",  // RFC 1918 private
	"192.0.0.0/24",   // IETF protocol assignments
	"192.168.0.0/16", // RFC 1918 private
	"198.18.0.0/15",  // Benchmarking
	"224.0.0.0/4",    // Multicast
	"240.0.0.0/4",    // Reserved / Broadcast
	"::/128",         // IPv6 unspecified
	"::1/128",        // IPv6 loopback
	"fc00::/7",       // IPv6 ULA private
	"fe80::/10",      // IPv6 link-local
	"ff00::/8",       // IPv6 multicast
	"64:ff9b::/96",   // NAT64 well-known prefix
	"64:ff9b:1::/48", // NAT64 local-use
	"::ffff:0:0/96",  // IPv4-mapped IPv6 (unwrapped & checked below)
})

func mustParseSentinelCIDRs(raw []string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(raw))
	for _, s := range raw {
		_, cidr, err := net.ParseCIDR(s)
		if err != nil {
			panic("invalid sentinel SSRF CIDR " + s + ": " + err.Error())
		}
		out = append(out, cidr)
	}
	return out
}

// IsPrivateOrBlockedIP reports whether ip falls into loopback, private, link-local,
// CGNAT, multicast, cloud metadata, or reserved ranges.
func IsPrivateOrBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	} else if len(ip) == net.IPv6len && ip[0] == 0 && ip[1] == 0x64 && ip[2] == 0xff && ip[3] == 0x9b {
		embedded := net.IPv4(ip[12], ip[13], ip[14], ip[15])
		if IsPrivateOrBlockedIP(embedded) {
			return true
		}
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	for _, cidr := range sentinelBlockedCIDRs {
		if cidr.Contains(ip) {
			return true
		}
	}
	return false
}

// ValidateTargetURL checks scheme, host, credentials, and resolved IPs against SSRF rules.
func ValidateTargetURL(ctx context.Context, rawURL string, allowPrivate bool) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, fmt.Errorf("empty url")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("invalid url: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: unsupported scheme %q (only http/https allowed)", ErrSSRFBlocked, u.Scheme)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: embedded credentials in url are not allowed", ErrSSRFBlocked)
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if host == "" {
		return nil, fmt.Errorf("url missing hostname")
	}
	if allowPrivate {
		return u, nil
	}

	if isBlockedSentinelHostname(host) {
		return nil, fmt.Errorf("%w: forbidden host %q (set SENTINEL_ALLOW_PRIVATE_URLS=true to explicitly allow LAN targets)", ErrSSRFBlocked, host)
	}
	if ip := net.ParseIP(host); ip != nil {
		if IsPrivateOrBlockedIP(ip) {
			return nil, fmt.Errorf("%w: destination IP %s is in a private or reserved range", ErrSSRFBlocked, ip.String())
		}
		return u, nil
	}

	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("DNS lookup failed for %q: %w", host, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("DNS lookup returned no addresses for %q", host)
	}
	for _, addr := range ips {
		if IsPrivateOrBlockedIP(addr.IP) {
			return nil, fmt.Errorf("%w: host %q resolved to blocked IP %s", ErrSSRFBlocked, host, addr.IP.String())
		}
	}
	return u, nil
}

func isBlockedSentinelHostname(host string) bool {
	switch host {
	case "localhost", "localhost.localdomain", "ip6-localhost", "ip6-loopback",
		"metadata.google.internal", "metadata.goog", "metadata",
		"host.docker.internal", "gateway.docker.internal":
		return true
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".home.arpa"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

// safeSentinelDialContext resolves hostnames at connect time and rejects private/loopback IPs
// to mitigate DNS rebinding attacks.
func safeSentinelDialContext(dialer *net.Dialer, allowPrivate bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if allowPrivate {
			return dialer.DialContext(ctx, network, addr)
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		cleanHost := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
		if isBlockedSentinelHostname(cleanHost) {
			return nil, fmt.Errorf("%w: forbidden host %q", ErrSSRFBlocked, cleanHost)
		}
		if ip := net.ParseIP(cleanHost); ip != nil {
			if IsPrivateOrBlockedIP(ip) {
				return nil, fmt.Errorf("%w: destination IP %s is blocked", ErrSSRFBlocked, ip.String())
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		}

		ips, err := net.DefaultResolver.LookupIPAddr(ctx, cleanHost)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("no IP addresses resolved for %q", cleanHost)
		}
		var allowed []net.IP
		for _, a := range ips {
			if IsPrivateOrBlockedIP(a.IP) {
				return nil, fmt.Errorf("%w: host %q resolved to blocked IP %s", ErrSSRFBlocked, cleanHost, a.IP.String())
			}
			allowed = append(allowed, a.IP)
		}
		var lastErr error
		for _, ip := range allowed {
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
}
