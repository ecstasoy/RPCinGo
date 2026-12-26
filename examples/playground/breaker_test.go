package main

import (
	"errors"
	"testing"

	"RPCinGo/pkg/circuitbreaker"
)

func TestProtectedPing(t *testing.T) {
	cb := newDemoBreaker()
	ok := protectedPing(t.Context(), cb, func() sample { return sample{selected: "A"} })
	if ok.err != nil || ok.rejected || ok.selected != "A" || ok.state != circuitbreaker.StateClosed {
		t.Fatalf("successful call: %+v", ok)
	}

	// The client can map an RPC error to this same sentinel. Only the
	// absence of an admitted call proves that the rejection was local.
	for i := 1; i <= 9; i++ {
		s := protectedPing(t.Context(), cb, func() sample {
			return sample{selected: "B", err: circuitbreaker.ErrCircuitOpen}
		})
		if !errors.Is(s.err, circuitbreaker.ErrCircuitOpen) || s.rejected || s.selected != "B" {
			t.Fatalf("remote error: %+v", s)
		}
		if (s.state == circuitbreaker.StateOpen) != (i == 9) {
			t.Fatalf("after %d failures: %+v", i, s)
		}
	}
	blocked := protectedPing(t.Context(), cb, func() sample {
		t.Fatal("breaker admitted a call during cooldown")
		return sample{}
	})
	if !blocked.rejected || !errors.Is(blocked.err, circuitbreaker.ErrCircuitOpen) || blocked.failureRate != 0.9 {
		t.Fatalf("local rejection: %+v", blocked)
	}
}
