//go:build integration

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLiveIndependentClusters(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	h := &liveHub{ctx: ctx}
	defer func() { cancel(); h.wg.Wait() }()
	send := func(cookie *http.Cookie, method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := liveRequest(method, path, body)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s got %d, expected %d: %.100s", method, path, w.Code, want, w.Body.String())
		}
		return w
	}
	create := func() *http.Cookie {
		w := send(nil, "POST", "session", "", 200)
		return w.Result().Cookies()[0]
	}
	state := func(c *http.Cookie) snapshot {
		t.Helper()
		w := send(c, "GET", "state", "", 200)
		var v snapshot
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	waitFor := func(c *http.Cookie, pred func(snapshot) bool) snapshot {
		t.Helper()
		for end := time.Now().Add(14 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
			if v := state(c); pred(v) {
				return v
			}
		}
		t.Fatal("timed out waiting for cluster")
		return snapshot{}
	}
	var guests [liveSlots]*http.Cookie
	seen := map[string]bool{}
	for i := range guests {
		c := create()
		if seen[c.Value] || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
			t.Fatal("invalid session cookies")
		}
		seen[c.Value] = true
		guests[i] = c
	}
	a, b := guests[0], guests[1]
	send(nil, "POST", "session", "", 429)
	full := func(v snapshot) bool { return v.CanInject && len(v.Traces) > 0 }
	for _, guest := range guests[2:] {
		waitFor(guest, full)
		send(guest, "POST", "scale", `{"count":5}`, 202)
	}
	for _, guest := range guests[2:] {
		v := waitFor(guest, full)
		if len(v.Nodes) != liveNodeLimit || !v.Nodes[liveNodeLimit-1].Candidate {
			t.Fatal("cluster could not use its full port range")
		}
	}
	x, y := waitFor(a, full), waitFor(b, full)
	if x.Session == y.Session || x.Traces[0].Endpoint != "" || y.Traces[0].Endpoint != "" {
		t.Fatal("session overlap or leaked loopback address")
	}
	cfg := y.Settings
	cfg.Algorithm = "consistent-hash"
	cfg.Users = 100
	data, _ := json.Marshal(cfg)
	send(b, "POST", "settings", string(data), 202)
	waitFor(b, func(v snapshot) bool {
		keys := map[string]bool{}
		for _, trace := range v.Traces {
			if trace.Key != "" {
				keys[trace.Key] = true
			}
		}
		return len(keys) > 1
	})
	send(a, "POST", "nodes/B", `{"running":false}`, 202)
	waitFor(a, func(v snapshot) bool { return v.CanRestart })
	if v := state(b); v.Down != "" || v.Traffic.Failed != 0 || !v.Nodes[1].Running || v.Traces[0].Number <= y.Traces[0].Number {
		t.Fatal("second cluster disturbed by first")
	}
	send(a, "POST", "nodes/B", `{"running":true}`, 202)
	waitFor(a, full)
	send(a, "DELETE", "session", "", 204)
	send(a, "GET", "state", "", 401)
	if v := state(b); v.Session != y.Session || !v.CanInject {
		t.Fatal("second cluster disturbed during cleanup")
	}
	for _, guest := range guests[2:] {
		if v := state(guest); v.Down != "" || len(v.Nodes) != liveNodeLimit {
			t.Fatal("another guest lost a node")
		}
	}
	// No EventSource is attached. Reap B and only return its slot once
	// all children have exited. A fresh visitor must get a fresh cluster.
	h.mu.Lock()
	done := h.slots[1].done
	h.mu.Unlock()
	h.expireIdle(time.Now().Add(liveIdle + time.Second))
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("idle cluster did not shut down")
	}
	send(b, "GET", "state", "", 401)
	c := create()
	if v := state(c); v.Session == x.Session || v.Session == y.Session || v.Settings.Algorithm != "round-robin" {
		t.Fatal("new cluster inherited old session state")
	}
	send(c, "DELETE", "session", "", 204)
}
