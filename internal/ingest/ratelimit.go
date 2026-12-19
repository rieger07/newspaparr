package ingest

import (
	"context"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

const (
	defaultReqPerMin    = 12.0
	defaultBurst        = 3
	defaultBaseInterval = 5 * time.Minute
	maxBackoffDuration  = 6 * time.Hour
)

// DomainLimiter enforces per-domain token-bucket rate limits.
type DomainLimiter struct {
	mu           sync.Mutex
	limiters     map[string]*rate.Limiter
	defaultRate  rate.Limit
	defaultBurst int
}

// NewDomainLimiter creates a DomainLimiter defaulting to 12 req/min with burst 3.
func NewDomainLimiter() *DomainLimiter {
	return &DomainLimiter{
		limiters:     make(map[string]*rate.Limiter),
		defaultRate:  rate.Limit(defaultReqPerMin / 60.0),
		defaultBurst: defaultBurst,
	}
}

// SetDomainLimit overrides the rate limit for a domain.
func (l *DomainLimiter) SetDomainLimit(domain string, reqPerMin float64, burst int) {
	key := normalizeDomain(domain)
	if key == "" {
		return
	}
	limRate := l.defaultRate
	if reqPerMin > 0 {
		limRate = rate.Limit(reqPerMin / 60.0)
	}
	if burst <= 0 {
		burst = 1
	}

	l.mu.Lock()
	l.limiters[key] = rate.NewLimiter(limRate, burst)
	l.mu.Unlock()
}

// Wait blocks until a request token is available for domain or ctx is canceled.
func (l *DomainLimiter) Wait(ctx context.Context, domain string) error {
	key := normalizeDomain(domain)
	l.mu.Lock()
	lim, ok := l.limiters[key]
	if !ok {
		lim = rate.NewLimiter(l.defaultRate, l.defaultBurst)
		l.limiters[key] = lim
	}
	l.mu.Unlock()
	return lim.Wait(ctx)
}

// ComputeBackoff returns the delay before the next poll attempt.
// Positive numeric seconds and future HTTP-date Retry-After headers take precedence,
// capped at 6 hours. Otherwise exponential backoff from baseInterval is used, capped at 6 hours.
func ComputeBackoff(consecutiveFailures int, retryAfterHeader string, baseInterval time.Duration, now time.Time) time.Duration {
	if ra := strings.TrimSpace(retryAfterHeader); ra != "" {
		if secs, err := strconv.ParseInt(ra, 10, 64); err == nil {
			if secs > 0 {
				maxSecs := int64(maxBackoffDuration / time.Second)
				if secs >= maxSecs {
					return maxBackoffDuration
				}
				return time.Duration(secs) * time.Second
			}
		} else if retryTime, err := http.ParseTime(ra); err == nil {
			if retryTime.After(now) {
				d := retryTime.Sub(now)
				if d > maxBackoffDuration {
					return maxBackoffDuration
				}
				return d
			}
		}
	}

	if baseInterval <= 0 {
		baseInterval = defaultBaseInterval
	}
	if baseInterval >= maxBackoffDuration {
		return maxBackoffDuration
	}
	if consecutiveFailures <= 0 {
		return baseInterval
	}

	d := baseInterval
	for i := 0; i < consecutiveFailures; i++ {
		if d >= maxBackoffDuration/2 {
			return maxBackoffDuration
		}
		d *= 2
	}
	return d
}

func normalizeDomain(domain string) string {
	d := strings.TrimSpace(strings.ToLower(domain))
	if host, _, err := net.SplitHostPort(d); err == nil {
		d = host
	}
	d = strings.TrimSuffix(d, ".")
	d = strings.TrimPrefix(d, "www.")
	return d
}
