package main

import (
	"context"
	"time"

	"RPCinGo/pkg/circuitbreaker"
)

const (
	healthWindow     = 2 * time.Second
	cooldown         = 5 * time.Second
	failureThreshold = 0.5
)

func newDemoBreaker() *circuitbreaker.CircuitBreaker {
	return circuitbreaker.New(&circuitbreaker.Config{
		Interval: healthWindow, MinRequests: 10, FailureThreshold: failureThreshold,
		Timeout: cooldown, MaxRequests: 1, SuccessThreshold: 2,
	})
}

// A failed probe enters HALF_OPEN and returns to OPEN in the same call.
// Observe admission as well as completion so neither transition gets lost.
func protectedPing(ctx context.Context, cb *circuitbreaker.CircuitBreaker, ping func() sample) sample {
	before := cb.State()
	during := before
	s := sample{rejected: true}
	_, err := cb.Call(ctx, func() (any, error) {
		during = cb.State()
		s = ping()
		return nil, s.err
	})
	s.err = err
	s.state, s.failureRate = cb.Stats()
	if before != during {
		s.transitions = append(s.transitions, during)
	}
	if during != s.state {
		s.transitions = append(s.transitions, s.state)
	}
	return s
}
