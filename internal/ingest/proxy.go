package ingest

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	proxyFailureThreshold = 3
	proxyInitialCooldown  = 60 * time.Second
	proxyMaxCooldown      = time.Hour
)

// ProxyHealth reports the runtime health state of a single proxy in a ProxyPool.
type ProxyHealth struct {
	URL                 string `json:"url"`
	Healthy             bool   `json:"healthy"`
	ConsecutiveFailures int    `json:"consecutive_failures"`
	CooldownUntil       int64  `json:"cooldown_until,omitempty"`
}

type proxyEntry struct {
	url                 *url.URL
	raw                 string
	healthy             bool
	consecutiveFailures int
	cooldownUntil       time.Time
}

// ProxyPool manages round-robin rotation and circuit-breaking across proxy URLs.
type ProxyPool struct {
	mu      sync.Mutex
	entries []*proxyEntry
	nextIdx int
	now     func() time.Time
}

// NewProxyPool validates rawURLs and returns a ProxyPool.
// Supported schemes are http, https, and socks5 with a non-empty host.
// An empty slice returns a non-nil empty pool.
func NewProxyPool(rawURLs []string) (*ProxyPool, error) {
	entries := make([]*proxyEntry, 0, len(rawURLs))
	for _, raw := range rawURLs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return nil, fmt.Errorf("invalid proxy URL %q: empty URL", raw)
		}
		u, err := url.Parse(trimmed)
		if err != nil {
			return nil, fmt.Errorf("invalid proxy URL %q: %w", raw, err)
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" && scheme != "socks5" {
			return nil, fmt.Errorf("invalid proxy URL %q: unsupported scheme %q", raw, u.Scheme)
		}
		if u.Host == "" || u.Hostname() == "" {
			return nil, fmt.Errorf("invalid proxy URL %q: missing host", raw)
		}
		entries = append(entries, &proxyEntry{
			url:     u,
			raw:     u.String(),
			healthy: true,
		})
	}
	return &ProxyPool{
		entries: entries,
		now:     time.Now,
	}, nil
}

// Count returns the number of proxies configured in the pool.
func (p *ProxyPool) Count() int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.entries)
}

// Next returns the next eligible proxy URL using round-robin rotation.
// Proxies with an open circuit are skipped until their cooldown passes,
// after which they are eligible for a half-open retry.
func (p *ProxyPool) Next() (*url.URL, bool) {
	if p == nil {
		return nil, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	n := len(p.entries)
	if n == 0 {
		return nil, false
	}

	now := p.nowTime()
	for i := 0; i < n; i++ {
		idx := (p.nextIdx + i) % n
		entry := p.entries[idx]
		if entry.cooldownUntil.IsZero() || !now.Before(entry.cooldownUntil) {
			p.nextIdx = (idx + 1) % n
			return cloneURL(entry.url), true
		}
	}
	return nil, false
}

// RecordSuccess resets failure state and marks the matching proxy healthy.
func (p *ProxyPool) RecordSuccess(u *url.URL) {
	if p == nil || u == nil {
		return
	}
	target := u.String()

	p.mu.Lock()
	defer p.mu.Unlock()
	for _, entry := range p.entries {
		if entry.raw == target {
			entry.consecutiveFailures = 0
			entry.cooldownUntil = time.Time{}
			entry.healthy = true
			return
		}
	}
}

// RecordFailure increments the failure count for the matching proxy.
// After 3 consecutive failures, the circuit opens with exponential cooldown
// starting at 60s and capped at 1h.
func (p *ProxyPool) RecordFailure(u *url.URL) {
	if p == nil || u == nil {
		return
	}
	target := u.String()

	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.nowTime()
	for _, entry := range p.entries {
		if entry.raw == target {
			entry.consecutiveFailures++
			if entry.consecutiveFailures >= proxyFailureThreshold {
				entry.healthy = false
				entry.cooldownUntil = now.Add(proxyCooldownDuration(entry.consecutiveFailures))
			}
			return
		}
	}
}

// Status returns a snapshot of health information for all proxies in the pool.
func (p *ProxyPool) Status() []ProxyHealth {
	if p == nil {
		return []ProxyHealth{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	out := make([]ProxyHealth, len(p.entries))
	for i, entry := range p.entries {
		var cooldownUnix int64
		if !entry.cooldownUntil.IsZero() {
			cooldownUnix = entry.cooldownUntil.Unix()
		}
		out[i] = ProxyHealth{
			URL:                 entry.url.Redacted(),
			Healthy:             entry.healthy,
			ConsecutiveFailures: entry.consecutiveFailures,
			CooldownUntil:       cooldownUnix,
		}
	}
	return out
}

// ConfigureTransport sets tr.Proxy to select proxies via Next().
func (p *ProxyPool) ConfigureTransport(tr *http.Transport) {
	if p == nil || tr == nil {
		return
	}
	tr.Proxy = func(_ *http.Request) (*url.URL, error) {
		u, ok := p.Next()
		if !ok {
			return nil, nil
		}
		return u, nil
	}
}

func (p *ProxyPool) nowTime() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

func proxyCooldownDuration(failures int) time.Duration {
	if failures < proxyFailureThreshold {
		return 0
	}
	exp := failures - proxyFailureThreshold
	d := proxyInitialCooldown
	for i := 0; i < exp; i++ {
		if d >= proxyMaxCooldown/2 {
			return proxyMaxCooldown
		}
		d *= 2
	}
	return d
}

func cloneURL(u *url.URL) *url.URL {
	if u == nil {
		return nil
	}
	cp := *u
	if u.User != nil {
		ui := *u.User
		cp.User = &ui
	}
	return &cp
}
