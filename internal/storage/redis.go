package storage

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

//Redis Storage implements distributed token bucket storage
type RedisStorage struct {
	client *redis.Client
	ctx   context.Context
}

//NewRedisStorage creates a new RedisStorage instance. It does not connect: use Ping
//to find out whether Redis is reachable.
func NewRedisStorage(addr string, password string, db int) *RedisStorage {
	client := redis.NewClient(&redis.Options{
		Addr: addr,
		Password: password,
		DB: db,
		// Fail fast: callers fall back to in-memory limits when Redis does not answer.
		DialTimeout: time.Second,
		DialerRetries: 1,
		ReadTimeout: 500 * time.Millisecond,
		WriteTimeout: 500 * time.Millisecond,
		// Taking tokens is not idempotent, so a timed-out call must not be repeated.
		MaxRetries: -1,
		PoolSize: 10,
		MinIdleConns: 5,
	})

	return &RedisStorage{
		client: client,
		ctx: context.Background(),
	}
}

// takeTokensScript refills a bucket and takes tokens from it in one atomic step,
// so concurrent requests cannot spend the same tokens twice. It uses the Redis
// clock, so all instances agree on elapsed time.
//
// KEYS[1] bucket key
// ARGV    capacity, refill rate (tokens/sec), tokens requested, TTL (ms)
//
// Requesting 0 tokens reads the bucket without changing it. The balance is
// returned as a string because Redis truncates Lua numbers to integers.
var takeTokensScript = redis.NewScript(`
local capacity = tonumber(ARGV[1])
local rate = tonumber(ARGV[2])
local requested = tonumber(ARGV[3])

local t = redis.call('TIME')
local now = t[1] * 1000 + math.floor(t[2] / 1000)

local state = redis.call('HMGET', KEYS[1], 'tokens', 'last_refill')
local tokens = tonumber(state[1] or '') or capacity
local last = tonumber(state[2] or '') or now

if now < last then
	-- The clock was set back. Refill from now on, not once it has caught up.
	last = now
	if requested > 0 then
		redis.call('HSET', KEYS[1], 'last_refill', string.format('%.0f', now))
	end
end

local elapsed = (now - last) / 1000
tokens = math.min(capacity, tokens + elapsed * rate)

local allowed = 0
if tokens >= requested then
	allowed = 1
	if requested > 0 then
		tokens = tokens - requested
		redis.call('HSET', KEYS[1], 'tokens', string.format('%.6f', tokens), 'last_refill', string.format('%.0f', now))
		redis.call('PEXPIRE', KEYS[1], ARGV[4])
	end
end
return {allowed, string.format('%.6f', tokens)}
`)

// TakeTokens atomically refills the client's bucket and takes the requested tokens
// if enough are available. It returns whether they were taken and the balance.
func (r *RedisStorage) TakeTokens(clientID string, capacity int32, refillRate float64, requested int32, ttl time.Duration) (bool, float64, error) {
	key := fmt.Sprintf("ratelimit:%s", clientID)

	result, err := takeTokensScript.Run(r.ctx, r.client, []string{key},
		capacity, refillRate, requested, ttl.Milliseconds()).Slice()
	if err != nil {
		return false, 0, fmt.Errorf("failed to take tokens in Redis: %w", err)
	}
	if len(result) != 2 {
		return false, 0, fmt.Errorf("unexpected token script result: %v", result)
	}
	allowed, okAllowed := result[0].(int64)
	balance, okBalance := result[1].(string)
	if !okAllowed || !okBalance {
		return false, 0, fmt.Errorf("unexpected token script result: %v", result)
	}
	tokens, err := strconv.ParseFloat(balance, 64)
	if err != nil {
		return false, 0, fmt.Errorf("failed to parse token balance: %w", err)
	}
	return allowed == 1, tokens, nil
}

// IsUnavailable reports whether err means Redis could not be reached, as opposed to
// Redis answering with an error or the local connection pool being busy.
func IsUnavailable(err error) bool {
	var reply redis.Error
	return err != nil && !errors.As(err, &reply) && !errors.Is(err, redis.ErrPoolTimeout)
}

// IsConnectionLost reports whether err means Redis could not be reached, but not
// because it was too slow to answer. A new connection may work right away.
func IsConnectionLost(err error) bool {
	var netErr net.Error
	return IsUnavailable(err) && !(errors.As(err, &netErr) && netErr.Timeout())
}

//DeleteTokenBucket deletes the token bucket from Redis
func (r *RedisStorage) DeleteTokenBucket(clientID string) error{
	key := fmt.Sprintf("ratelimit:%s", clientID)
	return r.client.Del(r.ctx,key).Err()
}

//Close Redis connection
func (r *RedisStorage) Close() error {
	return r.client.Close()
}

//Ping Redis server
func (r *RedisStorage) Ping() error {
	return r.client.Ping(r.ctx).Err()
}

//GetClientCount returns the approximate number of clients stored in Redis. It uses
//SCAN because KEYS blocks Redis, and every rate limit check, while it runs.
func (r *RedisStorage) GetClientCount() (int, error){
	count := 0
	var cursor uint64
	for {
		keys, next, err := r.client.Scan(r.ctx, cursor, "ratelimit:*", 1000).Result()
		if err != nil {
			return 0, fmt.Errorf("failed to get client count from Redis: %w", err)
		}
		count += len(keys)
		if next == 0 {
			return count, nil
		}
		cursor = next
	}
}
