package relay

import (
	"sync"
	"time"
)

type tenantNotifier struct {
	mu       sync.Mutex
	channels map[string]chan struct{}
}

func newTenantNotifier() *tenantNotifier {
	return &tenantNotifier{channels: map[string]chan struct{}{}}
}

func (n *tenantNotifier) Wait(tenantID string) <-chan struct{} {
	n.mu.Lock()
	defer n.mu.Unlock()
	ch, ok := n.channels[tenantID]
	if !ok {
		ch = make(chan struct{})
		n.channels[tenantID] = ch
	}
	return ch
}

func (n *tenantNotifier) Notify(tenantID string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if ch, ok := n.channels[tenantID]; ok {
		close(ch)
	}
	n.channels[tenantID] = make(chan struct{})
}

type bucket struct {
	tokens float64
	last   time.Time
}

type rateLimiter struct {
	mu      sync.Mutex
	rate    float64
	buckets map[string]*bucket
}

func newRateLimiter(rate float64) *rateLimiter {
	return &rateLimiter{rate: rate, buckets: map[string]*bucket{}}
}

func (r *rateLimiter) Allow(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	current := r.buckets[key]
	if current == nil {
		current = &bucket{tokens: r.rate, last: now}
		r.buckets[key] = current
	}
	current.tokens += now.Sub(current.last).Seconds() * r.rate
	if current.tokens > r.rate {
		current.tokens = r.rate
	}
	current.last = now
	if current.tokens < 1 {
		return false
	}
	current.tokens--
	return true
}
