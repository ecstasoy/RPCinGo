package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"RPCinGo/pkg/circuitbreaker"
)

func testDemo(t *testing.T) *demo {
	t.Helper()
	c := &cluster{ctx: t.Context(), picker: &recordingBalancer{}}
	c.ready.Store(true)
	return newDemo(c)
}

func post(t *testing.T, h http.Handler, path, body string, want int) snapshot {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "http://"+listenAddr+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	r.Header.Set("Origin", "http://"+listenAddr)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s: got %d, want %d: %s", path, body, w.Code, want, w.Body)
	}
	var v snapshot
	if want == http.StatusAccepted {
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
	}
	return v
}

func TestPlaygroundAssets(t *testing.T) {
	h := testDemo(t).handler()
	for _, tc := range []struct{ path, mime, content string }{
		{"/", "text/html", `src="web/app.js"`},
		{"/web/app.js", "javascript", `new EventSource("api/events")`},
		{"/web/replay.js", "javascript", "manifest.json"},
		{"/web/lab.js", "javascript", "showTrace"},
		{"/web/lab.css", "text/css", ".stage"},
		{"/api/sources", "application/json", "pkg/client/client.go"},
		{"/web/style.css", "text/css", ".topology"},
		{"/web/logo.svg", "image/svg+xml", "<svg"},
	} {
		r := httptest.NewRequest(http.MethodGet, "http://"+listenAddr+tc.path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		mime := w.Header().Get("Content-Type")
		if w.Code != http.StatusOK || !strings.Contains(mime, tc.mime) || !strings.Contains(w.Body.String(), tc.content) {
			t.Errorf("%s: unexpected asset (status %d, content type %q)", tc.path, w.Code, mime)
		}
	}
}

func TestControl(t *testing.T) {
	d := testDemo(t)
	h := d.handler()
	post(t, h, "/api/fault", `{"enabled":true}`, 409)
	for _, target := range []bool{false, true} {
		body := fmt.Sprintf(`{"running":%t}`, target)
		first := post(t, h, "/api/traffic", body, 202)
		again := post(t, h, "/api/traffic", body, 202)
		if first.Running != target || again.Running != target || len(first.Events) != len(again.Events) {
			t.Fatal("traffic command not idempotent")
		}
	}
	d.last.stable = true
	v := post(t, h, "/api/fault", `{"enabled":true}`, 202)
	if !v.Fault || v.CanPause || v.CanInject {
		t.Fatal("injection left controls enabled")
	}
	post(t, h, "/api/traffic", `{"running":false}`, 409)
	post(t, h, "/api/nodes/B", `{"running":false}`, 409)
	d.last.state = circuitbreaker.StateOpen
	v = post(t, h, "/api/fault", `{"enabled":false}`, 202)
	if v.Fault || v.Breaker.State != "OPEN" {
		t.Fatal("clear must not close the breaker")
	}
	post(t, h, "/api/traffic", `{"running":false}`, 409)
	done := make(chan struct{})
	close(done)
	d.c.children = map[string]*child{"B": {done: done}}
	post(t, h, "/api/nodes/B", `{"running":true}`, 409)
	post(t, h, "/api/nodes/B", `{"running":false}`, 202)
	post(t, h, "/api/traffic", `{"running":false}`, 409)
}

func TestInvalidControls(t *testing.T) {
	d := testDemo(t)
	h := d.handler()
	for _, body := range []string{"", `{}`, `null`, `{"enabled":false}`, `{"running":null}`, `{"running":"false"}`, `{"running":false,"pid":1}`, `{"running":false,"running":false}`, `{"running":false}{}`, `{"running":false}` + strings.Repeat(" ", 1024)} {
		post(t, h, "/api/traffic", body, 400)
	}
	post(t, h, "/api/traffic?pid=1", `{"running":false}`, 400)
	post(t, h, "/api/nodes/ZZ", `{"running":false}`, 404)
	for _, tc := range []struct {
		host, origin, media string
		status              int
	}{
		{"other.example", "http://other.example", "application/json", 403},
		{listenAddr, "https://other.example", "application/json", 403},
		{listenAddr, "null", "application/json", 403},
		{listenAddr, "", "text/plain", 400},
	} {
		r := httptest.NewRequest("POST", "http://"+tc.host+"/api/traffic", strings.NewReader(`{"running":false}`))
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		r.Header.Set("Content-Type", tc.media)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%+v: got %d", tc, w.Code)
		}
	}
	if !d.snapshot().Running {
		t.Fatal("invalid command affected traffic")
	}
}

func TestRollingSnapshot(t *testing.T) {
	d := testDemo(t)
	now := time.Now()
	d.add(now.Add(-window), sample{selected: "C"})
	d.add(now, sample{selected: "A"})
	d.add(now, sample{selected: "B", err: errors.New("failed")})
	d.add(now, sample{rejected: true, err: circuitbreaker.ErrCircuitOpen, transitions: []circuitbreaker.State{circuitbreaker.StateHalfOpen, circuitbreaker.StateOpen}})
	d.last.registered = nil
	v := d.view(now)
	if v.Traffic != (trafficState{Success: 1, Failed: 1, Rejected: 1, AttemptsPerSecond: 2.0 / 3}) || v.Nodes[0].Success != 1 || v.Nodes[1].Success != 0 || v.Nodes[2].Picks != 0 || *v.Nodes[1].Share != .5 || v.Nodes[1].Registered != nil {
		t.Fatalf("invalid window: %+v", v)
	}
	n := len(v.Events)
	if v.Events[n-2].Message != "HALF_OPEN" || v.Events[n-1].Message != "OPEN" {
		t.Fatalf("lost transition: %v", v.Events)
	}
	for i := range 60 {
		d.record(now, "control", fmt.Sprint(i))
	}
	expired := d.view(now.Add(window))
	if expired.Traffic != (trafficState{}) || expired.Nodes[0].Share != nil || len(expired.Events) != 50 || expired.Events[0].Message != "10" || v.Events[n-1].Message != "OPEN" {
		t.Fatal("expired samples or event history incorrect")
	}
}

func subscribe(t *testing.T, server *httptest.Server) (func() snapshot, func()) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "GET", server.URL+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = listenAddr
	client := server.Client()
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		resp.Body.Close()
		t.Fatalf("SSE: %v", resp.Status)
	}
	scanner := bufio.NewScanner(resp.Body)
	return func() snapshot {
		t.Helper()
		var v snapshot
		for scanner.Scan() {
			if data, ok := strings.CutPrefix(scanner.Text(), "data: "); ok {
				if err := json.Unmarshal([]byte(data), &v); err != nil {
					t.Fatal(err)
				}
				return v
			}
		}
		t.Fatalf("stream ended: %v", scanner.Err())
		return v
	}, func() { resp.Body.Close() }
}

func TestSSEReconnect(t *testing.T) {
	d := testDemo(t)
	h := d.handler()
	server := httptest.NewServer(h)
	defer server.Close()
	server.Client().Timeout = 3 * time.Second
	first, closeFirst := subscribe(t, server)
	defer closeFirst()
	a := first()
	second, closeSecond := subscribe(t, server)
	defer closeSecond()
	b := second()
	if !a.Running || !b.Running || !a.Ready {
		t.Fatal("missing initial snapshot")
	}
	closeFirst()
	post(t, h, "/api/traffic", `{"running":false}`, 202)
	c := second()
	if c.Running || c.Seq <= b.Seq {
		t.Fatal("second subscriber missed pause")
	}
	again, closeAgain := subscribe(t, server)
	defer closeAgain()
	v := again()
	if v.Running || v.Seq <= c.Seq || len(v.Events) != 2 {
		t.Fatalf("stale reconnect: %+v", v)
	}
}

type blockedWriter struct {
	*httptest.ResponseRecorder
	entered, release chan struct{}
}

func (w *blockedWriter) Write(b []byte) (int, error) {
	close(w.entered)
	<-w.release
	return 0, context.Canceled
}

func TestBlockedSSEWriter(t *testing.T) {
	d := testDemo(t)
	w := &blockedWriter{httptest.NewRecorder(), make(chan struct{}), make(chan struct{})}
	defer close(w.release)
	go d.handler().ServeHTTP(w, httptest.NewRequest("GET", "http://"+listenAddr+"/api/events", nil))
	select {
	case <-w.entered:
	case <-time.After(time.Second):
		t.Fatal("no initial SSE frame")
	}
	done := make(chan error, 1)
	go func() { done <- d.command("pause") }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked SSE writer stalled control")
	}
}
