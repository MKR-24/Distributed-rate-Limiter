package ratelimiter

import (
	"bytes"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

// Refills far too slowly to add a token during a test.
const slowRefill = 0.001

func newTestManager(t *testing.T, addr string, capacity int32) *RedisManager {
	t.Helper()
	rm := NewRedisManager(NewConfig(capacity, slowRefill), addr, "", 0)
	t.Cleanup(func() { rm.Close() })
	return rm
}

func waitUntilDegraded(t *testing.T, rm *RedisManager, want bool) {
	t.Helper()
	deadline := time.Now().Add(5 * redisProbeInterval)
	for rm.Degraded() != want {
		if time.Now().After(deadline) {
			t.Fatalf("manager did not reach degraded=%v", want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func countAllowed(rm *RedisManager, client string, requests int) int {
	allowed := 0
	for i := 0; i < requests; i++ {
		if ok, _, _ := rm.CheckLimit(client, 1); ok {
			allowed++
		}
	}
	return allowed
}

func TestRedisManager_ConcurrentInstancesShareLimit(t *testing.T) {
	mr := miniredis.RunT(t)

	var allowed atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		rm := newTestManager(t, mr.Addr(), 100)
		for j := 0; j < 10; j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				allowed.Add(int64(countAllowed(rm, "client", 20)))
			}()
		}
	}
	wg.Wait()

	if got := allowed.Load(); got != 100 {
		t.Errorf("allowed %d of 600 concurrent requests, want 100", got)
	}
}

func TestRedisManager_RefillsAndReportsStatus(t *testing.T) {
	mr := miniredis.RunT(t)
	start := time.Now()
	mr.SetTime(start)
	rm := NewRedisManager(NewConfig(10, 2), mr.Addr(), "", 0)
	defer rm.Close()

	if allowed, remaining, _ := rm.CheckLimit("client", 10); !allowed || remaining != 0 {
		t.Fatalf("got allowed=%v remaining=%d, want true, 0", allowed, remaining)
	}
	if allowed, _, retryAfter := rm.CheckLimit("client", 1); allowed || retryAfter != 500 {
		t.Errorf("got allowed=%v retryAfter=%d, want false, 500", allowed, retryAfter)
	}

	mr.SetTime(start.Add(2 * time.Second))
	for i := 0; i < 2; i++ { // reading the status must not take tokens
		if remaining, _, _, nextMs := rm.GetStatus("client"); remaining != 4 || nextMs != 500 {
			t.Errorf("status shows %d tokens, next in %d ms after refill, want 4, 500", remaining, nextMs)
		}
	}
}

func TestRedisManager_LimitsDuringOutageAndRecovers(t *testing.T) {
	mr := miniredis.RunT(t)
	rm := newTestManager(t, mr.Addr(), 10)
	if got := countAllowed(rm, "client", 5); got != 5 {
		t.Fatalf("allowed %d requests, want 5", got)
	}

	mr.Close()
	if got := countAllowed(rm, "client", 50); got != 10 {
		t.Errorf("allowed %d requests during the outage, want 10", got)
	}
	if !rm.Degraded() {
		t.Error("manager should report that it is degraded")
	}

	if err := mr.Restart(); err != nil {
		t.Fatal(err)
	}
	waitUntilDegraded(t, rm, false)
	if got := countAllowed(rm, "client", 50); got != 5 {
		t.Errorf("allowed %d requests after recovery, want the 5 left in Redis", got)
	}

	// A second outage must not hand out a fresh bucket.
	mr.Close()
	if got := countAllowed(rm, "client", 50); got != 0 {
		t.Errorf("allowed %d requests in a second outage, want 0", got)
	}
}

func TestRedisManager_NoticesOutageWithoutTraffic(t *testing.T) {
	mr := miniredis.RunT(t)
	rm := newTestManager(t, mr.Addr(), 10)

	mr.Close()
	waitUntilDegraded(t, rm, true)

	if err := mr.Restart(); err != nil {
		t.Fatal(err)
	}
	waitUntilDegraded(t, rm, false)
}

func TestRedisManager_StartsWithoutRedis(t *testing.T) {
	mr := miniredis.RunT(t)
	addr := mr.Addr()
	mr.Close()

	rm := newTestManager(t, addr, 10)
	if got := countAllowed(rm, "client", 50); got != 10 {
		t.Errorf("allowed %d requests without Redis, want 10", got)
	}

	if err := mr.Restart(); err != nil {
		t.Fatal(err)
	}
	waitUntilDegraded(t, rm, false)
	rm.CheckLimit("client", 1)
	if !mr.Exists("ratelimit:client") {
		t.Error("manager should use Redis once it is back")
	}
}

func TestRedisManager_ErrorForOneClientDoesNotAffectOthers(t *testing.T) {
	mr := miniredis.RunT(t)
	mr.Set("ratelimit:broken", "not a bucket")
	rm := newTestManager(t, mr.Addr(), 10)

	if got := countAllowed(rm, "broken", 50); got != 10 {
		t.Errorf("allowed %d requests, want 10", got)
	}
	if rm.Degraded() {
		t.Error("an error reply for one key must not disable Redis for everyone")
	}
}

func TestBucketTTL_OutlastsFullRefill(t *testing.T) {
	for _, test := range []struct {
		capacity int32
		rate     float64
		want     time.Duration
	}{
		{100, 1.67, 10 * time.Minute},
		{1000, 1, 1000 * time.Second},
		{100, 1e-300, 10 * 365 * 24 * time.Hour},
	} {
		if got := bucketTTL(NewConfig(test.capacity, test.rate)); got != test.want {
			t.Errorf("capacity %d at %g/s: got TTL %v, want %v", test.capacity, test.rate, got, test.want)
		}
	}
}

// flakyProxy forwards connections to a Redis server and can lose one of them.
type flakyProxy struct {
	net.Listener
	dropNextScript atomic.Bool // close the connection that sends the next script call
}

func newFlakyProxy(t *testing.T, redisAddr string) *flakyProxy {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })

	proxy := &flakyProxy{Listener: listener}
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go proxy.forward(client, redisAddr)
		}
	}()
	return proxy
}

func (p *flakyProxy) forward(client net.Conn, redisAddr string) {
	defer client.Close()
	server, err := net.Dial("tcp", redisAddr)
	if err != nil {
		return
	}
	defer server.Close()
	go io.Copy(client, server)

	buf := make([]byte, 4096)
	for {
		n, err := client.Read(buf)
		if err != nil {
			return
		}
		if bytes.Contains(bytes.ToLower(buf[:n]), []byte("evalsha")) && p.dropNextScript.CompareAndSwap(true, false) {
			return
		}
		if _, err := server.Write(buf[:n]); err != nil {
			return
		}
	}
}

func TestRedisManager_LostConnectionDoesNotLoosenLimit(t *testing.T) {
	mr := miniredis.RunT(t)
	proxy := newFlakyProxy(t, mr.Addr())
	rm := newTestManager(t, proxy.Addr().String(), 10)
	if got := countAllowed(rm, "client", 20); got != 10 {
		t.Fatalf("allowed %d requests, want 10", got)
	}

	proxy.dropNextScript.Store(true)
	if got := countAllowed(rm, "client", 20); got != 0 {
		t.Errorf("allowed %d requests over the limit after losing one connection", got)
	}
	if proxy.dropNextScript.Load() {
		t.Error("the test did not drop a connection")
	}
	if rm.Degraded() {
		t.Error("one lost connection must not disable Redis")
	}
}

func TestRedisManager_RefillsAfterClockIsSetBack(t *testing.T) {
	mr := miniredis.RunT(t)
	start := time.Now()
	mr.SetTime(start)
	rm := NewRedisManager(NewConfig(10, 2), mr.Addr(), "", 0)
	defer rm.Close()
	rm.CheckLimit("client", 10)

	start = start.Add(-time.Hour)
	mr.SetTime(start)
	if allowed, _, _ := rm.CheckLimit("client", 1); allowed {
		t.Error("setting the clock back must not add tokens")
	}

	mr.SetTime(start.Add(2 * time.Second))
	if remaining, _, _, _ := rm.GetStatus("client"); remaining != 4 {
		t.Errorf("got %d tokens 2 seconds later, want 4", remaining)
	}
}
