package explore

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"RPCinGo/pkg/loadbalancer"
)

func defaults() Config {
	return Config{Policy: "round-robin", Weights: []int{3, 2, 1}, Window: 5, Minimum: 3, Threshold: 50, Cooldown: 2, Probes: 2}
}
func makeRun(t *testing.T, c Config) *Experiment {
	t.Helper()
	e, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	return e
}
func step(t *testing.T, e *Experiment, failure int) Result {
	t.Helper()
	r, err := e.Step("customer-1", failure)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestPolicies(t *testing.T) {
	for policy, want := range map[string]string{"round-robin": "BCABCA", "weighted-round-robin": "AAABBC"} {
		c := defaults()
		c.Policy = policy
		e := makeRun(t, c)
		for i := range 60 {
			if r := step(t, e, 0); r.Node != string(want[i%6]) || r.Number != uint64(i+1) || r.Outcome != "success" {
				t.Fatal(policy, r)
			}
		}
	}
	c := defaults()
	c.Policy = "consistent-hash"
	c.Weights = make([]int, 100)
	for i := range c.Weights {
		c.Weights[i] = 1
	}
	e := makeRun(t, c)
	if e.Names()[99] != "N100" {
		t.Fatal(e.Names())
	}
	ref := loadbalancer.NewConsistentHash()
	for _, key := range []string{"customer-1", "a", "北京", "customer-1", "user-73"} {
		node, err := ref.PickWithOptions(context.Background(), e.nodes, loadbalancer.NewPickOptions(key))
		r, stepErr := e.Step(key, 0)
		if err != nil || stepErr != nil || node.ID != r.Node {
			t.Fatal(key, node, r, err, stepErr)
		}
	}
	c.Policy = "random"
	c.Weights = []int{1, 1, 1}
	e = makeRun(t, c)
	counts := map[string]int{}
	for range 6000 {
		counts[step(t, e, 0).Node]++
	}
	if len(counts) != 3 {
		t.Fatal(counts)
	}
	for _, id := range e.Names() {
		if counts[id] < 1650 || counts[id] > 2350 {
			t.Fatal(counts)
		}
	}
}

func TestBreakerAndReset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := defaults()
		e := makeRun(t, c)
		step(t, e, 100)
		step(t, e, 0)
		if r := step(t, e, 100); r.After != "OPEN" || r.FailureRate != 2.0/3 || r.Node != "A" {
			t.Fatal(r)
		}
		if r := step(t, e, 0); r.Outcome != "rejected" || r.Node != "" || r.FailureRate != 2.0/3 {
			t.Fatal(r)
		}
		time.Sleep(2*time.Second + time.Millisecond)
		if r := step(t, e, 100); r.During != "HALF_OPEN" || r.After != "OPEN" || r.Node != "B" {
			t.Fatal(r)
		}
		time.Sleep(2*time.Second + time.Millisecond)
		if r := step(t, e, 0); r.After != "HALF_OPEN" {
			t.Fatal(r)
		}
		if r := step(t, e, 0); r.After != "CLOSED" || r.FailureRate != 0 {
			t.Fatal(r)
		}
		if r := step(t, makeRun(t, c), 0); r.Number != 1 || r.Node != "B" {
			t.Fatal(r)
		}
	})
}

func TestWindowAndBounds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := defaults()
		c.Weights = []int{1}
		e := makeRun(t, c)
		step(t, e, 100)
		step(t, e, 100)
		time.Sleep(6 * time.Second)
		if r := step(t, e, 0); r.Node != "A" || r.FailureRate != 0 || r.After != "CLOSED" {
			t.Fatal(r)
		}
		for _, weights := range [][]int{nil, {0}, {101}, make([]int, 101)} {
			c.Weights = weights
			if _, err := New(c); err == nil {
				t.Fatal(weights)
			}
		}
		c = defaults()
		c.Policy = "consistent-hash"
		e = makeRun(t, c)
		for _, q := range []struct {
			key     string
			failure int
		}{{"", 0}, {"x", 101}, {"x", -1}} {
			if _, err := e.Step(q.key, q.failure); err == nil {
				t.Fatal(q)
			}
		}
		if r := step(t, e, 0); r.Number != 1 {
			t.Fatal(r)
		}
	})
}

func TestUserPool(t *testing.T) {
	c := defaults()
	c.Policy, c.Users, c.Seed = "consistent-hash", 10, 73
	e := makeRun(t, c)
	seen := map[string]string{}
	ref := loadbalancer.NewConsistentHash()
	for range 400 {
		r, err := e.Step("", 0)
		if err != nil || r.Key == "" {
			t.Fatal(err, r)
		}
		node, err := ref.PickWithOptions(context.Background(), e.nodes, loadbalancer.NewPickOptions(r.Key))
		if err != nil || node.ID != r.Node {
			t.Fatal(err, r, node)
		}
		if prior, ok := seen[r.Key]; ok && prior != r.Node {
			t.Fatal("same key changed nodes", r)
		}
		seen[r.Key] = r.Node
		if r.ActiveUsers != len(seen) {
			t.Fatal(r, len(seen))
		}
	}
	if len(seen) != c.Users {
		t.Fatal(seen)
	}
	c.Weights = []int{1}
	small := makeRun(t, c)
	for range 40 {
		r := step(t, small, 0)
		if seen[r.Key] == "" || r.Node != "A" {
			t.Fatal("resizing replaced the users", r)
		}
	}
	c.Seed++
	other := makeRun(t, c)
	for i, u := range other.users {
		if u.key == e.users[i].key {
			t.Fatal("same key after regenerating", u)
		}
	}
	c.Users = 10000
	if r := step(t, makeRun(t, c), 0); r.ActiveUsers != 1 {
		t.Fatal(r)
	}
	for _, n := range []int{-1, 10001} {
		c.Users = n
		if _, err := New(c); err == nil {
			t.Fatal(n)
		}
	}
}

func TestFixedKeyAndNonHash(t *testing.T) {
	c := defaults()
	c.Policy = "consistent-hash"
	e := makeRun(t, c)
	if r := step(t, e, 0); r.Key != "customer-1" || r.ActiveUsers != 0 {
		t.Fatal(r)
	}
	c.Policy = "round-robin"
	c.Users = 10
	if r := step(t, makeRun(t, c), 0); r.Key != "" || r.ActiveUsers != 0 {
		t.Fatal(r)
	}
}
