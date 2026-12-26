package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"RPCinGo/pkg/loadbalancer"
)

type scenarioIndex struct {
	Size  int    `json:"size,omitempty"`
	Name  string `json:"name"`
	Calls int    `json:"calls"`
}

type siteManifest struct {
	Version        int               `json:"version"`
	Revision       string            `json:"revision"`
	RecordedAt     time.Time         `json:"recordedAt"`
	Modified       bool              `json:"modified"`
	RevisionSource string            `json:"revisionSource"`
	Release        bool              `json:"release"`
	Scenarios      []scenarioIndex   `json:"scenarios"`
	SHA256         map[string]string `json:"sha256"`
}

var commitID = regexp.MustCompile("^[0-9a-f]{40}$")

func validateRecording(r recording) error {
	names := scenarioNames
	if r.Version == 1 {
		names = names[:3]
	}
	sizes := replaySizes[:1]
	if r.Version == 3 {
		sizes = replaySizes
	}
	if (r.Version < 1 || r.Version > 3) || !commitID.MatchString(r.Revision) || r.RecordedAt.IsZero() ||
		r.Method != service+".Ping" || r.WindowSeconds != 3 || len(r.Scenarios) != len(names)*len(sizes) {
		return fmt.Errorf("expected a complete Playground recording")
	}
	for i, x := range r.Scenarios {
		name := names[i%len(names)]
		size := sizes[i/len(names)]
		members := nodeIDs[:size]
		if r.Version == 3 && x.Size != size || r.Version < 3 && x.Size != 0 {
			return fmt.Errorf("invalid cluster size for %s", name)
		}
		if x.Name != name || x.Algorithm != policies[name] || x.Rate < 1 || len(x.Frames) == 0 {
			return fmt.Errorf("invalid scenario %s", name)
		}
		if r.Version >= 2 {
			if err := validatePolicy(x, members); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
		var last, eventAt int64
		var hadFailure, rejected, probed bool
		for j, f := range x.Frames {
			c := f.Call
			if name != "hash" && (c.Key != "" || c.Position != 0) {
				return fmt.Errorf("unexpected affinity data")
			}
			if c.Number != uint64(j+1) || c.StartUS < last || c.Micros < 0 || c.StartUS+c.Micros > f.AtUS ||
				f.Breaker.State != c.After || len(f.Nodes) != size {
				return fmt.Errorf("invalid %s frame %d", name, j+1)
			}
			for _, e := range f.Events {
				if e.AtUS < eventAt || e.AtUS > f.AtUS {
					return fmt.Errorf("invalid %s event time", name)
				}
				if !validRecordedEvent(e.Kind, e.Message, members) {
					return fmt.Errorf("invalid %s event", name)
				}
				eventAt = e.AtUS
			}
			for k, node := range f.Nodes {
				if node.Name != members[k] {
					return fmt.Errorf("invalid node label")
				}
			}
			if f.Down != "" && f.Down != "B" || f.PickAtUS > f.AtUS || f.RegistryAtUS > f.AtUS ||
				(c.After != "OPEN" && c.After != "HALF_OPEN" && c.After != "CLOSED") {
				return fmt.Errorf("invalid %s state", name)
			}
			if j > 0 && c.Before != x.Frames[j-1].Call.After {
				return fmt.Errorf("inconsistent breaker history")
			}
			last = f.AtUS
			switch c.Outcome {
			case "rejected":
				rejected = true
				if name != "breaker" || c.After != "OPEN" || c.Request != nil || c.Reply != nil || c.Node != "" || c.RequestID != 0 || c.ResponseID != 0 || len(c.Candidates) > 0 {
					return fmt.Errorf("rejected call with wire data")
				}
			case "success", "injected-error", "rpc-error":
				for _, node := range c.Candidates {
					if !slices.Contains(members, node) {
						return fmt.Errorf("invalid candidate label")
					}
				}
				if c.Outcome == "rpc-error" && (name != "failover" || f.Down != "B" || c.Node != "B") ||
					c.Outcome == "injected-error" && (name != "breaker" || !f.Fault) {
					return fmt.Errorf("unexpected failure in %s", name)
				}
				hadFailure = hadFailure || c.Outcome != "success"
				probed = probed || (c.After == "HALF_OPEN" && c.Outcome == "success")
				if c.Request == nil || *c.Request != (pingRequest{Message: demoMessage, Fail: f.Fault}) || !slices.Contains(c.Candidates, c.Node) ||
					(c.Outcome == "success") != (c.Reply != nil) ||
					(c.Reply != nil && (c.Reply.Echo != demoMessage || c.Reply.Node != c.Node || c.RequestID == 0 || c.RequestID != c.ResponseID)) {
					return fmt.Errorf("invalid %s request %d", name, c.Number)
				}
			default:
				return fmt.Errorf("unknown request outcome")
			}
		}
		end := x.Frames[len(x.Frames)-1]
		if end.Fault || name != "hash" && end.Down != "" || end.Call.After != "CLOSED" || end.Call.Outcome != "success" ||
			name == "baseline" && len(x.Frames) != sampleSize(size) ||
			name == "failover" && (!hadFailure || end.Call.Node != "B") ||
			name == "breaker" && (!hadFailure || !rejected || !probed) {
			return fmt.Errorf("incomplete %s recording", name)
		}
	}
	return nil
}

// Discovery order is part of the trace, but membership is independent of it.
func sameCandidates(got, want membership) bool {
	if len(got) != len(want) {
		return false
	}
	var present [maxNodes]bool
	for _, name := range got {
		i, ok := nodeIndex[name]
		if !ok || present[i] {
			return false
		}
		present[i] = true
	}
	for _, name := range want {
		if !present[nodeIndex[name]] {
			return false
		}
	}
	return true
}

// Validate comparisons against the observations, including the real ring.
// Random picks have no quota. A sample need not be exactly uniform.
func validatePolicy(x experiment, members membership) error {
	size := len(members)
	comparisonCalls := sampleSize(size)
	keyCount := comparisonCalls / 3
	if x.Name != "hash" && len(x.Ring) != 0 || x.Name != "weighted" && x.Weights != "" {
		return fmt.Errorf("unexpected policy metadata")
	}
	if x.Name == "failover" || x.Name == "breaker" {
		return nil
	}
	if x.Rate != 30 || len(x.Frames) < comparisonCalls || x.Name != "hash" && len(x.Frames) != comparisonCalls {
		return fmt.Errorf("incomplete comparison")
	}
	counts := make([]int, size)
	for _, f := range x.Frames[:comparisonCalls] {
		c := f.Call
		if f.Down != "" || f.Fault || c.Outcome != "success" || !slices.Contains(members, c.Node) || !sameCandidates(c.Candidates, members) {
			return fmt.Errorf("invalid comparison sample")
		}
		counts[nodeIndex[c.Node]]++
	}
	switch x.Name {
	case "baseline":
		for _, n := range counts {
			if n != comparisonCalls/size {
				return fmt.Errorf("uneven rotation")
			}
		}
	case "weighted":
		if x.Weights != weightsFor(size) {
			return fmt.Errorf("invalid weights")
		}
		for i, n := range counts {
			if n != int(x.Weights[i]-'0')*comparisonCalls/(size*2) {
				return fmt.Errorf("invalid weighted rotation")
			}
		}
	case "hash":
		if len(x.Ring) == 0 || len(x.Frames) <= comparisonCalls+keyCount || counts[1] == 0 {
			return fmt.Errorf("missing remapping evidence")
		}
		for i, p := range x.Ring {
			if !slices.Contains(members, p.Node) || i > 0 && p.Position <= x.Ring[i-1].Position {
				return fmt.Errorf("invalid ring")
			}
		}
		survivors := slices.Concat(members[:1], members[2:])
		for i, f := range x.Frames {
			c := f.Call
			if !isDemoKey(c.Key) || c.Position != loadbalancer.HashPosition(c.Key) || c.Outcome != "success" {
				return fmt.Errorf("invalid affinity probe")
			}
			if i < comparisonCalls && c.Key != demoKey(i%keyCount) {
				return fmt.Errorf("unexpected key order")
			}
			if i >= comparisonCalls && i < len(x.Frames)-keyCount &&
				(f.Down != "B" || c.Key != x.Frames[comparisonCalls].Call.Key || !sameCandidates(c.Candidates, members) && !sameCandidates(c.Candidates, survivors)) {
				return fmt.Errorf("invalid waiting probe")
			}
			if i >= len(x.Frames)-keyCount && (c.Key != demoKey(i-len(x.Frames)+keyCount) || f.Down != "B" || !sameCandidates(c.Candidates, survivors)) {
				return fmt.Errorf("invalid remapping")
			}
			// Walk clockwise to the next surviving virtual node, including wraparound.
			first, _ := slices.BinarySearchFunc(x.Ring, c.Position, func(p ringPoint, pos uint32) int { return cmp.Compare(p.Position, pos) })
			first %= len(x.Ring)
			if !slices.Contains(c.Candidates, "B") {
				for hops := 0; hops < len(x.Ring) && x.Ring[first].Node == "B"; hops++ {
					first = (first + 1) % len(x.Ring)
				}
			}
			if c.Node != x.Ring[first].Node {
				return fmt.Errorf("ring disagrees with call %d", c.Number)
			}
		}
	}
	return nil
}

func checkRelease(r recording, sources map[string]snippet) error {
	var local recording
	if err := local.sourceVersion(context.Background()); err != nil {
		return err
	}
	if r.Modified || local.Modified || r.Revision != local.Revision {
		return fmt.Errorf("release requires a clean checkout and a clean recording of the same commit")
	}
	for id, s := range sources {
		if s.Revision != r.Revision {
			return fmt.Errorf("source mismatch for %s", id)
		}
	}
	// Public reachability matters even when the local Git history is complete.
	client := http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get("https://api.github.com/repos/ecstasoy/RPCinGo/commits/" + r.Revision)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var info struct {
		SHA string `json:"sha"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&info) != nil || info.SHA != r.Revision {
		return fmt.Errorf("cannot verify public GitHub revision %s (%s)", r.Revision, resp.Status)
	}
	return nil
}

func exportSite(input, out string, release bool) error {
	raw, err := os.ReadFile(input)
	if err != nil {
		return err
	}
	var r recording
	if err = json.Unmarshal(raw, &r); err != nil {
		return err
	}
	if err = validateRecording(r); err != nil {
		return err
	}
	sources := loadSources()
	for id, s := range sources {
		if s.Code == "" || s.Line < 1 {
			return fmt.Errorf("cannot extract source %s", id)
		}
		if s.Revision != r.Revision {
			s.Revision = ""
			sources[id] = s
		}
	}
	if release {
		if err = checkRelease(r, sources); err != nil {
			return err
		}
	}
	if _, err = os.Lstat(out); err == nil {
		return fmt.Errorf("output %s already exists, choose a new directory", out)
	} else if !os.IsNotExist(err) {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(out), 0755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(out), ".replay-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	m := siteManifest{Version: r.Version, Revision: r.Revision, RecordedAt: r.RecordedAt, Modified: r.Modified, RevisionSource: r.RevisionSource, Release: release, SHA256: map[string]string{}}
	write := func(path string, b []byte) error {
		target := filepath.Join(tmp, path)
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		m.SHA256[path] = fmt.Sprintf("%x", sha256.Sum256(b))
		return os.WriteFile(target, b, 0644)
	}
	writeJSON := func(path string, v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return write(path, b)
	}
	err = fs.WalkDir(web, "web", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := web.ReadFile(path)
		if err != nil {
			return err
		}
		if path == "web/index.html" {
			path = "index.html"
			if !bytes.Contains(b, []byte(`data-mode="live"`)) {
				return fmt.Errorf("missing replay mode switch")
			}
			b = bytes.Replace(b, []byte(`data-mode="live"`), []byte(`data-mode="replay"`), 1)
		}
		return write(path, b)
	})
	if err != nil {
		return err
	}
	for _, x := range r.Scenarios {
		m.Scenarios = append(m.Scenarios, scenarioIndex{x.Size, x.Name, len(x.Frames)})
		file := x.Name
		if x.Size > 3 {
			file += fmt.Sprintf("-%d", x.Size)
		}
		if err = writeJSON("data/"+file+".json", x); err != nil {
			return err
		}
	}
	if err = writeJSON("data/sources.json", sources); err != nil {
		return err
	}
	module, err := replayModule()
	if err != nil {
		return err
	}
	if err = write("mount.mjs", module); err != nil {
		return err
	}
	if err = write("data/en.json", englishMessages); err != nil {
		return err
	}
	if err = writeJSON("manifest.json", m); err != nil {
		return err
	}
	if err = os.Chmod(tmp, 0755); err != nil {
		return err
	}
	return os.Rename(tmp, out)
}
