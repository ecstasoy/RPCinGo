package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Use a small deterministic recording in ordinary tests. The integration test
// runs this same export on freshly collected RPC responses.
func exampleRecording() recording {
	r := recording{Version: 1, Method: "Playground.Ping", WindowSeconds: 3, Revision: strings.Repeat("a", 40), Modified: true, RevisionSource: "checkout"}
	r.RecordedAt = time.Unix(0, 0).UTC()
	makeRun := func(name string, outcomes ...string) experiment {
		x := experiment{Name: name, Rate: 20, Algorithm: "round-robin"}
		state := "CLOSED"
		for i, result := range outcomes {
			n := uint64(i + 1)
			c := recordedCall{Number: n, StartUS: int64(i) * 50000, Before: state, Outcome: result}
			f := recordedFrame{AtUS: c.StartUS + 20, Nodes: []nodeState{{Name: "A"}, {Name: "B"}, {Name: "C"}}}
			if result != "rejected" {
				c.Candidates = initialNodes
				c.Node = initialNodes[i%3]
				c.Request = &pingRequest{Message: demoMessage}
			}
			switch result {
			case "success":
				c.Reply = &pingReply{Node: c.Node, Echo: demoMessage}
				c.RequestID, c.ResponseID = n, n
				if state == "OPEN" {
					state = "HALF_OPEN"
				} else {
					state = "CLOSED"
				}
			case "rpc-error":
				f.Down, c.Node = "B", "B"
			case "injected-error":
				f.Fault, c.Request.Fail, state = true, true, "OPEN"
			}
			c.After, f.Breaker.State = state, state
			f.Call = c
			x.Frames = append(x.Frames, f)
		}
		return x
	}
	var baseline []string
	for range 90 {
		baseline = append(baseline, "success")
	}
	r.Scenarios = []experiment{makeRun("baseline", baseline...), makeRun("failover", "rpc-error", "success"), makeRun("breaker", "injected-error", "rejected", "success", "success")}
	return r
}

func TestRecordingValidation(t *testing.T) {
	r := exampleRecording()
	if err := validateRecording(r); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []func(*recording){
		func(r *recording) { r.Version++ },
		func(r *recording) { r.Scenarios[0].Name = "../index" },
		func(r *recording) { r.Scenarios[0].Frames[2].Call.Number = 1 },
		func(r *recording) { r.Scenarios[1].Frames[0].Call.Request.Message = "not public" },
		func(r *recording) { r.Scenarios[2].Frames[1].Call.RequestID = 7 },
		func(r *recording) { r.Scenarios[2].Frames = r.Scenarios[2].Frames[:3] },
	} {
		v := exampleRecording()
		bad(&v)
		if validateRecording(v) == nil {
			t.Error("accepted broken recording")
		}
	}
}

func TestExportSite(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "recording.json")
	out := filepath.Join(dir, "projects", "rpcingo", "lab")
	raw, err := json.Marshal(exampleRecording())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(input, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = exportSite(input, out, true); err == nil {
		t.Fatal("released modified capture")
	}
	if err = exportSite(input, out, false); err != nil {
		t.Fatal(err)
	}
	if err = exportSite(input, out, false); err == nil {
		t.Fatal("overwrote existing output")
	}
	verifySite(t, out)
}

func verifySite(t *testing.T, out string) {
	t.Helper()
	read := func(path string) []byte {
		b, err := os.ReadFile(filepath.Join(out, path))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var m siteManifest
	if err := json.Unmarshal(read("manifest.json"), &m); err != nil {
		t.Fatal(err)
	}
	if m.Release || len(m.Scenarios) != 3 && len(m.Scenarios) != len(scenarioNames) || !bytes.Contains(read("index.html"), []byte(`data-mode="replay"`)) {
		t.Fatal("wrong entry point")
	}
	for _, path := range []string{"index.html", "mount.mjs", "web/app.js", "web/replay.js", "web/fonts/plex-mono.woff2", "data/en.json", "data/sources.json", "data/baseline.json", "data/failover.json", "data/breaker.json"} {
		if m.SHA256[path] == "" {
			t.Fatalf("missing checksum for %s", path)
		}
	}
	if !json.Valid(read("data/en.json")) || !bytes.Contains(read("mount.mjs"), []byte("export function mount(")) {
		t.Fatal("missing replay embed or invalid English messages")
	}
	for path, sum := range m.SHA256 {
		if fmt.Sprintf("%x", sha256.Sum256(read(path))) != sum {
			t.Fatalf("checksum mismatch for %s", path)
		}
	}
	var sources map[string]snippet
	if err := json.Unmarshal(read("data/sources.json"), &sources); err != nil {
		t.Fatal(err)
	}
	for id := range references {
		s := sources[id]
		if s.Code == "" || s.Line < 1 || s.Revision != "" && s.Revision != m.Revision {
			t.Fatalf("bad snippet %s", id)
		}
	}
}
