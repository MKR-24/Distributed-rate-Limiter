package ratelimiter

import (
	"log"
	"math"
	"sync"
	"time"

	"github.com/MKR-24/distributed-rate-limiter/internal/metrics"
	"github.com/MKR-24/distributed-rate-limiter/internal/storage"
)

// How often to check whether Redis is available.
const redisProbeInterval = time.Second

// RedisManager manages rate limiters with Redis Backend.
//
// While Redis is unavailable it enforces in-memory limits instead. Those are per
// instance, so N instances together may allow up to N times the configured limit
// until Redis returns.
type RedisManager struct {
	storage  *storage.RedisStorage
	config   *Config
	ttl      time.Duration
	fallback *Manager

	mu       sync.RWMutex
	degraded bool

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
		ttl:      bucketTTL(config),
		fallback: NewManager(config),
		stop:     make(chan struct{}),
	}

	if err := rm.storage.Ping(); err != nil {
		rm.degrade(err)
	} else {
		metrics.RedisUp.Set(1)
		log.Printf("Connected to Redis at %s", redisAddr)
	}

	rm.wg.Add(1)
	go rm.monitorRedis()

	return rm
}

// bucketTTL returns how long Redis keeps an idle bucket. It must outlast a full
// refill, because an expired bucket comes back full.
func bucketTTL(config *Config) time.Duration {
	const minTTL, maxTTL = 10 * time.Minute, 10 * 365 * 24 * time.Hour
	refillSeconds := math.Ceil(float64(config.Capacity) / config.RefillRate)
	if refillSeconds >= maxTTL.Seconds() {
		return maxTTL
	}
	return max(minTTL, time.Duration(refillSeconds)*time.Second)
}

func (rm *RedisManager) CheckLimit(clientID string, tokensRequested int32) (bool, int32, int64) {
	if tokensRequested <= 0 {
		tokensRequested = 1
	}

	allowed, tokens, ok := rm.takeTokens(clientID, tokensRequested)
	if !ok {
		return rm.fallback.CheckLimit(clientID, tokensRequested)
	}
	if allowed {
		return true, int32(tokens), 0
	}

	return false, int32(tokens), refillMs(float64(tokensRequested)-tokens, rm.config.RefillRate)
}

func (rm *RedisManager) GetStatus(clientID string) (int32, int32, float64, int64) {
	_, tokens, ok := rm.takeTokens(clientID, 0)
	if !ok {
		return rm.fallback.GetStatus(clientID)
	}
	return int32(tokens), rm.config.Capacity, rm.config.RefillRate, nextTokenMs(tokens, rm.config.Capacity, rm.config.RefillRate)
}

// takeTokens takes tokens in Redis. ok is false if Redis could not decide and the
// caller must use the in-memory limits.
func (rm *RedisManager) takeTokens(clientID string, tokensRequested int32) (allowed bool, tokens float64, ok bool) {
	if rm.Degraded() {
		return false, 0, false
	}

	take := func() (bool, float64, error) {
		return rm.storage.TakeTokens(clientID, rm.config.Capacity, rm.config.RefillRate, tokensRequested, rm.ttl)
	}
	allowed, tokens, err := take()
	if storage.IsConnectionLost(err) && !rm.Degraded() {
		// Often just one lost connection, so try again before giving up on Redis. If
		// the first attempt did take tokens, the client pays twice, which is better
		// than letting all clients exceed their limit. A timeout is not
		// retried, because that would double the wait when Redis hangs.
		allowed, tokens, err = take()
	}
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
		return rm.fallback.GetClientCount()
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

// degrade switches to in-memory limits until monitorRedis finds Redis available.
func (rm *RedisManager) degrade(cause error) {
	rm.mu.Lock()
	defer rm.mu.Unlock()

	if rm.degraded {
		return
	}
	rm.degraded = true
	metrics.RedisUp.Set(0)
	log.Printf("Redis unavailable, using in-memory limits until it returns: %v", cause)
}

// restore switches back to Redis. The in-memory buckets are kept, so a flapping Redis
// does not hand out a full bucket on every outage.
func (rm *RedisManager) restore() {
	rm.mu.Lock()
	defer rm.mu.Unlock()

	if !rm.degraded {
		return
	}
	rm.degraded = false
	metrics.RedisUp.Set(1)
	log.Println("Redis is back, using shared limits again")
}

// monitorRedis checks Redis regularly, so that an outage is noticed without waiting
// for a request to fail, and so that its end is noticed at all.
func (rm *RedisManager) monitorRedis() {
	defer rm.wg.Done()

	ticker := time.NewTicker(redisProbeInterval)
	defer ticker.Stop()
	for {
		select {
		case <-rm.stop:
			return
		case <-ticker.C:
		}

		err := rm.storage.Ping()
		if storage.IsConnectionLost(err) && !rm.Degraded() {
			err = rm.storage.Ping() // one lost connection is not an outage
		}
		if err == nil {
			rm.restore()
		} else if storage.IsUnavailable(err) {
			rm.degrade(err)
		}
	}
}

func (rm *RedisManager) Close() error {
	rm.stopOnce.Do(func() { close(rm.stop) })
	rm.wg.Wait()
	rm.fallback.Close()
	return rm.storage.Close()
}
