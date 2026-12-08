package httpapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestAttemptLimiterBoundsEntries проверяет, что карта не растёт бесконечно:
// после prune свежие записи вытесняются до половины лимита.
func TestAttemptLimiterBoundsEntries(t *testing.T) {
	t.Parallel()

	lim := newAttemptLimiter(5, time.Minute)
	base := time.Now()
	for i := range attemptLimiterMaxEntries + 100 {
		idx := i
		lim.now = func() time.Time { return base.Add(time.Duration(idx) * time.Millisecond) }
		ip := fmt.Sprintf("10.1.%d.%d", (idx/254)+1, (idx%254)+1)
		_ = lim.allow(ip)
	}
	lim.mu.Lock()
	n := len(lim.hits)
	lim.mu.Unlock()
	if n > attemptLimiterMaxEntries {
		t.Fatalf("limiter entries = %d, want <= %d", n, attemptLimiterMaxEntries)
	}
}

// TestClientIPIgnoresSpoofedForwardedHeader проверяет, что поддельный
// X-Forwarded-For с не-loopback адреса игнорируется: ключ лимита — RemoteAddr.
func TestClientIPIgnoresSpoofedForwardedHeader(t *testing.T) {
	t.Parallel()

	srv := &Server{deps: Deps{TrustProxy: true}}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", http.NoBody)
	r.RemoteAddr = "203.0.113.7:1234"
	r.Header.Set("X-Forwarded-For", "1.2.3.4")
	if got := srv.clientIP(r); got != "203.0.113.7" {
		t.Fatalf("clientIP() = %q, want %q", got, "203.0.113.7")
	}
	r2 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", http.NoBody)
	r2.RemoteAddr = "127.0.0.1:1234"
	r2.Header.Set("X-Forwarded-For", "1.2.3.4")
	if got := srv.clientIP(r2); got != "1.2.3.4" {
		t.Fatalf("clientIP() behind loopback = %q, want %q", got, "1.2.3.4")
	}
}
