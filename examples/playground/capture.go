package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"RPCinGo/pkg/circuitbreaker"
	"RPCinGo/pkg/loadbalancer"
)

// Export a closed set of observations. Never serialize a Live snapshot, request
// arguments, session IDs, endpoints or error strings directly.
type recording struct {
	Version        int          `json:"version"`
	Method         string       `json:"method"`
	WindowSeconds  int          `json:"windowSeconds"`
	RecordedAt     time.Time    `json:"recordedAt"`
	Revision       string       `json:"revision"`
	RevisionSource string       `json:"revisionSource"`
	Modified       bool         `json:"modified"`
	Scenarios      []experiment `json:"scenarios"`
}

type ringPoint struct {
	Position uint32 `json:"position"`
	Node     string `json:"node"`
}

type experiment struct {
	Size      int             `json:"size,omitempty"`
	Weights   string          `json:"weights,omitempty"`
	Ring      []ringPoint     `json:"ring,omitempty"`
	Name      string          `json:"name"`
	Algorithm string          `json:"algorithm"`
	Rate      int             `json:"rate"`
	Frames    []recordedFrame `json:"frames"`
}

// Each frame is a single completion and its post-call state. Events since the
// previous frame carry their own timestamps, including controls between calls.
type recordedFrame struct {
	AtUS         int64           `json:"atUs"`
	RegistryAtUS int64           `json:"registryAtUs"`
	PickAtUS     int64           `json:"pickAtUs"`
	Call         recordedCall    `json:"call"`
	Down         string          `json:"down,omitempty"`
	Fault        bool            `json:"fault"`
	Nodes        []nodeState     `json:"nodes"`
	Traffic      trafficState    `json:"traffic"`
	Breaker      breakerState    `json:"breaker"`
	Events       []recordedEvent `json:"events,omitempty"`
}

type recordedEvent struct {
	AtUS    int64  `json:"atUs"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

type recordedCall struct {
	Key        string       `json:"key,omitempty"`
	Position   uint32       `json:"position,omitempty"`
	Number     uint64       `json:"number"`
	StartUS    int64        `json:"startUs"`
	Micros     int64        `json:"micros"`
	Before     string       `json:"before"`
	After      string       `json:"after"`
	Outcome    string       `json:"outcome"`
	Request    *pingRequest `json:"request,omitempty"`
	Candidates membership   `json:"candidates,omitempty"`
	Node       string       `json:"node,omitempty"`
	RequestID  uint64       `json:"requestId,omitempty"`
	ResponseID uint64       `json:"responseId,omitempty"`
	Reply      *pingReply   `json:"reply,omitempty"`
}

const demoMessage = "Hello RPCinGo"

func exportCall(start time.Time, s sample, members membership) (recordedCall, error) {
	t := s.trace
	call := recordedCall{Number: t.Number, StartUS: t.At.Sub(start).Microseconds(), Micros: t.Micros,
		Before: t.Before, After: t.After}
	switch {
	case s.rejected && s.err == circuitbreaker.ErrCircuitOpen:
		call.Outcome = "rejected"
		return call, nil
	case t.Reply != nil && s.err == nil:
		call.Outcome = "success"
	case s.err != nil && t.Request != nil && t.Request.Fail && strings.Contains(t.Error, "injected error from node "+t.Node):
		call.Outcome = "injected-error"
	case s.err != nil && t.Node == "B" && t.Request != nil && !t.Request.Fail:
		call.Outcome = "rpc-error"
	default:
		return recordedCall{}, fmt.Errorf("unexpected result for request %d", t.Number)
	}
	if !slices.Contains(members, t.Node) || !slices.Contains(t.Candidates, t.Node) ||
		t.Request == nil || *t.Request != (pingRequest{Message: demoMessage, Fail: t.Request.Fail}) {
		return recordedCall{}, fmt.Errorf("unexpected input for request %d", t.Number)
	}
	for _, name := range t.Candidates {
		if !slices.Contains(members, name) {
			return recordedCall{}, fmt.Errorf("unknown candidate for request %d", t.Number)
		}
	}
	call.Request = &pingRequest{Message: demoMessage, Fail: t.Request.Fail}
	call.Node, call.Candidates = t.Node, t.Candidates
	call.RequestID, call.ResponseID = t.RequestID, t.ResponseID
	if t.Reply != nil {
		if *t.Reply != (pingReply{Node: t.Node, Echo: demoMessage}) || t.RequestID == 0 || t.ResponseID != t.RequestID {
			return recordedCall{}, fmt.Errorf("invalid echo for request %d", t.Number)
		}
		call.Reply = &pingReply{Node: t.Node, Echo: demoMessage}
	}
	return call, nil
}

// Only the closed vocabulary of the scripted experiments is public.
func validRecordedEvent(kind, message string, members membership) bool {
	switch kind {
	case "registry", "candidates":
		return message == members.String() || message == membership(slices.Concat(members[:1], members[2:])).String()
	case "process":
		return message == "B exited" || message == "ready "+members.String()
	}
	switch kind + ":" + message {
	case "traffic:started", "control:kill B", "control:restart B",
		"control:inject", "control:clear", "breaker:OPEN", "breaker:HALF_OPEN", "breaker:CLOSED":
		return true
	}
	return false
}

func exportEvent(start time.Time, e event, members membership) (recordedEvent, error) {
	if !validRecordedEvent(e.Kind, e.Message, members) {
		return recordedEvent{}, fmt.Errorf("unexpected event during capture")
	}
	return recordedEvent{e.Timestamp.Sub(start).Microseconds(), e.Kind, e.Message}, nil
}

// Called under d.mu, before another tick or registry update can change state.
func (x *experiment) appendFrame(d *demo, s sample) error {
	call, err := exportCall(d.started, s, d.members)
	if err != nil {
		return err
	}
	if x.Name == "hash" {
		key := s.trace.Key
		if !isDemoKey(key) {
			return fmt.Errorf("unreviewed affinity key")
		}
		call.Key, call.Position = key, loadbalancer.HashPosition(key)
		if len(x.Frames) == 0 {
			x.Ring = d.c.picker.ring
		}
	}
	if call.Number != uint64(len(x.Frames)+1) || call.Number != d.calls {
		return fmt.Errorf("missing or duplicate request at %d", call.Number)
	}
	if call.Outcome == "rpc-error" && d.down != "B" {
		return fmt.Errorf("unexpected RPC failure at %d", call.Number)
	}
	v := d.view(time.Now())
	f := recordedFrame{
		AtUS: v.Timestamp.Sub(d.started).Microseconds(), RegistryAtUS: v.RegistryAt.Sub(d.started).Microseconds(),
		PickAtUS: v.PickAt.Sub(d.started).Microseconds(), Call: call, Down: v.Down, Fault: v.Fault,
		Nodes: v.Nodes, Traffic: v.Traffic, Breaker: v.Breaker,
	}
	for _, e := range v.Events {
		item, err := exportEvent(d.started, e, d.members)
		if err != nil {
			return err
		}
		f.Events = append(f.Events, item)
	}
	d.events = nil // Capture owns this demo. Never re-emit a rolling history.
	x.Frames = append(x.Frames, f)
	return nil
}

// Some go run binaries have no VCS stamp. Label checkout metadata separately
// so a local run is never mistaken for a verified release build.
func (data *recording) sourceVersion(ctx context.Context) error {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				data.Revision = setting.Value
				data.RevisionSource = "build"
			case "vcs.modified":
				data.Modified = setting.Value == "true"
			}
		}
	}
	if data.Revision != "" {
		return nil
	}
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "../..")
	if !filepath.IsAbs(root) {
		return fmt.Errorf("capture requires VCS build metadata or a local checkout")
	}
	revision, err := exec.CommandContext(ctx, "git", "-C", root, "rev-parse", "--verify", "HEAD").Output()
	if err != nil {
		return fmt.Errorf("read capture revision: %w", err)
	}
	status, err := exec.CommandContext(ctx, "git", "-C", root, "status", "--porcelain").Output()
	if err != nil {
		return fmt.Errorf("read checkout status: %w", err)
	}
	data.Revision, data.RevisionSource = strings.TrimSpace(string(revision)), "checkout"
	data.Modified = len(status) > 0
	return nil
}

func capture(ctx context.Context, path string) error {
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("capture output %s already exists", path)
	} else if !os.IsNotExist(err) {
		return err
	}
	data := recording{Version: 2, Method: service + ".Ping", WindowSeconds: int(window / time.Second), RecordedAt: time.Now().UTC()}
	if err := data.sourceVersion(ctx); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".rpc-capture-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	sizes := replaySizes[:1]
	if *allSizes {
		sizes = replaySizes
		data.Version = 3
	}
	for _, size := range sizes {
		for _, name := range scenarioNames {
			x, err := captureScenario(ctx, name, size)
			if err != nil {
				return fmt.Errorf("capture %d/%s: %w", size, name, err)
			}
			if data.Version == 3 {
				x.Size = size
			}
			log.Printf("captured %d/%s: %d completions", size, name, len(x.Frames))
			data.Scenarios = append(data.Scenarios, x)
		}
	}
	if err := validateRecording(data); err != nil {
		return err
	}
	if err := json.NewEncoder(tmp).Encode(data); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Publish only a complete file and never overwrite a concurrent capture.
	if err := os.Link(tmp.Name(), path); err != nil {
		return err
	}
	log.Printf("capture saved to %s (revision=%s modified=%t)", path, data.Revision, data.Modified)
	return nil
}
