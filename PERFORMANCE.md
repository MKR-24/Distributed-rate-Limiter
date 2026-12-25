# Performance

The load tests check two things at once: how fast the service answers, and whether it
allows more requests than the limit permits. A test fails if it does.

## Results

Measured on 25 December 2026 with a limit of 100 tokens refilled at 1.67/s, for 20 seconds per test.

**One server**

| Test | Clients | Req/s | p50 | p95 | p99 | Allowed | Limit permits |
|---|---|---|---|---|---|---|---|
| Light | 50 | 500 | 0.45 ms | 0.61 ms | 0.74 ms | 6,650 | 6,650 |
| Medium | 50 | 2,000 | 0.39 ms | 0.59 ms | 0.75 ms | 6,650 | 6,650 |
| Heavy | 50 | 3,000 | 0.33 ms | 0.58 ms | 0.77 ms | 6,650 | 6,650 |
| Stress | 50 | 15,000 | 0.32 ms | 0.89 ms | 1.53 ms | 6,650 | 6,650 |
| Hot client | 1 | 15,000 | 0.31 ms | 0.82 ms | 1.38 ms | 133 | 133 |

**Three servers sharing one Redis**

| Test | Clients | Req/s | p50 | p95 | p99 | Allowed | Limit permits |
|---|---|---|---|---|---|---|---|
| Light | 50 | 500 | 0.44 ms | 0.57 ms | 0.66 ms | 6,650 | 6,650 |
| Medium | 50 | 2,000 | 0.38 ms | 0.55 ms | 0.69 ms | 6,650 | 6,650 |
| Heavy | 50 | 3,000 | 0.32 ms | 0.53 ms | 0.68 ms | 6,650 | 6,650 |
| Stress | 50 | 15,000 | 0.45 ms | 1.67 ms | 3.03 ms | 6,650 | 6,650 |
| Hot client | 1 | 15,000 | 0.45 ms | 1.69 ms | 3.34 ms | 133 | 133 |

There were no errors. The raw output is in
[one server](results/benchmark-results-20261225-205218.txt) and
[three servers](results/benchmark-results-20261225-205402.txt).

"Limit permits" is the full bucket of each client plus what is refilled during the test.

## Limits of these results

- **Everything ran on one machine:** a 4-core Linux container (Intel Xeon, 2.1 GHz) hosted the
  load generator, the servers and Redis 7.0, connected over loopback. A real network adds latency.
- **15,000 req/s is the load that was sent, not the maximum.** Higher rates were not tested.
- **Most requests were denied,** because the tests exceed the limit on purpose. A denied request
  reads from Redis but does not write, so a workload of mostly allowed requests costs Redis more.
- **Three servers were not faster than one.** They shared the same cores and the same Redis, so
  this shows that the limit is shared, not that throughput scales.
- **Not tested:** long runs, Redis Cluster, and load on Kubernetes.

The files in `results/` from February and March 2026 come from an earlier load test that used a new
client for every request. No client ever reached its limit, so those files say nothing about
whether the limit holds.

## Running the tests

Start Redis and a server, then:

```bash
make load-test-heavy   # or light, medium, stress, hot
make load-test-all     # saves the output in results/

# Several servers sharing one Redis
./scripts/run.sh -servers localhost:50051,localhost:50052,localhost:50053
```

The servers refill buckets by the Redis clock. If that clock jumps forward during a test, which can
happen under WSL2, clients get a few extra tokens. The load tester watches the clock of its own
machine and reports such a run as inconclusive instead of passed.

The hot-client test is the most demanding check of the limit, because every request competes for
the same bucket.
