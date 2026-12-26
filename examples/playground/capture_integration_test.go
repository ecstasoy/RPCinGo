//go:build integration

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"RPCinGo/pkg/registry/etcd"
)

// Run the CLI in a separate process so its port range and flags cannot affect
// a Live cluster, including one already running on the developer's machine.
func TestCaptureExperiments(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	path := filepath.Join(t.TempDir(), "capture.json")
	cmd := exec.CommandContext(ctx, os.Args[0], "-capture", path)
	if log, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	out := filepath.Join(t.TempDir(), "replay")
	if err := exportSite(path, out, false); err != nil {
		t.Fatal(err)
	}
	verifySite(t, out)
	buf, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"127.0.0.1", "localhost", "endpoint", "session", "user-42", "injected error from node", "/rpcingo/", path} {
		if bytes.Contains(buf, []byte(value)) {
			t.Fatalf("recording leaked %q", value)
		}
	}
	var data recording
	if err := json.Unmarshal(buf, &data); err != nil {
		t.Fatal(err)
	}
	if data.Version != 2 || data.RecordedAt.IsZero() || len(data.Revision) < 40 || data.RevisionSource == "" || len(data.Scenarios) != len(scenarioNames) {
		t.Fatal("missing capture metadata or scenario")
	}
	for i, name := range scenarioNames {
		x := data.Scenarios[i]
		if name != x.Name || len(x.Frames) == 0 {
			t.Fatalf("missing %s", name)
		}
		counts := map[string]int{}
		nodes := map[string]int{}
		var events []string
		var lastAt, lastEvent int64
		for j, frame := range x.Frames {
			c := frame.Call
			if c.Number != uint64(j+1) || c.StartUS < lastAt || c.StartUS+c.Micros > frame.AtUS || frame.PickAtUS > frame.AtUS || frame.RegistryAtUS > frame.AtUS || c.After != frame.Breaker.State {
				t.Fatalf("%s frame %d: invalid sequence or state", name, j)
			}
			lastAt = frame.AtUS
			for _, e := range frame.Events {
				if e.AtUS < lastEvent || e.AtUS > lastAt {
					t.Fatalf("%s event outside timeline: %+v", name, e)
				}
				lastEvent = e.AtUS
				events = append(events, e.Kind+":"+e.Message)
			}
			counts[c.Outcome]++
			switch c.Outcome {
			case "success":
				if c.Reply == nil || c.Reply.Node != c.Node || c.Reply.Echo != demoMessage || c.RequestID == 0 || c.ResponseID != c.RequestID {
					t.Fatalf("unexpected reply: %+v", c)
				}
				nodes[c.Node]++
			case "rejected":
				if c.Node != "" || len(c.Candidates) != 0 || c.Request != nil || c.Reply != nil || c.RequestID != 0 || c.ResponseID != 0 {
					t.Fatalf("local rejection appears to have reached a server: %+v", c)
				}
			case "rpc-error":
				if frame.Down != "B" || c.Node != "B" {
					t.Fatal("unexpected RPC failure")
				}
			case "injected-error":
				if !frame.Fault || !c.Request.Fail {
					t.Fatal("unexpected injected error")
				}
			default:
				t.Fatalf("unexpected outcome %s", c.Outcome)
			}
		}
		t.Logf("%s: %v, %v", name, counts, events)
		last := x.Frames[len(x.Frames)-1]
		switch name {
		case "baseline":
			if len(x.Frames) != 90 || counts["success"] != 90 || lastAt >= 3750000 || nodes["A"] != 30 || nodes["B"] != 30 || nodes["C"] != 30 {
				t.Fatalf("baseline did not exceed 24 calls/s: %d us, %v", lastAt, nodes)
			}
		case "weighted":
			if nodes["A"] != 45 || nodes["B"] != 30 || nodes["C"] != 15 {
				t.Fatalf("bad weights %v", nodes)
			}
		case "random":
			if counts["success"] != 90 {
				t.Fatal("incomplete random run")
			}
		case "hash":
			moved := 0
			for j, f := range x.Frames[len(x.Frames)-keyCount:] {
				before := x.Frames[j].Call
				if before.Key != f.Call.Key || (before.Node != f.Call.Node) != (before.Node == "B") {
					t.Fatal("unexpected key migration")
				}
				if before.Node != f.Call.Node {
					moved++
				}
			}
			if moved == 0 {
				t.Fatal("no keys moved")
			}
		case "failover":
			// Client Watch and the independent registry poll can arrive in either order.
			for _, event := range []string{"control:kill B", "process:B exited", "registry:A,C", "candidates:A,C", "control:restart B", "registry:A,B,C", "candidates:A,B,C", "process:ready A,B,C"} {
				if !slices.Contains(events, event) {
					t.Fatalf("missing %s", event)
				}
			}
			if counts["rpc-error"] == 0 || last.Call.Node != "B" || last.Call.Reply == nil || last.Down != "" {
				t.Fatal("missing B failure or recovery")
			}
		case "breaker":
			want := []string{"traffic:started", "control:inject", "breaker:OPEN", "control:clear", "breaker:HALF_OPEN", "breaker:CLOSED"}
			if counts["injected-error"] == 0 || counts["rejected"] == 0 || !slices.Equal(events, want) || last.Fault || last.Breaker.State != "CLOSED" {
				t.Fatal("incomplete breaker cycle")
			}
		}
	}
}

// Interrupt while B's lease is still alive. The parent must reap A and C,
// wait out B's lease, and leave neither a result nor a partial file.
func TestCaptureInterrupt(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	dir := t.TempDir()
	cmd := exec.CommandContext(ctx, os.Args[0], "-capture", filepath.Join(dir, "abort.json"))
	logs, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var prefix string
	var interrupted bool
	lines := bufio.NewScanner(logs)
	for lines.Scan() {
		line := lines.Text()
		if _, value, ok := strings.Cut(line, ", prefix "); ok {
			prefix = value
		}
		if strings.Contains(line, "process: B exited") && !interrupted {
			interrupted = true
			if err := cmd.Process.Signal(os.Interrupt); err != nil {
				t.Error(err)
			}
		}
	}
	if err := cmd.Wait(); err == nil || !interrupted || ctx.Err() != nil || !strings.HasPrefix(prefix, "/rpcingo/capture/") {
		t.Fatalf("failed to interrupt at B exit: %v, prefix %q", err, prefix)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("partial capture: %v, %v", files, err)
	}
	cfg := registryConfig(0)
	cfg.KeyPrefix = prefix
	discovery, err := etcd.NewEtcdDiscovery(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer discovery.Close()
	if got, err := discovery.GetInstances(ctx, service); err != nil || len(got) != 0 {
		t.Fatalf("remaining registrations: %v, %v", got, err)
	}
	for i := range initialNodes {
		l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: firstPort + maxNodes + i})
		if err != nil {
			t.Fatal(err)
		}
		l.Close()
	}
}
