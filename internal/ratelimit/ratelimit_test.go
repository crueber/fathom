package ratelimit

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestIPLimiterBurstDenialAndRefill(t *testing.T) {
	lim := NewIPLimiter(2, 3)
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	lim.now = func() time.Time { return now }

	// Burst of 3 requests should succeed immediately.
	for i := 0; i < 3; i++ {
		allowed, retryAfter := lim.Allow("203.0.113.10")
		if !allowed || retryAfter != 0 {
			t.Fatalf("burst request %d expected (true, 0), got (%v, %d)", i, allowed, retryAfter)
		}
	}

	// 4th request exceeds burst and must return Retry-After: 60.
	if allowed, retryAfter := lim.Allow("203.0.113.10"); allowed || retryAfter != 60 {
		t.Fatalf("expected denial (false, 60), got (%v, %d)", allowed, retryAfter)
	}

	// Advancing by 250ms refills 0.5 tokens (< 1), still denied.
	now = now.Add(250 * time.Millisecond)
	if allowed, retryAfter := lim.Allow("203.0.113.10"); allowed || retryAfter != 60 {
		t.Fatalf("expected denial at 0.5 tokens (false, 60), got (%v, %d)", allowed, retryAfter)
	}

	// Advancing another 250ms reaches 1.0 tokens, allowing 1 request then denying the next.
	now = now.Add(250 * time.Millisecond)
	if allowed, retryAfter := lim.Allow("203.0.113.10"); !allowed || retryAfter != 0 {
		t.Fatalf("expected 1 token refill (true, 0), got (%v, %d)", allowed, retryAfter)
	}
	if allowed, retryAfter := lim.Allow("203.0.113.10"); allowed || retryAfter != 60 {
		t.Fatalf("expected denial after spending refilled token (false, 60), got (%v, %d)", allowed, retryAfter)
	}

	// Advancing far into the future caps tokens at burst (3).
	now = now.Add(10 * time.Minute)
	for i := 0; i < 3; i++ {
		if allowed, retryAfter := lim.Allow("203.0.113.10"); !allowed || retryAfter != 0 {
			t.Fatalf("post-cap burst request %d expected (true, 0), got (%v, %d)", i, allowed, retryAfter)
		}
	}
	if allowed, retryAfter := lim.Allow("203.0.113.10"); allowed || retryAfter != 60 {
		t.Fatalf("expected denial past burst cap (false, 60), got (%v, %d)", allowed, retryAfter)
	}
}

func TestIPLimiterDistinctIPIsolationAndNilSafety(t *testing.T) {
	var nilLim *IPLimiter
	if allowed, retryAfter := nilLim.Allow("198.51.100.1"); !allowed || retryAfter != 0 {
		t.Fatalf("nil limiter expected (true, 0), got (%v, %d)", allowed, retryAfter)
	}

	lim := NewIPLimiter(1, 2)
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	lim.now = func() time.Time { return now }

	// Exhaust IP A.
	for i := 0; i < 2; i++ {
		if allowed, _ := lim.Allow("198.51.100.1"); !allowed {
			t.Fatalf("IP A request %d unexpectedly denied", i)
		}
	}
	if allowed, retryAfter := lim.Allow("198.51.100.1"); allowed || retryAfter != 60 {
		t.Fatalf("IP A expected denied (false, 60), got (%v, %d)", allowed, retryAfter)
	}

	// IP B has an independent bucket.
	for i := 0; i < 2; i++ {
		if allowed, retryAfter := lim.Allow("198.51.100.2"); !allowed || retryAfter != 0 {
			t.Fatalf("IP B request %d expected (true, 0), got (%v, %d)", i, allowed, retryAfter)
		}
	}
	if allowed, retryAfter := lim.Allow("198.51.100.2"); allowed || retryAfter != 60 {
		t.Fatalf("IP B expected denied (false, 60), got (%v, %d)", allowed, retryAfter)
	}

	// Blank/whitespace IP maps to "unknown" bucket.
	if allowed, _ := lim.Allow("   "); !allowed {
		t.Fatalf("first blank IP request expected allowed")
	}
	if allowed, _ := lim.Allow(""); !allowed {
		t.Fatalf("second blank IP request expected allowed")
	}
	if allowed, retryAfter := lim.Allow("\t"); allowed || retryAfter != 60 {
		t.Fatalf("third blank IP request expected denied (false, 60), got (%v, %d)", allowed, retryAfter)
	}
}

func TestIPLimiterBoundedEviction(t *testing.T) {
	t.Run("evicts stale buckets past 5 minute cutoff", func(t *testing.T) {
		lim := NewIPLimiter(1, 2)
		lim.maxBuckets = 3
		now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
		lim.now = func() time.Time { return now }

		for _, ip := range []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"} {
			if allowed, _ := lim.Allow(ip); !allowed {
				t.Fatalf("expected %s allowed", ip)
			}
		}
		if len(lim.buckets) != 3 {
			t.Fatalf("expected 3 buckets, got %d", len(lim.buckets))
		}

		// Advance past 5-minute stale cutoff so all 3 are evicted before inserting a 4th.
		now = now.Add(6 * time.Minute)
		if allowed, _ := lim.Allow("10.0.0.4"); !allowed {
			t.Fatalf("expected 10.0.0.4 allowed")
		}
		if len(lim.buckets) != 1 {
			t.Fatalf("expected stale buckets evicted leaving 1 bucket, got %d", len(lim.buckets))
		}
		if _, ok := lim.buckets["10.0.0.4"]; !ok {
			t.Fatalf("expected 10.0.0.4 bucket to remain")
		}
	})

	t.Run("evicts only least-recently-used bucket when full without resetting active buckets", func(t *testing.T) {
		lim := NewIPLimiter(1, 1)
		lim.maxBuckets = 3
		now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
		lim.now = func() time.Time { return now }

		for _, ip := range []string{"10.0.1.1", "10.0.1.2", "10.0.1.3"} {
			if allowed, _ := lim.Allow(ip); !allowed {
				t.Fatalf("expected %s allowed", ip)
			}
		}
		if len(lim.buckets) != 3 {
			t.Fatalf("expected 3 buckets before eviction, got %d", len(lim.buckets))
		}

		// Touch 10.0.1.1 so it is MRU and exhausted; 10.0.1.2 becomes oldest (LRU).
		now = now.Add(100 * time.Millisecond)
		if allowed, retryAfter := lim.Allow("10.0.1.1"); allowed || retryAfter != 60 {
			t.Fatalf("expected 10.0.1.1 to be rate-limited, got (%v, %d)", allowed, retryAfter)
		}

		// Adding a 4th fresh IP evicts only 10.0.1.2 (LRU), keeping 10.0.1.1 and 10.0.1.3 intact.
		now = now.Add(100 * time.Millisecond)
		if allowed, _ := lim.Allow("10.0.1.4"); !allowed {
			t.Fatalf("expected 10.0.1.4 allowed")
		}
		if len(lim.buckets) != lim.maxBuckets {
			t.Fatalf("expected bounded bucket count %d, got %d", lim.maxBuckets, len(lim.buckets))
		}
		if _, ok := lim.buckets["10.0.1.2"]; ok {
			t.Fatalf("expected LRU bucket 10.0.1.2 to be evicted")
		}
		for _, kept := range []string{"10.0.1.1", "10.0.1.3", "10.0.1.4"} {
			if _, ok := lim.buckets[kept]; !ok {
				t.Fatalf("expected active bucket %s to remain", kept)
			}
		}
		// Active bucket 10.0.1.1 must still retain its exhausted state rather than resetting.
		if allowed, retryAfter := lim.Allow("10.0.1.1"); allowed || retryAfter != 60 {
			t.Fatalf("expected 10.0.1.1 rate limit preserved after LRU eviction, got (%v, %d)", allowed, retryAfter)
		}
	})
}

func TestClientIP(t *testing.T) {
	reqWithPort := httptest.NewRequest(http.MethodGet, "/", nil)
	reqWithPort.RemoteAddr = "192.0.2.55:43210"
	if got := ClientIP(reqWithPort); got != "192.0.2.55" {
		t.Fatalf("ClientIP with port = %q, want 192.0.2.55", got)
	}

	reqBare := httptest.NewRequest(http.MethodGet, "/", nil)
	reqBare.RemoteAddr = " 192.0.2.99 "
	if got := ClientIP(reqBare); got != "192.0.2.99" {
		t.Fatalf("ClientIP bare = %q, want 192.0.2.99", got)
	}
}
