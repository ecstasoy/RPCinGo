//go:build integration

package main

import (
	"context"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"RPCinGo/pkg/registry/etcd"
)

// startNode re-execs the current binary, which is the test binary here.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == "-node" || os.Args[1] == "-capture") {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestClusterRestart(t *testing.T) {
	for range 2 {
		run := time.Now().UnixNano()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		err := runCluster(ctx, run, nil)
		cancel()
		if err != nil {
			t.Fatal(err)
		}

		discovery, err := etcd.NewEtcdDiscovery(registryConfig(run))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel = context.WithTimeout(t.Context(), 2*time.Second)
		instances, err := discovery.GetInstances(ctx, service)
		cancel()
		discovery.Close()
		if err != nil || len(instances) != 0 {
			t.Fatalf("after shutdown: instances=%v, err=%v", instances, err)
		}
	}
}

func TestBusyPort(t *testing.T) {
	listener, err := net.Listen("tcp", nodes["B"])
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := runCluster(t.Context(), time.Now().UnixNano(), nil); err == nil {
		t.Fatal("cluster started despite occupied port B")
	}
}

// Keep the same client, Watch and traffic loop across all three crashes.
func TestFailover(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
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
			return s
		}
		// Check the first full window starting at the change, not a later
		// hand-picked window that could hide routing or connection errors.
		var restarted time.Time
		verify := func(first sample, want string) sample {
			t.Helper()
			counts := make(map[string]int)
			s := first
			for i := 0; i < 20*len(want); i++ {
				if i > 0 {
					s = next()
				}
				if strings.Join(s.candidates, "") != want || s.err != nil {
					t.Fatalf("expected %s, call %d: %+v", want, i+1, s)
				}
				if s.selected == "B" && counts["B"] == 0 && !restarted.IsZero() {
					t.Logf("first successful B response after %v", time.Since(restarted))
				}
				counts[s.selected]++
			}
			for _, name := range want {
				if counts[string(name)] != 20 {
					t.Fatalf("expected 20 each for %s, got %v", want, counts)
				}
			}
			t.Logf("%s: %v", want, counts)
			return s
		}
		last := verify(next(), "ABC")
		for round := 1; round <= 3; round++ {
			if err := d.command("kill"); err != nil {
				return err
			}
			killed := time.Now()
			if d.command("inject") == nil {
				t.Fatal("enabled server errors while B was down")
			}
			if d.command("kill") != nil {
				t.Fatal("duplicate stop was not idempotent")
			}
			if d.command("restart") == nil {
				t.Fatal("restarted before lease expiry")
			}
			failures := 0
			s := next()
			for !slices.Equal(s.candidates, membership{"A", "C"}) {
				if time.Since(killed) > 15*time.Second {
					t.Fatalf("B not removed: %+v", s)
				}
				if s.err != nil {
					if s.selected != "B" {
						t.Fatalf("healthy node failed: %+v", s)
					}
					failures++
				}
				s = next()
			}
			if failures == 0 || time.Since(killed) > 15*time.Second {
				t.Fatalf("unexpected transition: failed=%d elapsed=%v", failures, time.Since(killed))
			}
			t.Logf("round %d: B removed from picks after %v, failed calls to B=%d", round, time.Since(killed), failures)
			last = verify(s, "AC")
			restarted = time.Now()
			if err := d.command("restart"); err != nil {
				return err
			}
			if d.command("restart") != nil {
				t.Fatal("duplicate restart was not idempotent")
			}
			s = next()
			for !slices.Equal(s.candidates, initialNodes) {
				if !slices.Equal(s.candidates, membership{"A", "C"}) || s.err != nil || time.Since(restarted) > 10*time.Second {
					t.Fatalf("waiting for B: %+v", s)
				}
				s = next()
			}
			t.Logf("B back in picks after %v", time.Since(restarted))
			last = verify(s, "ABC")
			for !last.stable && time.Since(restarted) < 10*time.Second {
				last = next()
				if last.err != nil {
					t.Fatalf("unexpected error after rejoin: %v", last.err)
				}
			}
			if !last.stable || time.Since(restarted) > 10*time.Second {
				t.Fatalf("recovery failed: %+v", last)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSharedTraffic(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	err := runCluster(ctx, time.Now().UnixNano(), func(c *cluster) error {
		d := newDemo(c)
		stream := d.traffic()
		c.wg.Go(func() {
			for range stream {
			}
		})
		h := d.handler()
		srv := httptest.NewServer(h)
		defer srv.Close()
		srv.Client().Timeout = 10 * time.Second
		first, closeFirst := subscribe(t, srv)
		defer closeFirst()
		second, closeSecond := subscribe(t, srv)
		defer closeSecond()
		if !first().Running || !second().Running {
			t.Fatal("missing live streams")
		}
		for range 3 {
			post(t, h, "/api/traffic", `{"running":true}`, 202)
		}
		// Both streams stay open through the entire window.
		for range 7 {
			first()
		}
		live := d.snapshot()
		if live.Traffic.Success < 50 || live.Traffic.Success > 61 || live.Traffic.Failed != 0 {
			t.Fatalf("expected one 20 Hz loop, got %+v", live.Traffic)
		}
		paused := post(t, h, "/api/traffic", `{"running":false}`, 202)
		for {
			s := second()
			if s.Seq <= paused.Seq {
				continue
			}
			if s.Running || !s.PickAt.Equal(paused.PickAt) {
				t.Fatal("picks continued after pause")
			}
			if s.Timestamp.Sub(paused.Timestamp) >= window {
				if s.Traffic != (trafficState{}) || s.Nodes[1].Share != nil {
					t.Fatalf("stale traffic: %+v", s.Traffic)
				}
				break
			}
		}
		resumed := post(t, h, "/api/traffic", `{"running":true}`, 202)
		for {
			s := first()
			if s.Timestamp.Sub(resumed.Timestamp) < 200*time.Millisecond {
				continue
			}
			if !s.Running || s.Traffic.Success == 0 || float64(s.Traffic.Success) > s.Timestamp.Sub(resumed.Timestamp).Seconds()*20+2 {
				t.Fatalf("unexpected resume: %+v", s.Traffic)
			}
			break
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestLab(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	if err := runCluster(ctx, time.Now().UnixNano(), func(c *cluster) error {
		d := newDemo(c)
		h := d.handler()
		post(t, h, "/api/traffic", `{"running":false}`, 202)
		o := defaultSettings
		o.Algorithm = "consistent-hash"
		o.Message = "你好"
		o.Rate = 10
		if err := d.configure(o); err != nil {
			return err
		}
		var node string
		for i := range 4 {
			v := post(t, h, "/api/once", `{"send":true}`, 202)
			tr := v.Traces[i]
			if tr.Reply == nil || tr.Reply.Echo != o.Message || tr.RequestID == 0 || tr.RequestID != tr.ResponseID || tr.Key != o.Key || len(tr.Candidates) != 3 || i > 0 && tr.Node != node {
				t.Fatalf("bad trace %+v", tr)
			}
			node = tr.Node
		}
		// Force the same endpoint to time out and then recover on the same client.
		o.Target = node
		o.Scenario = "timeout"
		if err := d.configure(o); err != nil {
			return err
		}
		d.fault = true
		failed := d.call()
		if failed.err == nil || failed.trace.RequestID == 0 || failed.trace.ResponseID != 0 {
			t.Fatalf("expected timeout after send: %+v", failed)
		}
		d.fault = false
		recovered := d.call()
		if recovered.err != nil || recovered.selected != node {
			t.Fatalf("failed to recover: %+v", recovered)
		}
		o.Algorithm = "round-robin"
		if err := d.configure(o); err != nil {
			return err
		}
		post(t, h, "/api/traffic", `{"running":true}`, 202)
		stream := d.traffic()
		wait := func(ready func(snapshot) bool) {
			for range stream {
				if ready(d.snapshot()) {
					return
				}
			}
			t.Fatal("cluster did not converge")
		}
		healthy := func(v snapshot) bool { return v.CanInject }
		for _, n := range []int{4, 5, 4, 3, 2, 1, 2} {
			wait(healthy)
			v := post(t, h, "/api/scale", fmt.Sprintf(`{"count":%d}`, n), 202)
			if len(v.Nodes) != n {
				t.Fatalf("membership %+v", v.Nodes)
			}
		}
		wait(healthy)
		post(t, h, "/api/nodes/A", `{"running":false}`, 202)
		wait(func(v snapshot) bool { return v.CanRestart })
		post(t, h, "/api/nodes/A", `{"running":true}`, 202)
		wait(healthy)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// This intentionally starts 100 separate binaries. Keep the large run opt-in.
func TestHundredNodes(t *testing.T) {
	if os.Getenv("PLAYGROUND_LARGE") != "1" {
		t.Skip("set PLAYGROUND_LARGE=1 to run 100 processes")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	defer cancel()
	err := runCluster(ctx, time.Now().UnixNano(), func(c *cluster) error {
		d := newDemo(c)
		h := d.handler()
		stream := d.traffic()
		wait := func(n int) {
			for range stream {
				v := d.snapshot()
				if len(v.Nodes) == n && v.CanInject {
					return
				}
			}
			t.Fatalf("did not converge on %d nodes", n)
		}
		wait(3)
		post(t, h, "/api/scale", `{"count":100}`, 202)
		wait(100)
		seen := map[string]bool{}
		for range maxNodes {
			s, ok := <-stream
			if !ok || s.err != nil || seen[s.selected] {
				t.Fatalf("incomplete rotation at %d: %v", len(seen), s.err)
			}
			seen[s.selected] = true
		}
		t.Logf("%d distinct nodes returned Ping in one rotation", len(seen))
		post(t, h, "/api/nodes/CV", `{"running":false}`, 202)
		for range stream {
			if d.snapshot().CanRestart {
				break
			}
		}
		post(t, h, "/api/nodes/CV", `{"running":true}`, 202)
		wait(100)
		post(t, h, "/api/scale", `{"count":1}`, 202)
		wait(1)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
