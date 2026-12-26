// Kunhua Huang 2026

//go:build !js || !wasm

// The network adapters pull in Jaeger and its Unix socket dependencies.
// Browser callers use the transport-independent Call method.
package circuitbreaker

import (
	"context"
	"fmt"

	"RPCinGo/pkg/interceptor"
	"RPCinGo/pkg/protocol"
)

// CallResponse is a typed helper around Call for RPC response functions.
func (cb *CircuitBreaker) CallResponse(ctx context.Context, fn func() (*protocol.Response, error)) (*protocol.Response, error) {
	v, err := cb.Call(ctx, func() (interface{}, error) {
		return fn()
	})
	if err != nil {
		return nil, err
	}
	resp, ok := v.(*protocol.Response)
	if !ok {
		return nil, fmt.Errorf("unexpected type %T", v)
	}
	return resp, nil
}

// CircuitBreakerInterceptor returns an interceptor that applies circuit breaker logic to the server-side invocations.
func CircuitBreakerInterceptor(cb *CircuitBreaker) interceptor.Interceptor {
	return func(ctx context.Context, req *protocol.Request, invoker interceptor.Invoker) (any, error) {
		return cb.Call(ctx, func() (any, error) {
			return invoker(ctx, req)
		})
	}
}
