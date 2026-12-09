package ratelimit

import (
	"container/list"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const defaultMaxBuckets = 10000

type bucket struct {
	key      string
	tokens   float64
	lastSeen time.Time
}

// IPLimiter is a bounded, thread-safe per-IP token-bucket rate limiter with LRU eviction.
type IPLimiter struct {
	mu         sync.Mutex
	rate       float64
	burst      float64
	maxBuckets int
	now        func() time.Time
	buckets    map[string]*list.Element
	lru        *list.List
}

// NewIPLimiter constructs a per-IP token-bucket rate limiter.
func NewIPLimiter(ratePerSec float64, burst int) *IPLimiter {
	if ratePerSec <= 0 {
		ratePerSec = 2
	}
	if burst <= 0 {
		burst = 120
	}
	return &IPLimiter{
		rate:       ratePerSec,
		burst:      float64(burst),
		maxBuckets: defaultMaxBuckets,
		now:        func() time.Time { return time.Now().UTC() },
		buckets:    make(map[string]*list.Element),
		lru:        list.New(),
	}
}

// Allow consumes one token for ip and reports whether the request is permitted
// along with the Retry-After delay in seconds when denied.
func (l *IPLimiter) Allow(ip string) (bool, int) {
	if l == nil {
		return true, 0
	}
	key := strings.TrimSpace(ip)
	if key == "" {
		key = "unknown"
	}
	now := l.now()

	l.mu.Lock()
	defer l.mu.Unlock()

	var b *bucket
	if elem, ok := l.buckets[key]; ok {
		b = elem.Value.(*bucket)
		elapsed := now.Sub(b.lastSeen).Seconds()
		if elapsed > 0 {
			b.tokens += elapsed * l.rate
			if b.tokens > l.burst {
				b.tokens = l.burst
			}
		}
		b.lastSeen = now
		l.lru.MoveToFront(elem)
	} else {
		if len(l.buckets) >= l.maxBuckets {
			l.evictLocked(now)
		}
		b = &bucket{
			key:      key,
			tokens:   l.burst,
			lastSeen: now,
		}
		elem = l.lru.PushFront(b)
		l.buckets[key] = elem
	}

	if b.tokens >= 1 {
		b.tokens -= 1
		return true, 0
	}
	return false, 60
}

func (l *IPLimiter) evictLocked(now time.Time) {
	cutoff := now.Add(-5 * time.Minute)
	for elem := l.lru.Back(); elem != nil; {
		prev := elem.Prev()
		b := elem.Value.(*bucket)
		if b.lastSeen.Before(cutoff) {
			l.lru.Remove(elem)
			delete(l.buckets, b.key)
		}
		elem = prev
	}
	for len(l.buckets) >= l.maxBuckets {
		oldest := l.lru.Back()
		if oldest == nil {
			break
		}
		b := oldest.Value.(*bucket)
		l.lru.Remove(oldest)
		delete(l.buckets, b.key)
	}
}

// ClientIP extracts the remote IP address from r.RemoteAddr without port.
func ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}
