package main

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"
	"time"

	"RPCinGo/pkg/circuitbreaker"
	"RPCinGo/pkg/loadbalancer"
	"RPCinGo/pkg/registry"
)

// The single traffic loop owns the picker. Pick runs synchronously inside Call,
// before dialing, so failed connections still have a recorded destination.
type recordingBalancer struct {
	ports portRange
	loadbalancer.LoadBalancer
	selected, weights string
	ring              []ringPoint
	candidates, order membership
	picks             uint64
	pickedAt          time.Time
}

func (p *recordingBalancer) Pick(ctx context.Context, instances []*registry.ServiceInstance) (*registry.ServiceInstance, error) {
	return p.PickWithOptions(ctx, instances, nil)
}

type sample struct {
	registered, candidates membership
	selected               string
	picks                  uint64
	state                  circuitbreaker.State
	transitions            []circuitbreaker.State
	failureRate            float64
	rejected, stable       bool
	err                    error
	trace                  *callTrace
}

// Poll etcd separately so a slow registry read cannot stall the RPC stream.
func (d *demo) pollRegistry() {
	c := d.c
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
		}
		ctx, cancel := context.WithTimeout(c.ctx, 750*time.Millisecond)
		instances, err := c.discovery.GetInstances(ctx, service)
		cancel()
		if c.ctx.Err() != nil {
			return
		}
		observed := time.Now()
		names := c.ports.nodeNames(instances)
		if err != nil {
			names = nil
		}
		d.mu.Lock()
		d.registryAt = observed
		if !slices.Equal(names, d.last.registered) || (names == nil) != (d.last.registered == nil) {
			// An observation can wait behind a call. Timestamp its application
			// in event order and retain the actual poll time in registryAt.
			d.record(time.Now(), "registry", names.String())
			d.last.registered = names
			d.last.stable = false
			d.healthySince = time.Time{}
		}
		d.mu.Unlock()
	}
}

func (d *demo) tick(at time.Time) (sample, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.observeNodes(time.Now())
	if !d.running || at.Before(d.started) {
		return sample{}, false
	}
	return d.call(), true
}

func (d *demo) traffic() <-chan sample {
	c := d.c
	out := make(chan sample)
	d.mu.Lock()
	ticker := time.NewTicker(time.Second / time.Duration(d.options.Rate))
	d.ticker = ticker
	d.mu.Unlock()
	c.wg.Go(d.pollRegistry)
	c.wg.Go(func() {
		defer close(out)

		defer ticker.Stop()
		for {
			select {
			case <-c.ctx.Done():
				return
			case at := <-ticker.C:
				if s, ok := d.tick(at); ok {
					select {
					case out <- s:
					case <-c.ctx.Done():
						return
					}
				}
			}
		}
	})
	return out
}

func interactive(c *cluster) error {
	d := newDemo(c)
	if err := d.serveHTTP(); err != nil {
		return err
	}
	go func() {
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			if c.ctx.Err() != nil {
				return
			}
			if err := d.command(strings.TrimSpace(scanner.Text())); err != nil {
				log.Print(err)
			}
		}
	}()
	log.Print("traffic started (20 calls/s target). start / pause, kill / restart B, inject / clear server errors, Ctrl+C to stop")
	stream := d.traffic()
	report := time.NewTicker(window)
	defer report.Stop()
	reported := false
	for {
		select {
		case s, ok := <-stream:
			if !ok {
				return context.Cause(c.ctx)
			}
			if s.err != nil && !s.rejected && !reported {
				log.Printf("Ping to %s failed: %v", s.selected, s.err)
				reported = true
			}
		case <-report.C:
			v := d.snapshot()
			var counts []string
			for _, n := range v.Nodes {
				counts = append(counts, fmt.Sprintf("%s=%d", n.Name, n.Success))
			}
			log.Printf("last 3s: %s failed=%d rejected=%d running=%t etcd=%s candidates=%s breaker=%s last failure rate=%.0f%%",
				strings.Join(counts, " "), v.Traffic.Failed, v.Traffic.Rejected,
				v.Running, v.Registered, v.Candidates, v.Breaker.State, v.Breaker.FailureRate*100)
			reported = false
		}
	}
}
