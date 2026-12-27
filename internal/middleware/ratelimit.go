package middleware

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	bucketIdleTTL   = 5 * time.Minute
	cleanupInterval = time.Minute
	maxBuckets      = 10000
)

// ClientIP extracts the caller IP, honoring proxy headers only when trustProxy is true.
func ClientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			if first := strings.TrimSpace(strings.Split(xff, ",")[0]); first != "" {
				return parseOrRaw(first)
			}
		}
		if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
			return parseOrRaw(xri)
		}
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func parseOrRaw(s string) string {
	if ip := net.ParseIP(s); ip != nil {
		return ip.String()
	}
	return s
}

type bucket struct {
	tokens float64
	last   time.Time
}

// RateLimiter enforces a per-IP token bucket limit measured in requests per minute.
type RateLimiter struct {
	rpm        int
	rate       float64
	capacity   float64
	maxBuckets int
	trustProxy bool

	mu       sync.Mutex
	buckets  map[string]*bucket
	stopOnce sync.Once
	stopCh   chan struct{}
}

// NewRateLimiter creates a per-IP token bucket limiter; rpm <= 0 disables limiting.
func NewRateLimiter(rpm int, trustProxy bool) *RateLimiter {
	rl := &RateLimiter{
		rpm:        rpm,
		maxBuckets: maxBuckets,
		trustProxy: trustProxy,
		stopCh:     make(chan struct{}),
	}
	if rpm <= 0 {
		return rl
	}
	rl.rate = float64(rpm) / 60.0
	rl.capacity = float64(rpm)
	rl.buckets = make(map[string]*bucket)
	go rl.cleanupLoop()
	return rl
}

// Stop halts the background cleanup goroutine. Calling Stop multiple times is safe.
func (rl *RateLimiter) Stop() {
	rl.stopOnce.Do(func() {
		close(rl.stopCh)
	})
}

func (rl *RateLimiter) cleanupLoop() {
	ticker := time.NewTicker(cleanupInterval)
	defer ticker.Stop()
	for {
		select {
		case <-rl.stopCh:
			return
		case now := <-ticker.C:
			rl.cleanup(now)
		}
	}
}

func (rl *RateLimiter) cleanup(now time.Time) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	for ip, b := range rl.buckets {
		if now.Sub(b.last) > bucketIdleTTL {
			delete(rl.buckets, ip)
		}
	}
}

func (rl *RateLimiter) evictIfFull(now time.Time) {
	limit := rl.maxBuckets
	if limit <= 0 {
		limit = maxBuckets
	}
	if len(rl.buckets) < limit {
		return
	}
	// Evict expired buckets first.
	for ip, b := range rl.buckets {
		if now.Sub(b.last) > bucketIdleTTL {
			delete(rl.buckets, ip)
		}
	}
	// If still at capacity, evict the oldest last-seen entry.
	for len(rl.buckets) >= limit {
		var oldestIP string
		var oldestTime time.Time
		found := false
		for ip, b := range rl.buckets {
			if !found || b.last.Before(oldestTime) {
				oldestIP = ip
				oldestTime = b.last
				found = true
			}
		}
		if !found {
			break
		}
		delete(rl.buckets, oldestIP)
	}
}

func (rl *RateLimiter) allow(ip string, now time.Time) bool {
	if rl.rpm <= 0 {
		return true
	}
	rl.mu.Lock()
	defer rl.mu.Unlock()

	b, ok := rl.buckets[ip]
	if !ok {
		rl.evictIfFull(now)
		rl.buckets[ip] = &bucket{
			tokens: rl.capacity - 1,
			last:   now,
		}
		return true
	}
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens = min(rl.capacity, b.tokens+elapsed*rl.rate)
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// Middleware rejects requests over the configured RPM with 429 Too Many Requests.
func (rl *RateLimiter) Middleware(next http.Handler) http.Handler {
	if rl.rpm <= 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !rl.allow(ClientIP(r, rl.trustProxy), time.Now()) {
			w.Header().Set("Retry-After", "60")
			if strings.EqualFold(strings.TrimSpace(r.Header.Get("HX-Request")), "true") {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`<div class="error-banner" role="alert">Too many requests. Please wait a moment and try again.</div>`))
				return
			}
			http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}
