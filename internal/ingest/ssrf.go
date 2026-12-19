package ingest

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

const (
	maxRedirects      = 5
	defaultHTTPTO     = 30 * time.Second
	dialTimeout       = 10 * time.Second
	dialKeepAlive     = 30 * time.Second
	maxIdleConns      = 100
	idleConnTimeout   = 90 * time.Second
	tlsHandshakeTO    = 10 * time.Second
	expectContinueTO  = 1 * time.Second
)

var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("::/128"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("ff00::/8"),
}

// ValidateURLScheme ensures rawURL is a valid http or https URL with a non-empty host.
func ValidateURLScheme(rawURL string) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return errors.New("url is empty")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("parse url: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("disallowed url scheme %q: only http and https are allowed", u.Scheme)
	}
	if u.Hostname() == "" {
		return errors.New("url host is empty")
	}
	return nil
}

// NewSafeTransport returns an http.Transport that validates resolved IP addresses
// after DNS lookup and blocks loopback, private, link-local, CGNAT, multicast,
// and unspecified ranges unless matched by allowPrivate.
func NewSafeTransport(allowPrivate []netip.Prefix) *http.Transport {
	allowed := normalizePrefixes(allowPrivate)
	dialer := &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: dialKeepAlive,
		Control: func(network, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return fmt.Errorf("ssrf guard: parse dial address %q: %w", address, err)
			}
			addr, err := netip.ParseAddr(host)
			if err != nil {
				return fmt.Errorf("ssrf guard: parse resolved ip %q: %w", host, err)
			}
			if isBlockedAddr(addr, allowed) {
				return fmt.Errorf("ssrf guard: blocked egress to %s", addr.Unmap())
			}
			return nil
		},
	}

	return &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          maxIdleConns,
		IdleConnTimeout:       idleConnTimeout,
		TLSHandshakeTimeout:   tlsHandshakeTO,
		ExpectContinueTimeout: expectContinueTO,
	}
}

// NewSafeHTTPClient returns an http.Client using NewSafeTransport, permitting
// only http/https schemes and at most 5 redirects.
func NewSafeHTTPClient(timeout time.Duration, allowPrivate []netip.Prefix) *http.Client {
	if timeout <= 0 {
		timeout = defaultHTTPTO
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: NewSafeTransport(allowPrivate),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return fmt.Errorf("stopped after %d redirects", maxRedirects)
			}
			if err := ValidateURLScheme(req.URL.String()); err != nil {
				return fmt.Errorf("redirect blocked: %w", err)
			}
			return nil
		},
	}
}

func normalizePrefixes(prefixes []netip.Prefix) []netip.Prefix {
	if len(prefixes) == 0 {
		return nil
	}
	out := make([]netip.Prefix, 0, len(prefixes))
	for _, p := range prefixes {
		if !p.IsValid() {
			continue
		}
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		out = append(out, p.Masked())
	}
	return out
}

func isBlockedAddr(addr netip.Addr, allowPrivate []netip.Prefix) bool {
	if !addr.IsValid() {
		return true
	}
	normalized := addr.Unmap().WithZone("")
	for _, p := range allowPrivate {
		if p.Contains(normalized) {
			return false
		}
	}
	if normalized.IsLoopback() ||
		normalized.IsPrivate() ||
		normalized.IsLinkLocalUnicast() ||
		normalized.IsLinkLocalMulticast() ||
		normalized.IsMulticast() ||
		normalized.IsUnspecified() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(normalized) {
			return true
		}
	}
	return false
}
