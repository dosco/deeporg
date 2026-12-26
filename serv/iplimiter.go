package serv

import (
	"net/http"
	"sync"
	"time"

	lru "github.com/hashicorp/golang-lru/v2/simplelru"
	"golang.org/x/time/rate"
)

// Each server owns a bounded set of buckets. Serialize first use so
// concurrent requests from one IP always consume the same burst allowance.
type ipLimiters struct {
	mu      sync.Mutex
	entries *lru.LRU[string, ipBucket]
}

type ipBucket struct {
	limiter *rate.Limiter
	expires time.Time
}

func newIPLimiters() *ipLimiters {
	entries, _ := lru.NewLRU[string, ipBucket](10, nil)
	return &ipLimiters{entries: entries}
}

func (b *ipLimiters) get(ip string, limit float64, burst int) *rate.Limiter {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	if v, ok := b.entries.Get(ip); ok && now.Before(v.expires) && v.limiter.Limit() == rate.Limit(limit) && v.limiter.Burst() == burst {
		return v.limiter
	}
	limiter := rate.NewLimiter(rate.Limit(limit), burst)
	b.entries.Add(ip, ipBucket{limiter, now.Add(5 * time.Minute)})
	return limiter
}

// rateLimiter is a middleware that limits the number of requests per IP
func rateLimiter(s1 *HttpService, h http.Handler) http.Handler {
	buckets := newIPLimiters()
	fn := func(w http.ResponseWriter, r *http.Request) {
		cfg := s1.Load().(*graphjinService).conf().RateLimiter
		ip := clientAddressWithHeader(r, cfg.IPHeader)
		if !buckets.get(ip, cfg.Rate, cfg.Bucket).Allow() {
			http.Error(w, "429 Too Many Requests", http.StatusTooManyRequests)
			return
		}

		h.ServeHTTP(w, r)
	}

	return http.HandlerFunc(fn)
}
