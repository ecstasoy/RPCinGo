package main

import (
	"fmt"
	"log"
	"net"
	"slices"
	"sync"
	"time"

	"RPCinGo/pkg/circuitbreaker"
)

const window = 3 * time.Second

type event struct {
	Timestamp time.Time `json:"timestamp"`
	Kind      string    `json:"kind"`
	Message   string    `json:"message"`
}

type nodeState struct {
	Name       string   `json:"name"`
	Running    bool     `json:"running"`
	Registered *bool    `json:"registered"`
	Candidate  bool     `json:"candidate"`
	Picks      int      `json:"picks"`
	Success    int      `json:"success"`
	Share      *float64 `json:"share"`
}

type trafficState struct {
	Success           int     `json:"success"`
	Failed            int     `json:"failed"`
	Rejected          int     `json:"rejected"`
	AttemptsPerSecond float64 `json:"attemptsPerSecond"`
}

type breakerState struct {
	State           string  `json:"state"`
	FailureRate     float64 `json:"failureRate"`
	WindowSeconds   int     `json:"windowSeconds"`
	Threshold       float64 `json:"threshold"`
	CooldownSeconds int     `json:"cooldownSeconds"`
}

type snapshot struct {
	Settings     settings     `json:"settings"`
	Traces       []callTrace  `json:"traces"`
	Down         string       `json:"down"`
	Session      string       `json:"session"`
	CanConfigure bool         `json:"canConfigure"`
	Seq          uint64       `json:"seq"`
	Timestamp    time.Time    `json:"timestamp"`
	Ready        bool         `json:"ready"`
	Running      bool         `json:"running"`
	Fault        bool         `json:"fault"`
	CanInject    bool         `json:"canInject"`
	CanPause     bool         `json:"canPause"`
	CanRestart   bool         `json:"canRestart"`
	Registered   membership   `json:"-"`
	Candidates   membership   `json:"-"`
	RegistryAt   time.Time    `json:"registryAt"`
	PickAt       time.Time    `json:"pickAt"`
	Nodes        []nodeState  `json:"nodes"`
	Traffic      trafficState `json:"traffic"`
	Breaker      breakerState `json:"breaker"`
	Events       []event      `json:"events"`
}

type completion struct {
	at               time.Time
	node             string
	failed, rejected bool
}

// One demo per cluster. A command waits for the current Ping to finish.
// Release the lock before writing any HTTP response.
type demo struct {
	mu sync.Mutex
	c  *cluster
	cb *circuitbreaker.CircuitBreaker

	running, fault                            bool
	members                                   membership
	down                                      string
	recovering                                bool
	ticker                                    *time.Ticker
	options                                   settings
	traces                                    []callTrace
	calls                                     uint64
	last                                      sample
	started, healthySince, registryAt, pickAt time.Time

	seq    uint64
	recent []completion
	events []event
}

func newDemo(c *cluster) *demo {
	return newDemoWithMembers(c, initialNodes)
}

func newDemoWithMembers(c *cluster, members membership) *demo {
	now := time.Now()
	d := &demo{c: c, cb: newDemoBreaker(), running: true, members: members, options: defaultSettings, started: now, registryAt: now, pickAt: now,
		last: sample{registered: members, candidates: members}}
	if c.picker != nil {
		d.pickAt = c.picker.pickedAt
	}
	d.record(now, "traffic", "started")
	return d
}

func (d *demo) record(now time.Time, kind, msg string) {
	log.Printf("%s: %s", kind, msg)
	if len(d.events) == 50 {
		d.events = d.events[1:]
	}
	d.events = append(d.events, event{now, kind, msg})
}

var errInvalid = fmt.Errorf("invalid experiment parameters")
var errBusy = fmt.Errorf("wait for the current experiment to finish")

func (d *demo) observeNodes(now time.Time) {
	for name, proc := range d.c.children {
		if d.down == name {
			continue
		}
		select {
		case <-proc.done:
			if d.down != "" {
				d.c.cancel(fmt.Errorf("multiple node exits"))
				return
			}
			d.down = name
			d.healthySince = time.Time{}
			d.last.stable = false
			d.record(now, "process", name+" exited")
		default:
		}
	}
}

func (d *demo) canPause() bool {
	return d.down == "" && !d.recovering && !d.fault && d.last.state == circuitbreaker.StateClosed
}

func (d *demo) canInject() bool { return d.running && d.canPause() && d.last.stable }

func (d *demo) canRestart() bool {
	if d.down == "" {
		return false
	}
	i := nodeIndex[d.down]
	remaining := slices.Concat(d.members[:i], d.members[i+1:])
	return slices.Equal(d.last.registered, remaining) && slices.Equal(d.last.candidates, remaining)
}

func (d *demo) changed(kind, text string) {
	d.last.stable = false
	d.healthySince = time.Time{}
	d.record(time.Now(), kind, text)
}

func (d *demo) process(name string, running bool) error {
	if !slices.Contains(d.members, name) {
		return errInvalid
	}
	isRunning := d.down != name
	if running == isRunning {
		return nil
	}
	if running {
		if !d.canRestart() {
			return errBusy
		}
		if err := d.startNodes(membership{name}); err != nil {
			return err
		}
		d.down = ""
		d.recovering = true
		d.changed("control", "restart "+name)
	} else {
		if !d.canInject() || len(d.members) < 2 || d.c.children[name] == nil {
			return errBusy
		}
		proc := d.c.children[name]
		if err := proc.cmd.Process.Kill(); err != nil {
			return err
		}
		d.changed("control", "kill "+name)
		<-proc.done
		d.observeNodes(time.Now())
	}
	return nil
}

// Check the entire range before launching any processes. If an exec fails,
// stop only children started by this request.
func (d *demo) startNodes(names membership) error {
	for _, name := range names {
		l, err := net.Listen("tcp", d.c.ports.address(name))
		if err != nil {
			return err
		}
		l.Close()
	}
	for i, name := range names {
		if err := d.c.start(name); err != nil {
			d.stopNodes(names[:i])
			return err
		}
	}
	return nil
}

// Signal every child first. One shared grace period bounds the whole batch,
// even when etcd is unavailable and lease revocation is blocked.
func (d *demo) stopNodes(names membership) {
	if len(names) == 0 {
		return
	}
	deadline := time.After(3 * time.Second)
	for _, name := range names {
		d.c.children[name].cmd.Cancel()
	}
	expired := false
	for _, name := range names {
		proc := d.c.children[name]
		if !expired {
			select {
			case <-proc.done:
			case <-deadline:
				expired = true
			}
		}
		if expired {
			proc.cmd.Process.Kill()
			<-proc.done
		}
		delete(d.c.children, name)
	}
}

func (d *demo) scale(count int) error {
	if count < 1 || count > maxNodes || (d.c.ports != 0 && count > liveNodeLimit) {
		return errInvalid
	}
	n := len(d.members)
	if count == n {
		return nil
	}
	if !d.canInject() {
		return errBusy
	}
	if count > n {
		if err := d.startNodes(nodeIDs[n:count]); err != nil {
			return err
		}
	} else {
		d.stopNodes(d.members[count:])
		if nodeIndex[d.options.Target] >= count {
			d.options.Target = ""
		}
	}
	d.members = nodeIDs[:count]
	d.recovering = true
	d.changed("scale", fmt.Sprintf("%d → %d", n, count))
	return nil
}

func (d *demo) command(action string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.apply(action)
}

// apply is called under mu so the POST response describes this command,
// even if another tab immediately requests the opposite state.
func (d *demo) apply(action string) error {
	now := time.Now()
	d.observeNodes(now)
	switch action {
	case "start", "pause":
		running := action == "start"
		if d.running == running {
			return nil
		}
		if !running && !d.canPause() {
			return fmt.Errorf("restore stopped nodes, clear injected errors and wait for CLOSED before pausing")
		}
		d.running = running
		d.started = now
	case "kill", "restart":
		return d.process("B", action == "restart")
	case "inject", "clear":
		enabled := action == "inject"
		if d.fault == enabled {
			return nil
		}
		if enabled && !d.canInject() {
			return errBusy
		}
		d.fault = enabled
	case "once":
		if d.running || !d.canPause() {
			return errBusy
		}
		d.call()
		return nil
	default:
		return fmt.Errorf("enter start, pause, kill, restart, inject or clear")
	}
	d.changed("control", action)
	return nil
}

func (d *demo) add(now time.Time, s sample) {
	if !slices.Equal(s.candidates, d.last.candidates) {
		d.record(now, "candidates", s.candidates.String())
	}
	for _, state := range s.transitions {
		d.record(now, "breaker", state.String())
	}
	if d.recovering && slices.Equal(s.registered, d.members) && slices.Equal(s.candidates, d.members) && s.err == nil {
		d.record(now, "process", "ready "+d.members.String())
		d.recovering = false
	}
	if s.err != nil || s.state != circuitbreaker.StateClosed || !slices.Equal(s.registered, d.members) || !slices.Equal(s.candidates, d.members) || d.down != "" || d.fault || !d.running {
		d.healthySince = time.Time{}
	} else if d.healthySince.IsZero() {
		d.healthySince = now
	}
	s.stable = !d.healthySince.IsZero() && now.Sub(d.healthySince) >= healthWindow
	d.last = s
	// Capture can run faster than the interactive 20 Hz limit.
	for len(d.recent) > 0 && now.Sub(d.recent[0].at) >= window {
		d.recent = d.recent[1:]
	}
	d.recent = append(d.recent, completion{now, s.selected, s.err != nil, s.rejected})
}

func (d *demo) snapshot() snapshot {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.snapshotLocked()
}

func (d *demo) snapshotLocked() snapshot {
	now := time.Now()
	d.observeNodes(now)
	d.seq++
	return d.view(now)
}

func (d *demo) view(now time.Time) snapshot {
	v := snapshot{Seq: d.seq, Timestamp: now, Ready: d.c.ready.Load(), Running: d.running, Fault: d.fault, Settings: d.options, Session: fmt.Sprint(d.c.run), Traces: slices.Clone(d.traces), Down: d.down, CanConfigure: d.canPause(),
		CanInject: d.canInject(), CanPause: d.running && d.canPause(),
		CanRestart: d.canRestart(),
		RegistryAt: d.registryAt, PickAt: d.pickAt,
		Registered: d.last.registered, Candidates: d.last.candidates,
		Breaker: breakerState{d.last.state.String(), d.last.failureRate, int(healthWindow / time.Second), failureThreshold, int(cooldown / time.Second)},
		Events:  slices.Clone(d.events)}
	for _, name := range d.members {
		node := nodeState{Name: name, Running: name != d.down, Candidate: slices.Contains(d.last.candidates, name)}
		if d.last.registered != nil {
			registered := slices.Contains(d.last.registered, name)
			node.Registered = &registered
		}
		v.Nodes = append(v.Nodes, node)
	}
	if d.c.ports != 0 {
		for i := range v.Traces {
			trace := &v.Traces[i]
			trace.Endpoint = ""
			if trace.Error != "" {
				if trace.Rejected {
					trace.Error = "circuit open"
				} else {
					trace.Error = "RPC failed"
				}
			}
		}
	}
	picks := 0
	for _, r := range d.recent {
		if now.Sub(r.at) >= window {
			continue
		}
		if r.rejected {
			v.Traffic.Rejected++
			continue
		}
		if r.failed {
			v.Traffic.Failed++
		} else {
			v.Traffic.Success++
		}
		for i := range v.Nodes {
			if v.Nodes[i].Name == r.node {
				v.Nodes[i].Picks++
				picks++
				if !r.failed {
					v.Nodes[i].Success++
				}
			}
		}
	}
	if picks > 0 {
		for i := range v.Nodes {
			share := float64(v.Nodes[i].Picks) / float64(picks)
			v.Nodes[i].Share = &share
		}
	}
	v.Traffic.AttemptsPerSecond = float64(v.Traffic.Success+v.Traffic.Failed) / window.Seconds()
	return v
}
