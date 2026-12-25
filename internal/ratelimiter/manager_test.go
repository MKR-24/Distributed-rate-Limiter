package ratelimiter

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestManager_StatusDoesNotCreateBuckets(t *testing.T) {
	manager := NewManager(NewConfig(5, 1))
	defer manager.Close()

	if remaining, _, _, nextMs := manager.GetStatus("unknown"); remaining != 5 || nextMs != 0 {
		t.Errorf("got remaining=%d nextMs=%d, want 5, 0", remaining, nextMs)
	}
	if count := manager.GetClientCount(); count != 0 {
		t.Errorf("reading a status created %d buckets", count)
	}
}

func TestManager_EvictsOnlyFullBuckets(t *testing.T) {
	manager := NewManager(NewConfig(5, slowRefill))
	defer manager.Close()

	manager.CheckLimit("active", 3)
	manager.CheckLimit("idle", 3)
	idle := manager.buckets["idle"]
	idle.lastRefill = idle.lastRefill.Add(-time.Hour) // long enough to refill

	manager.evictFullBuckets()

	if _, exists := manager.buckets["idle"]; exists {
		t.Error("the refilled bucket should be evicted")
	}
	if remaining, _, _, _ := manager.GetStatus("active"); remaining != 2 {
		t.Errorf("the active client has %d tokens after the cleanup, want 2", remaining)
	}
}

func TestManager_LimitHoldsDuringEviction(t *testing.T) {
	manager := NewManager(NewConfig(100, slowRefill))
	defer manager.Close()

	var allowed atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if ok, _, _ := manager.CheckLimit("client", 1); ok {
					allowed.Add(1)
				}
				manager.evictFullBuckets()
			}
		}()
	}
	wg.Wait()

	if got := allowed.Load(); got != 100 {
		t.Errorf("allowed %d requests, want 100", got)
	}
}

func TestTokenBucket_RetryAfterIsLongEnough(t *testing.T) {
	bucket := NewTokenBucket(1, 300) // 3.33 ms per token
	bucket.Allow(1)
	for i := 0; i < 20; i++ {
		_, _, retryAfterMs := bucket.Allow(1)
		time.Sleep(time.Duration(retryAfterMs) * time.Millisecond)
		if allowed, _, _ := bucket.Allow(1); !allowed {
			t.Fatal("denied after waiting for retry_after_ms")
		}
	}
}
