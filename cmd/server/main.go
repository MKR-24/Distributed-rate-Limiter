package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"google.golang.org/grpc"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/MKR-24/distributed-rate-limiter/proto"
	"github.com/MKR-24/distributed-rate-limiter/internal/metrics"
	"github.com/MKR-24/distributed-rate-limiter/internal/ratelimiter"
)

//RateLimiterService defines the interface for both in-memory and Redis backed rate limiters
type RateLimiterService interface {
	CheckLimit(clientID string, tokensRequested int32) (bool, int32, int64)
	GetStatus(clientID string) (int32, int32, float64, int64)
	GetClientCount() int
	Close() error
}

// server is used to implement the RateLimiter grpc Service
type server struct {
	pb.UnimplementedRateLimiterServer
	limiter RateLimiterService
	capacity int32
}

func (s *server) CheckLimit(ctx context.Context, req *pb.CheckLimitRequest) (*pb.CheckLimitResponse, error) {
	start := time.Now()
	defer func() {
		duration := time.Since(start).Seconds()
		metrics.RequestDuration.WithLabelValues("CheckLimit").Observe(duration)
	}()

	// Validate request
	if req.ClientId == "" {
		return nil, status.Error(codes.InvalidArgument, "ClientId is required")
	}

	tokensRequested := req.TokensRequested
	if tokensRequested <= 0 {
		tokensRequested = 1 // Default to 1 token if not specified
	}

	// A bucket never holds more than its capacity, so retrying could not help
	if tokensRequested > s.capacity {
		return nil, status.Errorf(codes.InvalidArgument, "tokens_requested %d exceeds the bucket capacity of %d", tokensRequested, s.capacity)
	}

	// Check rate limit
	allowed, remaining, retryAfterMs := s.limiter.CheckLimit(req.ClientId, tokensRequested)

	//Record metrics
	if !allowed {
		metrics.RateLimitHitsTotal.Inc()
	}

	metrics.RequestTotal.WithLabelValues(fmt.Sprintf("%t", allowed)).Inc()
	metrics.TokenBucketSize.Observe(float64(remaining))
	
	response := &pb.CheckLimitResponse{
		Allowed:      allowed,
		RemainingTokens: remaining,
		RetryAfterMs: retryAfterMs,
	}

	if allowed{
		response.Message = fmt.Sprintf("Request allowed. %d tokens remaining.", remaining)
	} else {
		response.Message = fmt.Sprintf("Rate limit exceeded. Try again in %d ms.", retryAfterMs)
	}
	log.Printf("[CheckLimit] client=%s, tokens=%d, allowed=%v, remaining=%d",
		req.ClientId, tokensRequested, allowed, remaining)

	return response, nil
}

func (s *server) GetStatus(ctx context.Context, req *pb.GetStatusRequest) (*pb.GetStatusResponse, error) {
	start := time.Now()
	defer func() {
		duration := time.Since(start).Seconds()
		metrics.RequestDuration.WithLabelValues("GetStatus").Observe(duration)
	}()
	
	if req.ClientId == "" {
		return nil, status.Error(codes.InvalidArgument, "ClientId is required")
	}
	remaining, capacity, refillRate, nextRefillMs := s.limiter.GetStatus(req.ClientId)

	response := &pb.GetStatusResponse{
		RemainingTokens: remaining,
		Capacity:        capacity,
		RefillRate:      refillRate,
		NextRefillMs:    nextRefillMs,
	}

	log.Printf("Status for ClientID %s: Remaining=%d, Capacity=%d, RefillRate=%.2f", req.ClientId, remaining, capacity, refillRate)
	return response, nil
}

func main() {
	// Load configuration
	config, err := ratelimiter.LoadConfig("config/config.yaml")
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}
	//Create Rate Limiter Manager
	rlConfig := ratelimiter.NewConfig(
		config.RateLimiter.DefaultCapacity,
		config.RateLimiter.DefaultRefillRate,
	)
	var limiter RateLimiterService
	var redisManager *ratelimiter.RedisManager

	if config.Redis.Enabled {
		redisAddr := fmt.Sprintf("%s:%d", config.Redis.Host, config.Redis.Port)
		redisManager = ratelimiter.NewRedisManager(rlConfig, redisAddr, "", 0)
		limiter = redisManager
	} else {
		log.Printf("Using in-memory rate limiter")
		limiter = ratelimiter.NewManager(rlConfig)
	}
	defer limiter.Close()

	// Start Prometheus metrics server
	go func() {
		http.Handle("/metrics", promhttp.Handler())
		http.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
			// Stay healthy without Redis: restarting the instance would not help,
			// and it still enforces in-memory limits.
			w.WriteHeader(http.StatusOK)
			if redisManager != nil && redisManager.Degraded() {
				w.Write([]byte("OK (degraded: Redis unavailable, using in-memory limits)"))
				return
			}
			w.Write([]byte("OK"))
		})
		metricsAddr := fmt.Sprintf(":%d", config.Server.MetricsPort)
		log.Printf("Starting metrics server on %s", metricsAddr)
		log.Printf("  -Metrics Endpoint: http://localhost%s/metrics", metricsAddr)
		log.Printf("  -Health Endpoint: http://localhost%s/health", metricsAddr)
		if err := http.ListenAndServe(metricsAddr, nil); err != nil {
			log.Fatalf("Failed to start metrics server: %v", err)
		}
	}()

	//Update active clients gauge every minute
	go func() {
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			clientCount := limiter.GetClientCount()
			metrics.ActiveClients.Set(float64(clientCount))
		}
	}()

	// Set up gRPC server
	grpcServer := grpc.NewServer()
	pb.RegisterRateLimiterServer(grpcServer, &server{limiter: limiter, capacity: rlConfig.Capacity})
	// Enable reflection for debugging with grpcurl
	reflection.Register(grpcServer)

	// Listen on specified host and port
	address := fmt.Sprintf("%s:%d", config.Server.Host, config.Server.Port)
	listener, err := net.Listen("tcp", address)
	if err != nil {
		log.Fatalf("Failed to listen on %s: %v", address, err)
	}

	go func(){
		sigChan := make(chan os.Signal, 1)
		signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
		<-sigChan
		log.Println("Shutting down server...")
		grpcServer.GracefulStop()
	}()

	log.Printf("Starting gRPC server on %s", address)
	log.Printf("Rate Limiter Config - Capacity: %d, Refill Rate: %.2f tokens/sec", rlConfig.Capacity, rlConfig.RefillRate)

	if err := grpcServer.Serve(listener); err != nil {
		log.Fatalf("Failed to serve gRPC server: %v", err)
	}

}