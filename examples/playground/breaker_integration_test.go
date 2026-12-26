//go:build integration

package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"RPCinGo/pkg/circuitbreaker"
)

func TestBreakerRecovery(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	err := runCluster(ctx, time.Now().UnixNano(), func(c *cluster) error {
		d := newDemo(c)
		stream := d.traffic()
		next := func() sample {
			t.Helper()
			s, ok := <-stream
			if !ok {
				t.Fatalf("traffic stopped: %v", context.Cause(c.ctx))
			}
			if !slices.Equal(s.registered, initialNodes) || !slices.Equal(s.candidates, initialNodes) {
				t.Fatalf("unexpected membership change: %+v", s)
			}
			return s
		}
		s := next()
		if d.command("inject") == nil {
			t.Fatal("injected during warmup")
		}
		for !s.stable {
			s = next()
		}
		started := time.Now()
		if err := d.command("inject"); err != nil {
			return err
		}
		if d.command("kill") == nil {
			t.Fatal("killed B during fault injection")
		}

		failed := make(map[string]int)
		for s.state == circuitbreaker.StateClosed {
			s = next()
			if time.Since(started) > 4*time.Second {
				t.Fatalf("breaker did not open within 4s: %+v", s)
			}
			if s.rejected || s.err == nil || !strings.Contains(s.err.Error(), "injected error from node "+s.selected) {
				t.Fatalf("expected remote error: %+v", s)
			}
			failed[s.selected]++
		}
		if len(failed) != 3 || s.failureRate < 0.5 || !slices.Equal(s.transitions, []circuitbreaker.State{circuitbreaker.StateOpen}) {
			t.Fatalf("opening: failures=%v sample=%+v", failed, s)
		}
		t.Logf("OPEN after %v, server errors=%v", time.Since(started), failed)

		// No calls may reach Pick during either cooldown, even after clear.
		probe := func(open sample) sample {
			t.Helper()
			rejected := 0
			for {
				s := next()
				if !s.rejected {
					if rejected == 0 || s.picks != open.picks+1 {
						t.Fatalf("invalid probe: rejected=%d, sample=%+v", rejected, s)
					}
					t.Logf("cooldown: %d local rejections, picks held at %d, etcd=%s", rejected, open.picks, s.registered)
					return s
				}
				if !errors.Is(s.err, circuitbreaker.ErrCircuitOpen) || s.state != circuitbreaker.StateOpen || s.picks != open.picks || s.selected != "" || len(s.transitions) != 0 {
					t.Fatalf("expected local rejection with no selection: %+v", s)
				}
				rejected++
			}
		}
		s = probe(s)
		if s.err == nil || !strings.Contains(s.err.Error(), "injected error from node "+s.selected) || !slices.Equal(s.transitions, []circuitbreaker.State{circuitbreaker.StateHalfOpen, circuitbreaker.StateOpen}) {
			t.Fatalf("failed probe: %+v", s)
		}
		if err := d.command("clear"); err != nil {
			return err
		}
		s = probe(s)
		if s.err != nil || !slices.Equal(s.transitions, []circuitbreaker.State{circuitbreaker.StateHalfOpen}) {
			t.Fatalf("first successful probe: %+v", s)
		}
		s = next()
		if s.err != nil || s.failureRate != 0 || !slices.Equal(s.transitions, []circuitbreaker.State{circuitbreaker.StateClosed}) {
			t.Fatalf("second successful probe: %+v", s)
		}
		for range 3 {
			s = next()
			if s.err != nil || s.state != circuitbreaker.StateClosed {
				t.Fatalf("after recovery: %+v", s)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
