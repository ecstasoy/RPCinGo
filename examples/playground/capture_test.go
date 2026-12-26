package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"RPCinGo/pkg/circuitbreaker"
)

func TestCaptureAllowlist(t *testing.T) {
	const private = "private-token@127.0.0.1:18182/home/user"
	start := time.Now()
	tr := &callTrace{
		Number: 1, At: start, Request: &pingRequest{Message: demoMessage},
		Candidates: initialNodes, Node: "B", Endpoint: private, Key: private,
		RequestID: 1, ResponseID: 1, Reply: &pingReply{"B", demoMessage},
		Before: "CLOSED", After: "CLOSED",
	}
	success, err := exportCall(start, sample{trace: tr}, initialNodes)
	if err != nil {
		t.Fatal(err)
	}
	tr.Reply, tr.ResponseID, tr.Error = nil, 0, private
	failure, err := exportCall(start, sample{trace: tr, err: errors.New(private)}, initialNodes)
	if err != nil {
		t.Fatal(err)
	}
	rejected, err := exportCall(start, sample{trace: &callTrace{Number: 3, At: start, Before: "OPEN", After: "OPEN"}, rejected: true, err: circuitbreaker.ErrCircuitOpen}, initialNodes)
	if err != nil {
		t.Fatal(err)
	}
	tr.Request.Message = private
	if _, err := exportCall(start, sample{trace: tr, err: errors.New(private)}, initialNodes); err == nil {
		t.Fatal("accepted unreviewed request")
	}
	if _, err := exportEvent(start, event{start, "control", private}, initialNodes); err == nil {
		t.Fatal("accepted free-form event")
	}
	buf, err := json.Marshal([]recordedCall{success, failure, rejected})
	if err != nil || bytes.Contains(buf, []byte(private)) {
		t.Fatalf("unsafe export: %v", err)
	}
	var calls []recordedCall
	if err := json.Unmarshal(buf, &calls); err != nil {
		t.Fatal(err)
	}
	if calls[0].Reply == nil || calls[0].Reply.Echo != demoMessage || calls[1].Outcome != "rpc-error" ||
		calls[2].Outcome != "rejected" || calls[2].Reply != nil || calls[2].Request != nil || calls[2].Node != "" {
		t.Fatalf("unexpected JSON: %s", buf)
	}
}

func TestCaptureSequence(t *testing.T) {
	d := testDemo(t)
	x := experiment{}
	s := sample{trace: &callTrace{At: d.started, Number: 1, Before: "OPEN", After: "OPEN"}, rejected: true, err: circuitbreaker.ErrCircuitOpen}
	d.calls = 1
	if err := x.appendFrame(d, s); err != nil {
		t.Fatal(err)
	}
	if err := x.appendFrame(d, s); err == nil {
		t.Fatal("duplicate call accepted")
	}
	d.calls, s.trace.Number = 3, 3
	if err := x.appendFrame(d, s); err == nil {
		t.Fatal("skipped call accepted")
	}
}

func TestCaptureDoesNotOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing.json")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if capture(t.Context(), path) == nil {
		t.Fatal("accepted existing path")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "keep" {
		t.Fatal("lost previous output")
	}
}

func TestCaptureRollingWindow(t *testing.T) {
	d := testDemo(t)
	for i := range 120 {
		d.add(d.started.Add(time.Duration(i)*time.Second/30), sample{selected: "A", registered: initialNodes, candidates: initialNodes})
	}
	v := d.view(d.started.Add(4*time.Second - time.Millisecond))
	if v.Traffic.Success != 90 || v.Traffic.AttemptsPerSecond != 30 {
		t.Fatalf("truncated high-rate window: %+v", v.Traffic)
	}
}

func TestReplaySizes(t *testing.T) {
	for _, size := range replaySizes {
		calls := sampleSize(size)
		weights := weightsFor(size)
		sum := 0
		for _, weight := range weights {
			sum += int(weight - '0')
		}
		if len(weights) != size || sum != size*2 || calls%sum != 0 || calls%3 != 0 || !isDemoKey(demoKey(calls/3-1)) {
			t.Fatalf("incomplete rotations for %d nodes", size)
		}
		members := nodeIDs[:size]
		order := append(membership{}, members...)
		order[0], order[1] = order[1], order[0]
		if !sameCandidates(order, members) {
			t.Fatal("wrong candidate membership")
		}
		order[0] = order[1]
		if sameCandidates(order, members) {
			t.Fatal("accepted a duplicate candidate")
		}
	}
}
