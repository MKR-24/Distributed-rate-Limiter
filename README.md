# Distributed Rate Limiter Service

A distributed rate limiter built with Go, gRPC, and Redis. It implements the token bucket algorithm, and several server instances can share one limit through Redis.

## Overview

Each client gets a token bucket in Redis. Checking and updating it is one atomic step, so the limit holds under concurrent requests to any number of instances. If Redis is unavailable, each instance enforces the limit on its own until Redis returns.

## Key Features

- **Token Bucket Algorithm**: Fair rate limiting with burst handling
- **Distributed Architecture**: Redis-backed state sharing across multiple instances
- **Load Tested**: up to 15,000 req/s on one machine, with a check that the limit holds
- **gRPC API**: Efficient binary protocol for low-latency communication
- **Auto-Scaling**: Kubernetes HPA for automatic horizontal scaling
- **Monitoring**: Prometheus metrics and Grafana dashboards
- **Docker Ready**: Complete containerization with Docker Compose
- **Graceful Degradation**: Automatic fallback to in-memory mode if Redis unavailable

## Architecture
```
┌─────────────┐
│   Clients   │
└──────┬──────┘
       │ gRPC
       ▼
┌──────────────────────────────────────┐
│     Rate Limiter Instances (N)       │
│  ┌────────┐ ┌────────┐  ┌────────┐   │
│  │Server 1│ │Server 2│  │Server N│   │
│  └────┬───┘ └────┬───┘  └────┬───┘   │
│       │          │           │       │
└───────┼──────────┼───────────┼──────-┘
        │          │           │
        └──────────┼───────────┘
                   │
            ┌──────▼───────┐
            │  Redis       │
            │  (Shared     │
            │   State)     │
            └──────────────┘
```

## Performance

One server, 20 seconds per test, 50 clients with a limit of 100 tokens refilled at 1.67/s:

| Load | p50 | p95 | p99 | Allowed / permitted |
|---|---|---|---|---|
| 500 req/s | 0.45 ms | 0.61 ms | 0.74 ms | 6,650 / 6,650 |
| 3,000 req/s | 0.33 ms | 0.58 ms | 0.77 ms | 6,650 / 6,650 |
| 15,000 req/s | 0.32 ms | 0.89 ms | 1.53 ms | 6,650 / 6,650 |

The load generator, server and Redis shared one 4-core machine, so these numbers include no network
latency. See [PERFORMANCE.md](PERFORMANCE.md) for all results, including three servers sharing one
Redis, and for what the tests do not cover.

## Quick Start

### Prerequisites

- Go 1.24+
- Docker and Docker Compose
- Redis (for distributed mode)
- Protocol Buffers compiler (only to change the API)

### Installation
```bash
# Clone repository
git clone https://github.com/MKR-24/distributed-rate-limiter.git
cd distributed-rate-limiter

# Install dependencies
go mod download

# Build binaries
make build
```

### Running with Docker Compose
```bash
# Start all services (Redis, Rate Limiter, Prometheus, Grafana)
docker-compose up -d

# View logs
docker-compose logs -f ratelimiter

# Test the service
./bin/client -requests 10

# Access Grafana dashboards
open http://localhost:3000  # admin/admin
```

### Running Locally
```bash
# Start Redis
redis-server

# Run server
./bin/server

# In another terminal, run client
./bin/client -client my-app -requests 100
```

## Project Structure
```
├── cmd/
│   ├── server/              # gRPC server
│   ├── client/              # Test client
│   └── loadtest/            # Load test that checks the limit
├── internal/
│   ├── ratelimiter/         # Token bucket, in-memory and Redis managers, config
│   ├── storage/             # Redis storage
│   └── metrics/             # Prometheus metrics
├── proto/                   # gRPC service definition
├── config/config.yaml       # Application configuration
├── k8s/                     # Kubernetes manifests and guide
├── monitoring/              # Prometheus and Grafana configuration
├── scripts/                 # Load tests and Kubernetes deployment
└── results/                 # Raw load test output
```

## API Documentation

### gRPC Service Definition
```protobuf
service RateLimiter {
  rpc CheckLimit(CheckLimitRequest) returns (CheckLimitResponse);
  rpc GetStatus(GetStatusRequest) returns (GetStatusResponse);
}
```

### CheckLimit

Check if a request should be allowed based on rate limits.

**Request:**
```json
{
  "client_id": "user-123",
  "tokens_requested": 1
}
```

**Response:**
```json
{
  "allowed": true,
  "remaining_tokens": 95,
  "retry_after_ms": 0,
  "message": "Request allowed. 95 tokens remaining."
}
```

`tokens_requested` defaults to 1. A request for more tokens than the bucket can hold fails with
`INVALID_ARGUMENT`, because it could never be allowed.

### GetStatus

Retrieve current rate limit status for a client.

**Request:**
```json
{
  "client_id": "user-123"
}
```

**Response:**
```json
{
  "remaining_tokens": 95,
  "capacity": 100,
  "refill_rate": 1.67,
  "next_refill_ms": 240
}
```

`next_refill_ms` is the time until the next whole token, or 0 if the bucket is full.

## Configuration

Edit `config/config.yaml`:
```yaml
server:
  port: 50051
  host: "0.0.0.0"
  metrics_port: 8080

ratelimiter:
  default_capacity: 100      # Maximum tokens in bucket
  default_refill_rate: 1.67  # Tokens per second (~100/min)

redis:
  enabled: true              # Use distributed mode
  host: "localhost"
  port: 6379
```

The server refuses to start if a key is unknown or a value is invalid. These environment variables
override the file: `REDIS_HOST`, `REDIS_PORT`, `REDIS_ENABLED`, `SERVER_PORT` and `METRICS_PORT`.

## Development

### Running Tests
```bash
# Unit tests
make test

# With coverage
make test-coverage

# Load testing
make load-test-light
make load-test-medium
make load-test-heavy
make load-test-stress
make load-test-hot
```

### Building
```bash
# Build binaries
make build

# Build Docker image
make docker-build

# Generate protobuf code
make proto

# Format code
make fmt
```

## Deployment

### Docker
```bash
# Build and start all services
make docker-up

# View metrics at http://localhost:8080/metrics
# Access Grafana at http://localhost:3000
```

### Kubernetes
```bash
# Deploy to Kubernetes cluster
make k8s-deploy

# Check status
kubectl get all -n ratelimiter

# View logs
kubectl logs -n ratelimiter -l app=ratelimiter

# Access with port forwarding
kubectl port-forward -n ratelimiter svc/ratelimiter-service 50051:50051
```

See the [Kubernetes guide](k8s/Kubernetes.md) for details.

## Monitoring

### Prometheus Metrics

Available at `http://localhost:8080/metrics`:

- `rate_limiter_request_total` - Total requests by outcome
- `rate_limiter_hits_total` - Total rate limit denials
- `rate_limiter_active_clients` - Number of active clients
- `rate_limiter_token_bucket_size` - Distribution of remaining tokens
- `rate_limiter_request_duration_seconds` - Request latency histogram
- `rate_limiter_redis_up` - 1 if limits are shared through Redis, 0 if this instance has fallen back to in-memory limits

### Grafana Dashboards

Pre-configured dashboards showing:
- Requests per second, allowed and denied
- Total rate limit hits
- Active client count
- Average tokens left in the bucket
- Request latency (p50, p95, p99)

## Load Testing
```bash
# Light load: 500 req/s
./scripts/load-tests/light-load.sh

# Medium load: 2,000 req/s
./scripts/load-tests/medium-load.sh

# Heavy load: 3,000 req/s
./scripts/load-tests/heavy-load.sh

# Stress test: 15,000 req/s
./scripts/load-tests/stress-test.sh

# Hot client: 15,000 req/s from a single client
./scripts/load-tests/hot-client.sh

# Run all of them
./scripts/run.sh
```

`run.sh` saves its output to `results/benchmark-results-<timestamp>.txt`. Each test fails if more
requests were allowed than the limit permits.

## How It Works

### Token Bucket Algorithm

Each client gets a bucket with a maximum capacity of tokens. Tokens are consumed with each request and refill at a constant rate.
```
Initial: [**********] 100 tokens
Request: [*********]  99 tokens (1 consumed)
Wait:    [**********] 100 tokens (refilled)
Burst:   [*****]      50 tokens (50 consumed rapidly)
Refill:  [*******]    70 tokens (20 added over time)
```

When tokens reach zero, requests are denied until tokens refill.

### Distributed Coordination

Multiple rate limiter instances share state via Redis:

1. Request arrives at any instance
2. The instance runs a Lua script in Redis, which executes atomically
3. The script refills the bucket for the time elapsed on the Redis clock
4. If enough tokens are available, it takes them and the request is allowed
5. Otherwise the request is denied, with the time to wait before retrying

Because no other request can run between these steps, concurrent requests cannot spend the same
token twice, whichever instance they reach.

Refills depend on the Redis clock. If it jumps forward, buckets refill by the length of the jump, but
never above their capacity.

## Production Considerations

### High Availability

- Deploy multiple rate limiter instances
- Use Redis Cluster for distributed state
- Configure health checks and readiness probes
- Persist Redis data: if Redis restarts empty, every client gets a full bucket again

### Security

- Implement mutual TLS for gRPC connections
- Use network policies in Kubernetes
- Secure Redis with authentication
- Rate limit the rate limiter itself

### Scaling

- Horizontal: Add more rate limiter instances
- Vertical: Increase Redis resources
- Auto-scaling: Use Kubernetes HPA based on CPU/memory
- All instances share one Redis, which eventually limits throughput

## Troubleshooting

**Pods not starting in Kubernetes:**
```bash
kubectl describe pod -n ratelimiter <pod-name>
kubectl logs -n ratelimiter <pod-name>
```

**Redis connection failures:**
- Verify Redis is running: `redis-cli ping`
- Check network connectivity
- Review firewall rules
- Service automatically falls back to in-memory mode, and returns to Redis within seconds of it coming back
- In-memory limits are per instance, so N instances may together allow up to N times the limit until then

**High latency:**
- Check Redis performance
- Monitor CPU/memory usage
- Review network latency
- Consider adding more instances

## Contributing

1. Fork the repository
2. Create a feature branch
3. Make your changes
4. Add tests
5. Submit a pull request


## Acknowledgments

Built using:
- Go programming language
- gRPC and Protocol Buffers
- Redis for distributed state
- Prometheus and Grafana for monitoring
- Docker and Kubernetes for containerization

## Contact

**Author**: MKR-24  
**Repository**: https://github.com/MKR-24/distributed-rate-limiter  
**Issues**: https://github.com/MKR-24/distributed-rate-limiter/issues

---

Built as part of a systems engineering learning project about distributed systems.
