// Package ratelimit limits how often something may happen per key, where a key is any string that identifies
// who is asking: an IP address, an email address, a token ID.
//
// Every key has its own token bucket. A bucket starts full, each allowed event takes one token, and tokens
// come back at a steady rate:
//
//	limiter, err := ratelimit.New(ratelimit.Limit{Events: 30, Per: time.Hour, Burst: 10}, clock.System{})
//	if err != nil {
//		return err
//	}
//	if allowed, retryAfter := limiter.Allow(ip); !allowed {
//		// Refuse, and tell the caller to come back after retryAfter.
//	}
//
// # Scope
//
// Limits are held in memory. They are per process, so several replicas each enforce their own, and they reset
// on restart. That suits slowing down abuse such as password guessing; it doesn't suit quotas or billing.
//
// # Memory
//
// A key is forgotten only once its bucket is full again. A full bucket is exactly what an unknown key starts
// with, so forgetting a key never gives it extra capacity. Forgetting happens during calls to Allow, a few
// keys at a time, so there is no background goroutine to stop and no call that pauses to clean up everything.
//
// The number of keys is capped (DefaultMaxKeys, or WithMaxKeys), because an attacker can send a different key
// with every request. When the cap is reached and no bucket is full yet, unknown keys are refused until one is;
// keys that are already known keep working normally. The trade-off is that an attacker with enough distinct
// keys can keep new callers out for as long as the attack lasts. The alternative, dropping keys that are still
// in use, would let the same attacker reset their own limits, and the limiter would stop protecting anything.
//
// Callers can make the cap hard to reach by choosing keys that are expensive to vary (an IPv6 /64 prefix rather
// than a full address) and by checking those before cheap ones such as email addresses. The cap counts keys, not
// bytes, so callers should also reject overlong keys.
package ratelimit

import (
	"container/heap"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/zeyrie/crowzex/pkg/clock"
)

// DefaultMaxKeys is the number of keys a Limiter tracks at once unless WithMaxKeys says otherwise.
const DefaultMaxKeys = 100_000

// maxRefillTime bounds how long an empty bucket may take to fill, well within what a time.Duration can hold.
const maxRefillTime = 100 * 365 * 24 * time.Hour

// maxForgottenPerCall bounds the clean-up work of one call. It is more than the one key a call can add, so
// clean-up always catches up.
const maxForgottenPerCall = 2

// Limit says how often events may happen: Events per Per in the long run, with up to Burst at once.
type Limit struct {
	Events int
	Per    time.Duration
	Burst  int
}

func (l Limit) validate() error {
	if l.Events < 1 {
		return fmt.Errorf("events must be at least 1, got %d", l.Events)
	}
	if l.Per <= 0 {
		return fmt.Errorf("period must be positive, got %v", l.Per)
	}
	if l.Burst < 1 {
		return fmt.Errorf("burst must be at least 1, got %d", l.Burst)
	}
	if float64(l.Burst)/l.perSecond() > maxRefillTime.Seconds() {
		return fmt.Errorf("a burst of %d at %d events per %v takes over 100 years to refill", l.Burst, l.Events, l.Per)
	}
	return nil
}

func (l Limit) perSecond() float64 { return float64(l.Events) / l.Per.Seconds() }

// Option changes a Limiter's defaults.
type Option func(*Limiter)

// WithMaxKeys sets how many keys are tracked at once. The package documentation explains what happens when
// the maximum is reached.
func WithMaxKeys(n int) Option {
	return func(l *Limiter) { l.maxKeys = n }
}

// Limiter applies the same Limit to every key separately. Create it with New. It is safe for concurrent use.
type Limiter struct {
	limit   Limit
	clock   clock.Clock
	maxKeys int

	mu      sync.Mutex
	buckets map[string]*bucket
	refills refillQueue
}

// New returns a Limiter that applies limit to every key, using c to tell the time.
func New(limit Limit, c clock.Clock, opts ...Option) (*Limiter, error) {
	l := &Limiter{
		limit:   limit,
		clock:   c,
		maxKeys: DefaultMaxKeys,
		buckets: make(map[string]*bucket),
	}
	for _, opt := range opts {
		opt(l)
	}

	if err := limit.validate(); err != nil {
		return nil, fmt.Errorf("ratelimit: %w", err)
	}
	if c == nil {
		return nil, errors.New("ratelimit: clock is required")
	}
	if l.maxKeys < 1 {
		return nil, fmt.Errorf("ratelimit: max keys must be at least 1, got %d", l.maxKeys)
	}
	return l, nil
}

// Allow reports whether an event for key may happen now, and counts it if so. If not, retryAfter is how long to
// wait before trying again; it is zero for an allowed event. A refused event uses no capacity, so retrying early
// doesn't extend the wait.
//
// After retryAfter an event for key is allowed, unless other events took the capacity first. When sending it
// as an HTTP Retry-After header, round up to whole seconds.
func (l *Limiter) Allow(key string) (allowed bool, retryAfter time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	// Read under the lock, so buckets see time in order.
	now := l.clock.Now()
	l.forgetFull(now)

	b, known := l.buckets[key]
	if !known {
		if len(l.buckets) >= l.maxKeys {
			return false, l.refills[0].fullAt.Sub(now)
		}
		b = l.track(key)
	}

	if wait := b.take(now); wait > 0 {
		return false, wait
	}
	b.fullAt = l.fullAt(b, now)
	heap.Fix(&l.refills, b.position)
	return true, 0
}

// forgetFull drops a few of the keys whose buckets are full again.
func (l *Limiter) forgetFull(now time.Time) {
	for range maxForgottenPerCall {
		if len(l.refills) == 0 || l.refills[0].fullAt.After(now) {
			return
		}
		full := heap.Pop(&l.refills).(*bucket)
		delete(l.buckets, full.key)
	}
}

func (l *Limiter) track(key string) *bucket {
	b := &bucket{key: key, tokens: rate.NewLimiter(rate.Limit(l.limit.perSecond()), l.limit.Burst)}
	l.buckets[key] = b
	heap.Push(&l.refills, b)
	return b
}

// fullAt returns when b will be full if nothing more is taken from it. It rounds up, so that a key is never
// forgotten early.
func (l *Limiter) fullAt(b *bucket, now time.Time) time.Time {
	missing := float64(l.limit.Burst) - b.tokens.TokensAt(now)
	nanoseconds := math.Ceil(missing / l.limit.perSecond() * float64(time.Second))
	return now.Add(time.Duration(nanoseconds))
}
