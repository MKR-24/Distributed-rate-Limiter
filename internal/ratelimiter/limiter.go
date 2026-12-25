package ratelimiter

import (
	"math"
	"sync"
	"time"
)

// TokenBucket => token bucket for single client
type TokenBucket struct {
	mu         sync.Mutex
	tokens     float64
	capacity   int32
	refillRate float64
	lastRefill time.Time
	evicted    bool // removed from its Manager, must no longer be used
}

// Create New Token Bucket
func NewTokenBucket(capacity int32, refillRate float64) *TokenBucket {
	return &TokenBucket{
		tokens:     float64(capacity),
		capacity:   capacity,
		refillRate: refillRate,
		lastRefill: time.Now(),
	}
}

// Refill function based on time elapsed
func (tb *TokenBucket) refill() {
	now := time.Now()
	elapsed := now.Sub(tb.lastRefill).Seconds()

	//Calculate tokens to add
	tokensToAdd := elapsed * tb.refillRate

	//Adding tokens with limit
	tb.tokens = min(tb.tokens+tokensToAdd, float64(tb.capacity))
	tb.lastRefill = now
}

// Check when Requst can be made
func (tb *TokenBucket) Allow(tokensRequested int32) (bool, int32, int64) {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	return tb.allow(tokensRequested)
}

// allow is Allow for callers that hold tb.mu.
func (tb *TokenBucket) allow(tokensRequested int32) (bool, int32, int64) {
	// Refill tokens
	tb.refill()

	// Check current tokens count
	if tb.tokens >= float64(tokensRequested) {
		tb.tokens -= float64(tokensRequested)
		return true, int32(tb.tokens), 0
	}

	//Not Enough Tokens
	return false, int32(tb.tokens), refillMs(float64(tokensRequested)-tb.tokens, tb.refillRate)
}

// GetStatus returns the remaining tokens, the capacity, the refill rate and the
// time in ms until the next whole token.
func (tb *TokenBucket) GetStatus() (int32, int32, float64, int64) {
	tb.mu.Lock()
	defer tb.mu.Unlock()

	tb.refill()
	return int32(tb.tokens), tb.capacity, tb.refillRate, nextTokenMs(tb.tokens, tb.capacity, tb.refillRate)
}

// evictIfFull marks the bucket as unusable if it is full. A full bucket is the same
// as a new one, so dropping it never changes a client's limit.
func (tb *TokenBucket) evictIfFull() bool {
	tb.mu.Lock()
	defer tb.mu.Unlock()

	tb.refill()
	tb.evicted = tb.tokens >= float64(tb.capacity)
	return tb.evicted
}

// refillMs returns the time in ms until the given number of tokens is refilled,
// rounded up so that a client retrying after it is not denied again.
func refillMs(tokens, refillRate float64) int64 {
	ms := math.Ceil(tokens / refillRate * 1000)
	if ms >= math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(ms)
}

// nextTokenMs returns the time in ms until the next whole token, or 0 if the bucket is full.
func nextTokenMs(tokens float64, capacity int32, refillRate float64) int64 {
	if tokens >= float64(capacity) {
		return 0
	}
	return refillMs(math.Floor(tokens)+1-tokens, refillRate)
}
