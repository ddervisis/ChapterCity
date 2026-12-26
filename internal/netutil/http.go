// Package netutil provides dialer-level SSRF-protected outbound HTTP clients.
// It splits outbound calls into a strict public policy (metadata & scanlator scrapers)
// and a local-integration policy (LAN/Docker services while still blocking cloud metadata).
package netutil

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"

	"github.com/ddervisis/ChapterCity/internal/domain"
)

// MaxHTTPRedirects caps outbound redirect chains to prevent redirect loops and SSRF pivoting.
const MaxHTTPRedirects = 5

// ErrBlockedIP is returned when an outbound connection resolves to a disallowed IP range.
var ErrBlockedIP = errors.New("outbound request blocked: target IP is disallowed by SSRF policy")

// Policy controls which resolved IP addresses an outbound HTTP client may dial.
type Policy uint8

const (
	// PolicyPublic blocks loopback, RFC1918, CGNAT, link-local, ULA, multicast, reserved, and cloud metadata IPs.
	PolicyPublic Policy = iota
	// PolicyLocalIntegration permits explicit LAN/Docker/loopback targets while still blocking cloud metadata and multicast.
	PolicyLocalIntegration
)

var publicBlockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),      // Unspecified / "this network"
	netip.MustParsePrefix("10.0.0.0/8"),     // RFC1918
	netip.MustParsePrefix("100.64.0.0/10"),  // CGNAT & Alibaba metadata 100.100.100.200
	netip.MustParsePrefix("127.0.0.0/8"),    // IPv4 loopback
	netip.MustParsePrefix("169.254.0.0/16"), // Link-local & AWS/GCP/Azure metadata
	netip.MustParsePrefix("172.16.0.0/12"),  // RFC1918
	netip.MustParsePrefix("192.168.0.0/16"), // RFC1918
	netip.MustParsePrefix("224.0.0.0/4"),    // Multicast
	netip.MustParsePrefix("240.0.0.0/4"),    // Reserved
	netip.MustParsePrefix("::/128"),         // IPv6 unspecified
	netip.MustParsePrefix("::1/128"),        // IPv6 loopback
	netip.MustParsePrefix("fc00::/7"),       // IPv6 ULA
	netip.MustParsePrefix("fe80::/10"),      // IPv6 link-local
	netip.MustParsePrefix("ff00::/8"),       // IPv6 multicast
	netip.MustParsePrefix("fd00:ec2::254/128"),
}

var localIntegrationBlockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),          // Unspecified
	netip.MustParsePrefix("169.254.169.254/32"), // AWS/GCP/Azure/DO IMDS
	netip.MustParsePrefix("169.254.170.2/32"),   // AWS ECS task metadata
	netip.MustParsePrefix("100.100.100.200/32"), // Alibaba Cloud metadata
	netip.MustParsePrefix("224.0.0.0/4"),        // Multicast
	netip.MustParsePrefix("240.0.0.0/4"),        // Reserved
	netip.MustParsePrefix("::/128"),             // IPv6 unspecified
	netip.MustParsePrefix("fd00:ec2::254/128"),  // AWS IPv6 IMDS
	netip.MustParsePrefix("ff00::/8"),           // IPv6 multicast
}

// NewPublicHTTPClient builds a strict SSRF-hardened client for public metadata APIs and scanlator scrapers.
func NewPublicHTTPClient(timeout time.Duration) *http.Client {
	return newHTTPClient(PolicyPublic, timeout)
}

// NewLocalIntegrationHTTPClient builds an SSRF-hardened client for user-configured local/Docker services
// (qBittorrent, SABnzbd, Prowlarr, FlareSolverr, Headless Browser CDP, Komga, Kavita) that still blocks cloud metadata IPs.
func NewLocalIntegrationHTTPClient(timeout time.Duration) *http.Client {
	return newHTTPClient(PolicyLocalIntegration, timeout)
}

// NewLocalIntegrationDialer returns a net.Dialer enforcing PolicyLocalIntegration at the socket Control level.
func NewLocalIntegrationDialer() *net.Dialer {
	return newPolicyDialer(PolicyLocalIntegration)
}

// ValidatePublicURL resolves rawURL's host and verifies every resolved IP satisfies PolicyPublic.
// Use this before forwarding an untrusted/YAML target URL to an external proxy such as FlareSolverr or CDP.
func ValidatePublicURL(ctx context.Context, rawURL string) error {
	if err := domain.ValidateHTTPURL(rawURL); err != nil {
		return err
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("%w: invalid URL", domain.ErrInvalidInput)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%w: URL host is required", domain.ErrInvalidInput)
	}
	if ip, pErr := netip.ParseAddr(host); pErr == nil {
		return ValidateDialAddr(PolicyPublic, ip)
	}

	resolveCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupNetIP(resolveCtx, "ip", host)
	if err != nil {
		return fmt.Errorf("resolve host %q: %w", host, err)
	}
	if len(addrs) == 0 {
		return fmt.Errorf("%w (no addresses for %q)", ErrBlockedIP, host)
	}
	for _, addr := range addrs {
		if err := ValidateDialAddr(PolicyPublic, addr); err != nil {
			return err
		}
	}
	return nil
}

// ValidateDialAddr checks whether addr is permitted under policy after unmapping IPv4-in-IPv6 addresses.
func ValidateDialAddr(policy Policy, addr netip.Addr) error {
	if !addr.IsValid() {
		return fmt.Errorf("%w (invalid ip)", ErrBlockedIP)
	}

	unmapped := addr.Unmap()

	var prefixes []netip.Prefix
	switch policy {
	case PolicyPublic:
		prefixes = publicBlockedPrefixes
	case PolicyLocalIntegration:
		prefixes = localIntegrationBlockedPrefixes
	default:
		return fmt.Errorf("%w (unknown policy)", ErrBlockedIP)
	}

	for _, prefix := range prefixes {
		if prefix.Contains(unmapped) {
			return fmt.Errorf("%w (%s)", ErrBlockedIP, unmapped.String())
		}
	}

	return nil
}

func newPolicyDialer(policy Policy) *net.Dialer {
	return &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_ string, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return fmt.Errorf("parse dial address %q: %w", address, err)
			}

			addr, err := netip.ParseAddr(host)
			if err != nil {
				return fmt.Errorf("parse dial ip %q: %w", host, err)
			}

			return ValidateDialAddr(policy, addr)
		},
	}
}

func newHTTPClient(policy Policy, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}

	dialer := newPolicyDialer(policy)

	transport := &http.Transport{
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		MaxIdleConns:          32,
		IdleConnTimeout:       60 * time.Second,
	}

	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= MaxHTTPRedirects {
				return fmt.Errorf("stopped after %d redirects", MaxHTTPRedirects)
			}

			return domain.ValidateHTTPURL(req.URL.String())
		},
	}
}
