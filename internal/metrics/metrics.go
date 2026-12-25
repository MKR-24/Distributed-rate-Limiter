package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	//RequestCount counts the total number of requests received by the rate limiter
	RequestTotal = promauto.NewCounterVec(
	prometheus.CounterOpts{
		Name: "rate_limiter_request_total",
		Help: "Total number of requests received by the rate limiter",
	},
	[]string{"allowed"},
	)

	//RateLimit Hits
	RateLimitHitsTotal = promauto.NewCounter(
	prometheus.CounterOpts{
		Name: "rate_limiter_hits_total",
		Help: "Total number of requests that were rate limited",
	},
	)
	//Active clients gauge
	ActiveClients = promauto.NewGauge(
	prometheus.GaugeOpts{
		Name: "rate_limiter_active_clients",
		Help: "Current number of active clients being tracked by the rate limiter",
	},
	)

	//Token bucket metrics
	TokenBucketSize = promauto.NewHistogram(
	prometheus.HistogramOpts{
		Name: "rate_limiter_token_bucket_size",
		Help: "Distribution of the token bucket sizes for each client",
		Buckets: []float64{0,10,25,50,75,100},
	},
	)

	//Request duration histogram
	RequestDuration = promauto.NewHistogramVec(
	prometheus.HistogramOpts{
		Name: "rate_limiter_request_duration_seconds",
		Help: "Duration of request processing in seconds",
		// Most requests take well under 5 ms, the smallest of the default buckets.
		Buckets: []float64{.00005, .0001, .00025, .0005, .001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5},
	},
	[]string{"method"},
	)
	// Whether limits are currently shared through Redis
	RedisUp = promauto.NewGauge(
	prometheus.GaugeOpts{
		Name: "rate_limiter_redis_up",
		Help: "1 if limits are enforced through Redis, 0 if this instance is using in-memory limits because Redis is unavailable",
	},
	)

	// Redis operations
	RedisOperationsTotal = promauto.NewCounterVec(
	prometheus.CounterOpts{
		Name: "rate_limiter_redis_operations_total",
		Help: "Total number of Redis operations performed by the rate limiter",
	},
	[]string{"operation", "status"},
	)
)