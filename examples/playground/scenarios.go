package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"RPCinGo/pkg/circuitbreaker"
	"RPCinGo/pkg/registry/etcd"
)

var scenarioNames = []string{"baseline", "failover", "breaker", "random", "weighted", "hash"}
var policies = map[string]string{
	"baseline": "round-robin", "failover": "round-robin", "breaker": "round-robin",
	"random": "random", "weighted": "weighted-round-robin", "hash": "consistent-hash",
}

const comparisonCalls = 90
const keyCount = 30

func demoKey(i int) string { return fmt.Sprintf("demo-%02d", i%keyCount+1) }
func isDemoKey(key string) bool {
	for i := range keyCount {
		if key == demoKey(i) {
			return true
		}
	}
	return false
}

func captureScenario(parent context.Context, name string) (experiment, error) {
	x := experiment{Name: name, Algorithm: policies[name], Rate: defaultSettings.Rate}
	if name != "failover" && name != "breaker" {
		x.Rate = 30 // More than the SSE trace history can retain between pushes.
	}
	ctx, cancel := context.WithTimeout(parent, 40*time.Second)
	defer cancel()
	run := time.Now().UnixNano()
	err := runCluster(ctx, run, func(c *cluster) error {
		d := newDemo(c)
		o := defaultSettings
		o.Algorithm = x.Algorithm
		if err := d.configure(o); err != nil {
			return err
		}
		d.events = d.events[:1] // Configuration is scenario metadata, before traffic.
		if name == "weighted" {
			x.Weights = o.Weights[:len(initialNodes)]
		}
		d.options.Rate, d.options.Message = x.Rate, demoMessage
		c.wg.Go(d.pollRegistry)
		return x.run(d)
	})
	return x, errors.Join(err, waitForCleanup(run))
}

// Graceful children deregister immediately. If interrupted after killing B,
// wait for its lease instead of deleting keys or touching another run.
func waitForCleanup(run int64) error {
	cfg := registryConfig(run)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.LeaseTTL+3)*time.Second)
	defer cancel()
	discovery, err := etcd.NewEtcdDiscovery(cfg)
	if err != nil {
		return err
	}
	defer discovery.Close()
	for {
		instances, err := discovery.GetInstances(ctx, service)
		if err != nil {
			return fmt.Errorf("checking capture cleanup: %w", err)
		}
		if len(instances) == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("registrations remain under %s", cfg.KeyPrefix)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Each phase advances only on observed evidence. No HTTP server, user input,
// background traffic loop or sampling of the UI's sliding trace history.
func (x *experiment) run(d *demo) error {
	ticker := time.NewTicker(time.Second / time.Duration(x.Rate))
	defer ticker.Stop()
	phase := "warmup"
	var probe string
	var remapped int
	for {
		select {
		case <-d.c.ctx.Done():
			return fmt.Errorf("%s: %w", phase, context.Cause(d.c.ctx))
		case <-ticker.C:
		}
		d.mu.Lock()
		d.observeNodes(time.Now())
		if x.Name == "hash" {
			switch phase {
			case "warmup":
				d.options.Key = demoKey(len(x.Frames))
			case "waiting":
				d.options.Key = probe
			case "remapping":
				d.options.Key = demoKey(remapped)
			}
		}
		s := d.call()
		err := x.appendFrame(d, s)
		if err == nil {
			switch {
			case x.Name != "hash":
				phase, err = x.advance(d, s, phase)
			case s.err != nil:
				err = s.err
			case phase == "warmup":
				if s.selected != "B" {
					probe = s.trace.Key
				}
				if len(x.Frames) == comparisonCalls {
					if probe == "" {
						err = fmt.Errorf("no surviving hash key")
						break
					}
					phase, err = "waiting", d.apply("kill")
				}
			case phase == "waiting":
				// Probe a surviving key until both Watch and the independent poll omit B.
				if d.canRestart() {
					phase = "remapping"
				}
			case phase == "remapping":
				remapped++
				if remapped == keyCount {
					phase = "done"
				}
			}
		}
		d.mu.Unlock()
		if err != nil || phase == "done" {
			return err
		}
	}
}

func (x *experiment) advance(d *demo, s sample, phase string) (string, error) {
	switch phase {
	case "warmup":
		if s.err != nil || !slices.Equal(s.candidates, initialNodes) || d.down != "" {
			return "", fmt.Errorf("unexpected warmup failure")
		}
		if x.Name == "random" || x.Name == "weighted" {
			if d.calls == comparisonCalls {
				return "done", nil
			}
			return phase, nil
		}
		if d.calls <= 3 {
			for _, previous := range x.Frames[:len(x.Frames)-1] {
				if previous.Call.Node == s.selected {
					return "", fmt.Errorf("duplicate node in first rotation")
				}
			}
		} else if s.selected != x.Frames[len(x.Frames)-4].Call.Node {
			return "", fmt.Errorf("round-robin order changed during warmup")
		}
		if x.Name == "baseline" {
			if d.calls == comparisonCalls {
				return "done", nil
			}
		} else if s.stable {
			if x.Name == "failover" {
				return "killed", d.apply("kill")
			}
			return "injecting", d.apply("inject")
		}
	case "killed":
		if s.err != nil && s.selected == "B" && d.down == "B" {
			return "down", nil
		}
	case "down":
		if d.canRestart() && s.err == nil {
			return "restarting", d.apply("restart")
		}
	case "restarting":
		if s.selected == "B" && s.err == nil && s.stable {
			return "done", nil
		}
	case "injecting":
		if s.state == circuitbreaker.StateOpen && !s.rejected && s.err != nil {
			return "open", nil
		}
	case "open":
		if s.state == circuitbreaker.StateOpen && s.rejected {
			return "cooldown", d.apply("clear")
		}
	case "cooldown":
		if s.state == circuitbreaker.StateHalfOpen && s.err == nil {
			return "probing", nil
		}
	case "probing":
		if s.state == circuitbreaker.StateClosed && s.err == nil {
			return "recovered", nil
		}
	case "recovered":
		if s.stable {
			return "done", nil
		}
	}
	return phase, nil
}
