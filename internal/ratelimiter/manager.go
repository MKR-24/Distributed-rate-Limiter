package ratelimiter

import (
	"sync"
	"time"
)

// How often to drop the buckets of idle clients.
const evictionInterval = time.Minute

// Manager manages rate limiters for multiple clients
type Manager struct {
	mu      sync.RWMutex
	buckets map[string]*TokenBucket //clientID -> TokenBucket
	config  *Config

	stop     chan struct{}
	stopOnce sync.Once
}

// New Manager creates new rate limiter manager. Close it to stop its cleanup.
func NewManager(config *Config) *Manager {
	if config == nil {
		config = DefaultConfig()
	}

	m := &Manager{
		buckets: make(map[string]*TokenBucket),
		config:  config,
		stop:    make(chan struct{}),
	}
	go m.evictPeriodically()
	return m
}

// Creating and getting Buckets
func (m *Manager) getOrCreateBucket(clientID string) *TokenBucket {
	m.mu.RLock()
	bucket, exists := m.buckets[clientID]
	m.mu.RUnlock()

	if exists {
		return bucket
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	//Just for confirmation double checking
	if bucket, exists := m.buckets[clientID]; exists {
		return bucket
	}

	bucket = NewTokenBucket(m.config.Capacity, m.config.RefillRate)
	m.buckets[clientID] = bucket
	return bucket
}

// Check if client can make request
func (m *Manager) CheckLimit(clientID string, tokensRequested int32) (bool, int32, int64) {
	if tokensRequested <= 0 {
		tokensRequested = 1
	}

	for {
		bucket := m.getOrCreateBucket(clientID)
		bucket.mu.Lock()
		if bucket.evicted { // evicted since we looked it up, so get a new one
			bucket.mu.Unlock()
			continue
		}
		allowed, remaining, retryAfterMs := bucket.allow(tokensRequested)
		bucket.mu.Unlock()
		return allowed, remaining, retryAfterMs
	}
}

// Current status of client bucket. Unknown clients have a full bucket, and asking
// about them does not create one.
func (m *Manager) GetStatus(clientID string) (int32, int32, float64, int64) {
	m.mu.RLock()
	bucket, exists := m.buckets[clientID]
	m.mu.RUnlock()

	if !exists {
		return m.config.Capacity, m.config.Capacity, m.config.RefillRate, 0
	}
	return bucket.GetStatus()
}

// Number of clients
func (m *Manager) GetClientCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.buckets)
}

// Close stops the cleanup of idle clients.
func (m *Manager) Close() error {
	m.stopOnce.Do(func() { close(m.stop) })
	return nil
}

func (m *Manager) evictPeriodically() {
	ticker := time.NewTicker(evictionInterval)
	defer ticker.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-ticker.C:
			m.evictFullBuckets()
		}
	}
}

// evictFullBuckets drops the buckets that have refilled completely, so memory is
// bounded by the number of recently active clients.
func (m *Manager) evictFullBuckets() {
	m.mu.RLock()
	clientIDs := make([]string, 0, len(m.buckets))
	for clientID := range m.buckets {
		clientIDs = append(clientIDs, clientID)
	}
	m.mu.RUnlock()

	// Lock per bucket so that requests are not held up by a long cleanup.
	for _, clientID := range clientIDs {
		m.mu.Lock()
		if bucket, exists := m.buckets[clientID]; exists && bucket.evictIfFull() {
			delete(m.buckets, clientID)
		}
		m.mu.Unlock()
	}
}
