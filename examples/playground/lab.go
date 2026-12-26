package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"RPCinGo/pkg/client"
	"RPCinGo/pkg/interceptor"
	"RPCinGo/pkg/loadbalancer"
	"RPCinGo/pkg/protocol"
	"RPCinGo/pkg/registry"
)

type settings struct {
	Algorithm string `json:"algorithm"`
	Rate      int    `json:"rate"`
	Message   string `json:"message"`
	Key       string `json:"key"`
	Weights   string `json:"weights"` // One digit per endpoint.
	Scenario  string `json:"scenario"`
	Target    string `json:"target"`          // Empty targets all nodes.
	Users     int    `json:"users,omitempty"` // Zero uses the fixed affinity key.
}

var defaultSettings = settings{"round-robin", 20, "Hello RPCinGo", "user-42", "32" + strings.Repeat("1", maxNodes-2), "error", "", 0}

func (d *demo) configure(o settings) error {
	// Older clients send five digits. Missing tail weights default to one.
	if len(o.Weights) >= len(d.members) && len(o.Weights) < maxNodes {
		o.Weights += strings.Repeat("1", maxNodes-len(o.Weights))
	}
	if o.Users < 0 || o.Users > 10000 || o.Rate < 1 || o.Rate > 20 || utf8.RuneCountInString(o.Message) > 120 || utf8.RuneCountInString(o.Key) > 48 || len(o.Weights) != len(nodeIDs) || strings.Trim(o.Weights, "123456789") != "" ||
		(o.Scenario != "error" && o.Scenario != "slow" && o.Scenario != "timeout") ||
		(o.Target != "" && !slices.Contains(d.members, o.Target)) {
		return errInvalid
	}
	var lb loadbalancer.LoadBalancer
	switch o.Algorithm {
	case "round-robin":
		lb = loadbalancer.NewRoundRobin()
	case "random":
		lb = loadbalancer.NewRandom()
	case "weighted-round-robin":
		lb = loadbalancer.NewWeightedRoundRobin()
	case "consistent-hash":
		if o.Users == 0 && strings.TrimSpace(o.Key) == "" {
			return errInvalid
		}
		lb = loadbalancer.NewConsistentHash()
	default:
		return errInvalid
	}
	if !d.canPause() {
		return errBusy
	}
	if o == d.options {
		return nil
	}
	if o.Algorithm != d.options.Algorithm || o.Weights != d.options.Weights {
		d.c.picker.LoadBalancer = lb
		d.c.picker.weights = o.Weights
	}
	if o.Rate != d.options.Rate && d.ticker != nil {
		d.ticker.Reset(time.Second / time.Duration(o.Rate))
	}
	d.options = o
	d.changed("config", fmt.Sprintf("%s · %d req/s", o.Algorithm, o.Rate))
	return nil
}

// Keep registry-owned instances immutable. The demo changes the client-side
// weight policy without overwriting any etcd record.
func (p *recordingBalancer) PickWithOptions(ctx context.Context, instances []*registry.ServiceInstance, opts *loadbalancer.PickOptions) (*registry.ServiceInstance, error) {
	p.picks++
	p.pickedAt = time.Now()
	p.candidates = p.ports.nodeNames(instances)
	p.order = make(membership, len(instances))
	for i, inst := range instances {
		p.order[i] = p.ports.nodeName(inst)
	}
	if p.Name() == "weighted-round-robin" {
		weighted := make([]*registry.ServiceInstance, len(instances))
		for i, inst := range instances {
			item := *inst
			if j, ok := nodeIndex[p.order[i]]; ok && j < len(p.weights) {
				item.Weight = int(p.weights[j] - '0')
			}
			weighted[i] = &item
		}
		instances = weighted
	}
	var inst *registry.ServiceInstance
	var err error
	if lb, ok := p.LoadBalancer.(loadbalancer.BalancerWithOptions); ok {
		inst, err = lb.PickWithOptions(ctx, instances, opts)
	} else {
		inst, err = p.LoadBalancer.Pick(ctx, instances)
	}
	if err == nil {
		p.selected = p.ports.nodeName(inst)
		if ch, ok := p.LoadBalancer.(*loadbalancer.ConsistentHash); ok && *capturePath != "" && p.ring == nil {
			labels := make(map[string]string)
			for _, item := range instances {
				labels[item.ID] = p.ports.nodeName(item)
			}
			for position, id := range ch.RingSnapshot() {
				p.ring = append(p.ring, ringPoint{position, labels[id]})
			}
			slices.SortFunc(p.ring, func(a, b ringPoint) int { return cmp.Compare(a.Position, b.Position) })
		}
	}
	return inst, err
}

type callTrace struct {
	Number     uint64       `json:"number"`
	At         time.Time    `json:"at"`
	Micros     int64        `json:"micros"`
	Algorithm  string       `json:"algorithm"`
	Key        string       `json:"key,omitempty"`
	Weights    string       `json:"weights,omitempty"`
	Request    *pingRequest `json:"request,omitempty"`
	Candidates membership   `json:"candidates,omitempty"`
	Node       string       `json:"node,omitempty"`
	Endpoint   string       `json:"endpoint,omitempty"`
	RequestID  uint64       `json:"requestId,omitempty"`
	ResponseID uint64       `json:"responseId,omitempty"`
	Reply      *pingReply   `json:"reply,omitempty"`
	Error      string       `json:"error,omitempty"`
	Rejected   bool         `json:"rejected"`
	Before     string       `json:"before"`
	After      string       `json:"after"`
}

type traceKey struct{}

// The transport assigns the ID inside SendRequest. Read it after next returns.
// A failed dial or a local breaker rejection has no transport ID.
func observeRequest(ctx context.Context, req *protocol.Request, next interceptor.Invoker) (any, error) {
	result, err := next(ctx, req)
	if t, ok := ctx.Value(traceKey{}).(*callTrace); ok {
		t.RequestID = req.ID
		if resp, ok := result.(*protocol.Response); ok && resp != nil {
			t.ResponseID = resp.ID
		}
	}
	return result, err
}

func (c *cluster) ping(o settings, fault bool) sample {
	c.picker.selected = ""
	args := pingRequest{Message: o.Message}
	if fault {
		args.Target = o.Target
		switch o.Scenario {
		case "error":
			args.Fail = true
		case "slow":
			args.DelayMS = 150
		case "timeout":
			args.DelayMS = 650
		}
	}
	t := &callTrace{Request: &args}
	ctx := context.WithValue(c.ctx, traceKey{}, t)
	if o.Algorithm == "consistent-hash" {
		if o.Users > 0 {
			// The same set of callers survives node restarts and resizes.
			o.Key = "u" + strconv.FormatInt(c.run, 36) + "-" + strconv.Itoa(1+rand.IntN(o.Users))
		}
		ctx = client.WithHashKey(ctx, o.Key)
		t.Key = o.Key
	}
	if o.Algorithm == "weighted-round-robin" {
		t.Weights = o.Weights
	}
	picks := c.picker.picks
	resp, err := c.client.Call(ctx, service, "Ping", args)
	if c.picker.picks > picks {
		t.Candidates = c.picker.order
		t.Node = c.picker.selected
		t.Endpoint = c.ports.address(t.Node)
	}
	s := sample{selected: t.Node, err: err, trace: t}
	if err != nil {
		return s
	}
	data, ok := resp.Data.([]byte)
	var reply pingReply
	if !ok || json.Unmarshal(data, &reply) != nil || reply.Node != s.selected || reply.Echo != args.Message || t.ResponseID != t.RequestID {
		s.err = fmt.Errorf("unexpected Ping response from %s", s.selected)
	} else {
		t.Reply = &reply
	}
	return s
}

func (d *demo) call() sample {
	at := time.Now()
	before := d.cb.State().String()
	s := protectedPing(d.c.ctx, d.cb, func() sample { return d.c.ping(d.options, d.fault) })
	now := time.Now()
	t := s.trace
	if t == nil {
		t = &callTrace{Rejected: true}
		s.trace = t
	}
	d.calls++
	t.Number, t.At, t.Micros = d.calls, at, now.Sub(at).Microseconds()
	t.Before, t.After, t.Algorithm = before, s.state.String(), d.options.Algorithm
	if s.err != nil {
		t.Error = s.err.Error()
	}
	if len(d.traces) == 12 {
		d.traces = d.traces[1:]
	}
	d.traces = append(d.traces, *t)
	s.registered = d.last.registered
	s.candidates, s.picks = d.c.picker.candidates, d.c.picker.picks
	d.pickAt = d.c.picker.pickedAt
	d.add(now, s)
	return d.last
}
