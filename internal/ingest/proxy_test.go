package ingest

import (
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestNewProxyPool_EmptyAndValidation(t *testing.T) {
	empty, err := NewProxyPool(nil)
	if err != nil {
		t.Fatalf("NewProxyPool(nil) unexpected error: %v", err)
	}
	if empty == nil {
		t.Fatal("NewProxyPool(nil) returned nil pool, want non-nil empty pool")
	}
	if empty.Count() != 0 {
		t.Fatalf("Count() = %d, want 0", empty.Count())
	}
	if u, ok := empty.Next(); ok || u != nil {
		t.Fatalf("Next() = (%v, %v), want (nil, false)", u, ok)
	}
	if st := empty.Status(); len(st) != 0 {
		t.Fatalf("Status() len = %d, want 0", len(st))
	}

	invalid := []string{
		"",
		"   ",
		"ftp://proxy.example:21",
		"socks4://proxy.example:1080",
		"http://",
		"https:///missing-host",
		"://broken",
	}
	for _, raw := range invalid {
		if _, err := NewProxyPool([]string{raw}); err == nil {
			t.Errorf("NewProxyPool(%q) succeeded, want error", raw)
		}
	}

	valid := []string{
		"http://proxy1.example:8080",
		"https://proxy2.example:8443",
		"socks5://proxy3.example:1080",
	}
	pool, err := NewProxyPool(valid)
	if err != nil {
		t.Fatalf("NewProxyPool(valid) error: %v", err)
	}
	if pool.Count() != 3 {
		t.Fatalf("Count() = %d, want 3", pool.Count())
	}
}

func TestProxyPool_RoundRobinAndCircuitBreaker(t *testing.T) {
	rawURLs := []string{
		"http://p1.example:8080",
		"http://p2.example:8080",
		"http://p3.example:8080",
	}
	pool, err := NewProxyPool(rawURLs)
	if err != nil {
		t.Fatalf("NewProxyPool: %v", err)
	}

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	pool.now = func() time.Time { return now }

	// Round-robin rotation across healthy proxies.
	wantOrder := []string{rawURLs[0], rawURLs[1], rawURLs[2], rawURLs[0]}
	for i, want := range wantOrder {
		got, ok := pool.Next()
		if !ok || got.String() != want {
			t.Fatalf("step %d: Next() = (%v, %v), want %s", i, got, ok, want)
		}
	}

	// Open circuit on p1 after 3 consecutive failures.
	p1, _ := url.Parse(rawURLs[0])
	pool.RecordFailure(p1)
	pool.RecordFailure(p1)
	st := pool.Status()
	if !st[0].Healthy || st[0].ConsecutiveFailures != 2 || st[0].CooldownUntil != 0 {
		t.Fatalf("after 2 failures p1 status = %+v, want healthy with 2 failures and no cooldown", st[0])
	}

	pool.RecordFailure(p1)
	st = pool.Status()
	wantCooldown := now.Add(60 * time.Second).Unix()
	if st[0].Healthy || st[0].ConsecutiveFailures != 3 || st[0].CooldownUntil != wantCooldown {
		t.Fatalf("after 3 failures p1 status = %+v, want unhealthy cooldown=%d", st[0], wantCooldown)
	}

	// Next() skips open circuit p1 and rotates p2 -> p3 -> p2.
	for i, want := range []string{rawURLs[1], rawURLs[2], rawURLs[1]} {
		got, ok := pool.Next()
		if !ok || got.String() != want {
			t.Fatalf("skip step %d: Next() = (%v, %v), want %s", i, got, ok, want)
		}
	}

	// Open circuits on p2 and p3 too -> Next() returns false.
	p2, _ := url.Parse(rawURLs[1])
	p3, _ := url.Parse(rawURLs[2])
	for i := 0; i < 3; i++ {
		pool.RecordFailure(p2)
		pool.RecordFailure(p3)
	}
	if u, ok := pool.Next(); ok || u != nil {
		t.Fatalf("all circuits open: Next() = (%v, %v), want (nil, false)", u, ok)
	}

	// Advance past 60s cooldown: half-open retry resumes at nextIdx (p3).
	now = now.Add(60 * time.Second)
	got, ok := pool.Next()
	if !ok {
		t.Fatal("after cooldown elapsed, Next() returned false, want half-open retry")
	}
	if got.String() != rawURLs[2] {
		t.Fatalf("half-open Next() = %s, want %s", got.String(), rawURLs[2])
	}

	// RecordFailure again doubles cooldown (120s).
	pool.RecordFailure(p1)
	st = pool.Status()
	wantDouble := now.Add(120 * time.Second).Unix()
	if st[0].ConsecutiveFailures != 4 || st[0].CooldownUntil != wantDouble || st[0].Healthy {
		t.Fatalf("4th failure p1 status = %+v, want failures=4 cooldown=%d unhealthy", st[0], wantDouble)
	}

	// Exponential cooldown caps at 1h.
	for i := 0; i < 10; i++ {
		pool.RecordFailure(p1)
	}
	st = pool.Status()
	wantCap := now.Add(time.Hour).Unix()
	if st[0].CooldownUntil != wantCap {
		t.Fatalf("capped cooldown = %d, want %d", st[0].CooldownUntil, wantCap)
	}

	// RecordSuccess resets failures, clears cooldown, and marks healthy.
	pool.RecordSuccess(p1)
	st = pool.Status()
	if !st[0].Healthy || st[0].ConsecutiveFailures != 0 || st[0].CooldownUntil != 0 {
		t.Fatalf("after RecordSuccess p1 status = %+v, want healthy reset", st[0])
	}
}

func TestProxyPool_ConfigureTransportAndStatusRedaction(t *testing.T) {
	pool, err := NewProxyPool([]string{
		"http://user:secret@p1.example:8080",
		"http://p2.example:8080",
	})
	if err != nil {
		t.Fatalf("NewProxyPool: %v", err)
	}

	st := pool.Status()
	if st[0].URL != "http://user:xxxxx@p1.example:8080" {
		t.Errorf("Status[0].URL = %q, want redacted credentials", st[0].URL)
	}

	tr := &http.Transport{}
	pool.ConfigureTransport(tr)
	if tr.Proxy == nil {
		t.Fatal("ConfigureTransport left tr.Proxy nil")
	}

	req, _ := http.NewRequest(http.MethodGet, "https://target.example/feed.xml", nil)
	got1, err := tr.Proxy(req)
	if err != nil || got1 == nil || got1.Hostname() != "p1.example" {
		t.Fatalf("first tr.Proxy = (%v, %v), want p1.example", got1, err)
	}
	got2, err := tr.Proxy(req)
	if err != nil || got2 == nil || got2.Hostname() != "p2.example" {
		t.Fatalf("second tr.Proxy = (%v, %v), want p2.example", got2, err)
	}
}
