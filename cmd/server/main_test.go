package main

import (
	"context"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/MKR-24/distributed-rate-limiter/internal/ratelimiter"
	pb "github.com/MKR-24/distributed-rate-limiter/proto"
)

func TestCheckLimit_RejectsRequestsLargerThanTheBucket(t *testing.T) {
	limiter := ratelimiter.NewManager(ratelimiter.NewConfig(10, 1))
	defer limiter.Close()
	s := &server{limiter: limiter, capacity: 10}

	_, err := s.CheckLimit(context.Background(), &pb.CheckLimitRequest{ClientId: "client", TokensRequested: 11})
	if status.Code(err) != codes.InvalidArgument {
		t.Errorf("got %v, want InvalidArgument", err)
	}

	resp, err := s.CheckLimit(context.Background(), &pb.CheckLimitRequest{ClientId: "client", TokensRequested: 10})
	if err != nil || !resp.Allowed {
		t.Errorf("a request for the whole bucket should be allowed, got %v, %v", resp, err)
	}
}
