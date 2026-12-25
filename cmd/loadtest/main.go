// Command loadtest sends CheckLimit requests at a fixed rate and checks that the
// servers did not allow more requests than the limit permits.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pb "github.com/MKR-24/distributed-rate-limiter/proto"
)

type result struct {
	allowed, denied, errors int
	firstError              error
	latencies               []time.Duration
}

func main() {
	servers := flag.String("servers", "localhost:50051", "Comma-separated server addresses, used in turn")
	rps := flag.Int("rps", 500, "Requests per second to send")
	concurrency := flag.Int("concurrency", 25, "Maximum number of requests in flight")
	clients := flag.Int("clients", 50, "Number of client IDs to spread the requests over")
	duration := flag.Duration("duration", 20*time.Second, "How long to send requests")
	flag.Parse()
	if *rps < 1 || *concurrency < 1 || *clients < 1 || *duration <= 0 {
		log.Fatal("rps, concurrency, clients and duration must be positive")
	}

	var stubs []pb.RateLimiterClient
	for _, address := range strings.Split(*servers, ",") {
		conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			log.Fatalf("Invalid server address %q: %v", address, err)
		}
		defer conn.Close()
		stubs = append(stubs, pb.NewRateLimiterClient(conn))
	}

	// New client IDs for every run, so that each one starts with a full bucket.
	runID := time.Now().UnixNano()
	clientID := func(i int) string { return fmt.Sprintf("loadtest-%d-%d", runID, i%*clients) }

	var status *pb.GetStatusResponse
	for _, stub := range stubs { // also connects to every server before the clock starts
		var err error
		if status, err = stub.GetStatus(context.Background(), &pb.GetStatusRequest{ClientId: clientID(0)}); err != nil {
			log.Fatalf("Failed to reach a server: %v", err)
		}
	}

	total := int(float64(*rps) * duration.Seconds())
	results := make([]result, *concurrency)
	stopWatching := watchClock()
	var next atomic.Int64
	var wg sync.WaitGroup
	start := time.Now()
	for w := range results {
		wg.Add(1)
		go func(r *result) {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= total {
					return
				}
				time.Sleep(time.Until(start.Add(time.Duration(float64(i) / float64(*rps) * float64(time.Second)))))

				// Move to the next server once per round of clients, so that every
				// client reaches every server.
				stub := stubs[(i + i / *clients)%len(stubs)]
				sent := time.Now()
				resp, err := stub.CheckLimit(context.Background(), &pb.CheckLimitRequest{ClientId: clientID(i), TokensRequested: 1})
				r.latencies = append(r.latencies, time.Since(sent))
				switch {
				case err != nil:
					r.errors++
					r.firstError = err
				case resp.Allowed:
					r.allowed++
				default:
					r.denied++
				}
			}
		}(&results[w])
	}
	wg.Wait()
	elapsed := time.Since(start)
	clockJump := stopWatching()

	var sum result
	for _, r := range results {
		sum.allowed += r.allowed
		sum.denied += r.denied
		sum.errors += r.errors
		if r.firstError != nil {
			sum.firstError = r.firstError
		}
		sum.latencies = append(sum.latencies, r.latencies...)
	}
	slices.Sort(sum.latencies)
	percentile := func(p float64) time.Duration {
		return sum.latencies[int(p*float64(len(sum.latencies)-1))].Round(10 * time.Microsecond)
	}

	// Each client can use its full bucket plus what is refilled during the run.
	limitAfter := func(elapsed time.Duration) int {
		return *clients * int(math.Floor(float64(status.Capacity)+status.RefillRate*elapsed.Seconds()))
	}
	limit := limitAfter(elapsed)

	fmt.Printf("Servers:      %d\n", len(stubs))
	fmt.Printf("Load:         %d requests, %d clients, %d concurrent, target %d req/s\n", total, *clients, *concurrency, *rps)
	fmt.Printf("Achieved:     %.0f req/s over %.1f s\n", float64(total)/elapsed.Seconds(), elapsed.Seconds())
	fmt.Printf("Latency:      p50 %v, p95 %v, p99 %v, max %v\n", percentile(0.5), percentile(0.95), percentile(0.99), percentile(1))
	fmt.Printf("Allowed:      %d (limit permits at most %d)\n", sum.allowed, limit)
	fmt.Printf("Denied:       %d\n", sum.denied)
	fmt.Printf("Errors:       %d\n", sum.errors)

	if clockJump > 0 {
		fmt.Printf("Clock:        this machine's clock jumped forward by %v during the test\n", clockJump.Round(time.Millisecond))
	}

	if sum.errors > 0 {
		fmt.Printf("FAIL: some requests failed, for example: %v\n", sum.firstError)
	}
	verdict, ok := judge(total, sum.allowed, limit, limitAfter(elapsed+clockJump))
	fmt.Println(verdict)
	if !ok || sum.errors > 0 {
		os.Exit(1)
	}
}

// judge compares the allowed requests with the limit. limitWithJump also counts the
// refill for any forward jump of the clock, because the servers refill by the Redis
// clock. An excess that a jump could explain is not a pass: it needs another run.
func judge(total, allowed, limit, limitWithJump int) (verdict string, ok bool) {
	switch {
	case allowed > limitWithJump:
		return fmt.Sprintf("FAIL: %d requests over the limit were allowed", allowed-limitWithJump), false
	case allowed > limit:
		return fmt.Sprintf("INCONCLUSIVE: %d requests over the limit were allowed, which the clock jump could explain "+
			"if Redis uses this machine's clock. Run the test again.", allowed-limit), false
	case total <= limit:
		return "NOTE: too few requests to reach the limit, so this run did not test it", true
	default:
		return "PASS: the limit held", true
	}
}

// watchClock watches for forward jumps of the wall clock, which the monotonic clock
// that measures the test does not see. The returned function stops it and returns the
// total length of the jumps.
func watchClock() (stop func() time.Duration) {
	start := time.Now()
	offset := func() time.Duration { // of the wall clock from the monotonic clock
		now := time.Now()
		return now.Round(0).Sub(start.Round(0)) - now.Sub(start)
	}

	done := make(chan struct{})
	total := make(chan time.Duration)
	go func() {
		var jumps jumpCounter
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				jumps.add(offset())
			case <-done:
				jumps.add(offset())
				total <- jumps.forward
				return
			}
		}
	}()
	return func() time.Duration {
		close(done)
		return <-total
	}
}

// jumpCounter adds up the forward changes of a clock offset. Backward changes do not
// cancel them, because a bucket has already been refilled by then.
type jumpCounter struct {
	last, forward time.Duration
}

func (c *jumpCounter) add(offset time.Duration) {
	const noise = time.Millisecond
	if change := offset - c.last; change > noise {
		c.forward += change
		c.last = offset
	} else if change < -noise {
		c.last = offset
	}
}
