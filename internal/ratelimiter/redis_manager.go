package ratelimiter

import (
	"log"
	"sync"
	"time"

	"github.com/MKR-24/distributed-rate-limiter/internal/metrics"
	"github.com/MKR-24/distributed-rate-limiter/internal/storage"
)

// How often to check whether an unavailable Redis is back.
const redisProbeInterval = time.Second

// RedisManager manages rate limiters with Redis Backend.
//
// While Redis is unavailable it enforces in-memory limits instead. Those are per
// instance, so N instances together may allow up to N times the configured limit
// until Redis returns.
type RedisManager struct {
	storage *storage.RedisStorage
	config  *Config
	ttl     time.Duration

	mu       sync.RWMutex
	degraded bool
	fallback *Manager

	stop     chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
}

// NewRedisManager creates a manager for the Redis server at redisAddr. If Redis is
// unavailable, the manager starts on in-memory limits and switches once it is back.
func NewRedisManager(config *Config, redisAddr string, redisPassword string, redisDB int) *RedisManager {
	rm := &RedisManager{
		storage:  storage.NewRedisStorage(redisAddr, redisPassword, redisDB),
		config:   config,
		ttl:      10 * time.Minute, //Cache TTL
		fallback: NewManager(config),
		stop:     make(chan struct{}),
	}

	if err := rm.storage.Ping(); err != nil {
		rm.degrade(err)
	} else {
		metrics.RedisUp.Set(1)
		log.Printf("Connected to Redis at %s", redisAddr)
	}

	return rm
}

func (rm *RedisManager) CheckLimit(clientID string, tokensRequested int32) (bool, int32, int64) {
	if tokensRequested <= 0 {
		tokensRequested = 1
	}

	allowed, tokens, ok := rm.takeTokens(clientID, tokensRequested)
	if !ok {
		return rm.fallbackManager().CheckLimit(clientID, tokensRequested)
	}
	if allowed {
		return true, int32(tokens), 0
	}

	tokensNeeded := float64(tokensRequested) - tokens
	retryAfterSeconds := tokensNeeded / rm.config.RefillRate
	retryAfterMs := int64(retryAfterSeconds * 1000)
	return false, int32(tokens), retryAfterMs
}

func (rm *RedisManager) GetStatus(clientID string) (int32, int32, float64) {
	_, tokens, ok := rm.takeTokens(clientID, 0)
	if !ok {
		return rm.fallbackManager().GetStatus(clientID)
	}
	return int32(tokens), rm.config.Capacity, rm.config.RefillRate
}

// takeTokens takes tokens in Redis. ok is false if Redis could not decide and the
// caller must use the in-memory limits.
func (rm *RedisManager) takeTokens(clientID string, tokensRequested int32) (allowed bool, tokens float64, ok bool) {
	if rm.Degraded() {
		return false, 0, false
	}

	allowed, tokens, err := rm.storage.TakeTokens(clientID, rm.config.Capacity, rm.config.RefillRate, tokensRequested, rm.ttl)
	if err != nil {
		metrics.RedisOperationsTotal.WithLabelValues("take_tokens", "error").Inc()
		if storage.IsUnavailable(err) {
			rm.degrade(err)
		} else {
			log.Printf("Redis error for client %s, using in-memory limit: %v", clientID, err)
		}
		return false, 0, false
	}
	metrics.RedisOperationsTotal.WithLabelValues("take_tokens", "success").Inc()
	return allowed, tokens, true
}

func (rm *RedisManager) GetClientCount() int {
	if rm.Degraded() {
		return rm.fallbackManager().GetClientCount()
	}
	count, err := rm.storage.GetClientCount()
	if err != nil {
		log.Printf("Error retrieving client count: %v", err)
		return 0
	}
	return count
}

// Degraded reports whether Redis is unavailable and in-memory limits are in use.
func (rm *RedisManager) Degraded() bool {
	rm.mu.RLock()
	defer rm.mu.RUnlock()
	return rm.degraded
}

func (rm *RedisManager) fallbackManager() *Manager {
	rm.mu.RLock()
	defer rm.mu.RUnlock()
	return rm.fallback
}

// degrade switches to in-memory limits and starts probing for Redis to return.
func (rm *RedisManager) degrade(cause error) {
	rm.mu.Lock()
	defer rm.mu.Unlock()

	select {
	case <-rm.stop:
		return
	default:
	}
	if rm.degraded {
		return
	}

	rm.degraded = true
	metrics.RedisUp.Set(0)
	log.Printf("Redis unavailable, using in-memory limits until it returns: %v", cause)

	rm.wg.Add(1)
	go rm.waitForRedis()
}

// waitForRedis switches back to Redis once it answers. The in-memory buckets are kept, so
// a flapping Redis does not hand out a full bucket on every outage.
func (rm *RedisManager) waitForRedis() {
	defer rm.wg.Done()

	ticker := time.NewTicker(redisProbeInterval)
	defer ticker.Stop()
	for {
		select {
		case <-rm.stop:
			return
		case <-ticker.C:
		}
		if rm.storage.Ping() != nil {
			continue
		}

		rm.mu.Lock()
		rm.degraded = false
		metrics.RedisUp.Set(1)
		rm.mu.Unlock()
		log.Println("Redis is back, using shared limits again")
		return
	}
}

func (rm *RedisManager) Close() error {
	rm.stopOnce.Do(func() {
		rm.mu.Lock()
		close(rm.stop)
		rm.mu.Unlock()
	})
	rm.wg.Wait()
	return rm.storage.Close()
}
