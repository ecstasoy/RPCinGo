// Package explore runs the actual RPCinGo pickers and circuit breaker against
// an in-memory candidate list. A simulated outcome replaces the transport.
package explore

import (
	"context"
	"errors"
	"math/rand/v2"
	"strconv"
	"time"

	"RPCinGo/pkg/circuitbreaker"
	"RPCinGo/pkg/loadbalancer"
	"RPCinGo/pkg/registry"
)

// Config describes one run. The number of weights is the size of the cluster.
type Config struct {
	Policy    string `json:"policy"`
	Weights   []int  `json:"weights"`
	Users     int    `json:"users"`  // zero selects the manually supplied key
	Seed      uint32 `json:"seed"`   // unchanged when the cluster is resized
	Window    int    `json:"window"` // seconds
	Minimum   int    `json:"minimum"`
	Threshold int    `json:"threshold"` // percent
	Cooldown  int    `json:"cooldown"`  // seconds
	Probes    int    `json:"probes"`
}

type user struct {
	key  string
	seen bool
}

type Experiment struct {
	users       []user
	activeUsers int
	nodes       []*registry.ServiceInstance
	picker      loadbalancer.LoadBalancer
	breaker     *circuitbreaker.CircuitBreaker
	number      uint64
}

type Result struct {
	Key         string  `json:"key,omitempty"`
	ActiveUsers int     `json:"activeUsers,omitempty"`
	Number      uint64  `json:"number"`
	Node        string  `json:"node,omitempty"`
	Outcome     string  `json:"outcome"`
	Before      string  `json:"before"`
	During      string  `json:"during"`
	After       string  `json:"after"`
	FailureRate float64 `json:"failureRate"`
}

var (
	errConfig = errors.New("invalid experiment settings")
	errFault  = errors.New("simulated failure")
)

func New(c Config) (*Experiment, error) {
	if c.Users < 0 || c.Users > 10000 || len(c.Weights) < 1 || len(c.Weights) > 100 || c.Window < 1 || c.Window > 60 ||
		c.Minimum < 1 || c.Minimum > 100 || c.Threshold < 1 || c.Threshold > 100 ||
		c.Cooldown < 1 || c.Cooldown > 60 || c.Probes < 1 || c.Probes > 10 {
		return nil, errConfig
	}
	e := &Experiment{}
	switch c.Policy {
	case "round-robin":
		e.picker = loadbalancer.NewRoundRobin()
	case "random":
		e.picker = loadbalancer.NewRandom()
	case "weighted-round-robin":
		e.picker = loadbalancer.NewWeightedRoundRobin()
	case "consistent-hash":
		e.picker = loadbalancer.NewConsistentHash()
		// A stable seed keeps the same users across resets and topology changes.
		// Including the user number guarantees distinct keys even if two suffixes match.
		keys := rand.New(rand.NewPCG(uint64(c.Seed), 0))
		e.users = make([]user, c.Users)
		for i := range e.users {
			e.users[i].key = "u" + strconv.Itoa(i+1) + "-" + strconv.FormatUint(keys.Uint64N(36*36*36*36), 36)
		}
	default:
		return nil, errConfig
	}
	for i, w := range c.Weights {
		if w < 1 || w > 100 {
			return nil, errConfig
		}
		id := "N" + strconv.Itoa(i+1)
		if i < 26 {
			id = string(rune('A' + i))
		}
		e.nodes = append(e.nodes, &registry.ServiceInstance{ID: id, Weight: w})
	}
	e.breaker = circuitbreaker.New(&circuitbreaker.Config{
		MaxRequests: 1, MinRequests: uint32(c.Minimum), Interval: time.Duration(c.Window) * time.Second,
		FailureThreshold: float64(c.Threshold) / 100, Timeout: time.Duration(c.Cooldown) * time.Second,
		SuccessThreshold: uint32(c.Probes),
	})
	return e, nil
}

func (e *Experiment) Names() []string {
	names := make([]string, len(e.nodes))
	for i, n := range e.nodes {
		names[i] = n.ID
	}
	return names
}

// Step admits one call before picking a node. A rejected call must neither
// consume a turn nor appear as a failure on a virtual server.
func (e *Experiment) Step(key string, failure int) (Result, error) {
	hash, keyed := e.picker.(loadbalancer.BalancerWithOptions)
	if failure < 0 || failure > 100 || len(key) > 256 || keyed && len(e.users) == 0 && key == "" {
		return Result{}, errConfig
	}
	ctx := context.Background()
	e.number++
	r := Result{Number: e.number, Before: e.breaker.State().String(), Outcome: "rejected"}
	// Sample with replacement. Even a locally rejected request has a caller.
	if len(e.users) > 0 {
		u := &e.users[rand.IntN(len(e.users))]
		if !u.seen {
			u.seen = true
			e.activeUsers++
		}
		key = u.key
		r.ActiveUsers = e.activeUsers
	}
	if keyed {
		r.Key = key
	}
	r.During = r.Before
	_, err := e.breaker.Call(ctx, func() (any, error) {
		r.During = e.breaker.State().String()
		var n *registry.ServiceInstance
		var pickErr error
		if keyed {
			n, pickErr = hash.PickWithOptions(ctx, e.nodes, loadbalancer.NewPickOptions(key))
		} else {
			n, pickErr = e.picker.Pick(ctx, e.nodes)
		}
		if pickErr != nil {
			return nil, pickErr
		}
		r.Node = n.ID
		if rand.IntN(100) < failure {
			r.Outcome = "failed"
			return nil, errFault
		}
		r.Outcome = "success"
		return nil, nil
	})
	switch err {
	case nil, errFault, circuitbreaker.ErrCircuitOpen, circuitbreaker.ErrTooManyRequests:
	default:
		return Result{}, err
	}
	state, rate := e.breaker.Stats()
	r.After, r.FailureRate = state.String(), rate
	return r, nil
}
