package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func liveRequest(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, "http://"+liveAddr+livePath+path, strings.NewReader(body))
	r.Header.Set("Origin", "http://"+liveAddr)
	r.Header.Set("X-RPCinGo", "live")
	r.Header.Set("Content-Type", "application/json")
	return r
}

func TestLiveAccess(t *testing.T) {
	h := localOnly(liveAddr, &liveHub{ctx: t.Context()})
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "session", 200}, {"GET", "state", 401}, {"GET", "events", 401}, {"POST", "scale", 401},
		{"POST", "nodes/B", 401}, {"GET", "state?session=1", 403}, {"PUT", "session", 405},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, liveRequest(tc.method, tc.path, ""))
		if w.Code != tc.status {
			t.Fatalf("%s %s: %d", tc.method, tc.path, w.Code)
		}
	}
	for _, field := range []string{"Origin", "X-RPCinGo", "Host", "Sec-Fetch-Site"} {
		r := liveRequest("POST", "session", "")
		if field == "Host" {
			r.Host = "example.org"
		} else if field == "Sec-Fetch-Site" {
			r.Header.Set(field, "cross-site")
		} else {
			r.Header.Del(field)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal(field, w.Code)
		}
	}
}

func TestLiveIdleAndLimits(t *testing.T) {
	h := &liveHub{ctx: t.Context()}
	for i := range h.slots {
		ctx, cancel := context.WithCancel(h.ctx)
		t.Cleanup(cancel)
		h.slots[i] = &liveSession{ctx: ctx, cancel: cancel, touched: time.Now(), streams: i}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, liveRequest("POST", "session", ""))
	if w.Code != 429 {
		t.Fatal(w.Code)
	}
	h.expireIdle(time.Now().Add(liveIdle + time.Second))
	if h.slots[0].ctx.Err() == nil || h.slots[1].ctx.Err() != nil {
		t.Fatal("idle expiry affected the wrong session")
	}
	d := testDemo(t)
	d.c.ports = 19201
	if d.scale(liveNodeLimit+1) != errInvalid {
		t.Fatal("sandbox size limit missing")
	}
}

func TestLiveAbsoluteExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newLiveSession(t.Context())
		defer s.cancel()
		h := &liveHub{ctx: t.Context()}
		h.slots[0] = s
		s.streams = 1
		r := liveRequest("GET", "state", "")
		r.AddCookie(&http.Cookie{Name: liveCookie, Value: s.token})
		time.Sleep(liveTTL - time.Second)
		if h.lookup(r) != s {
			t.Fatal("active session ended early")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if h.lookup(r) != nil || s.ctx.Err() != context.DeadlineExceeded {
			t.Fatal("an open stream must not extend the hard deadline")
		}
	})
}

func TestLiveCommandLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newLiveSession(t.Context())
		defer s.cancel()
		h := &liveHub{ctx: t.Context()}
		h.slots[0] = s
		s.handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(202) })
		command := func(want int) {
			t.Helper()
			r := liveRequest("POST", "settings", "")
			r.AddCookie(&http.Cookie{Name: liveCookie, Value: s.token})
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != want {
				t.Fatalf("status %d, want %d", w.Code, want)
			}
		}
		for range 6 {
			command(202)
		}
		command(429)
		time.Sleep(time.Second)
		command(202)
	})
}

func TestLiveProxy(t *testing.T) {
	h := &liveHub{ctx: t.Context(), proxied: true}
	handler := h.routes("")
	const origin = "https://" + liveHost
	request := func(method, path, host, from string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := liveRequest(method, path, "")
		r.Host = host
		r.Header.Set("Origin", from)
		r.Header.Set("X-Forwarded-Host", liveHost)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s from %s: %d, want %d", method, path, from, w.Code, want)
		}
		return w
	}
	w := request("GET", "session", liveHost, origin, 200)
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("cacheable session")
	}
	request("POST", "session", liveAddr, origin, 403)
	request("POST", "session", liveHost, "http://"+liveHost, 403)
	request("GET", "session", liveHost, "https://example.org", 403)
	w = request("DELETE", "session", liveHost, origin, 204)
	if cookies := w.Result().Cookies(); len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly {
		t.Fatal("expected a secure session cookie")
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", origin+"/", nil))
	if w.Code != 404 {
		t.Fatal("API mode must never serve files")
	}
	for i := range h.starts {
		h.starts[i] = time.Now()
	}
	request("POST", "session", liveHost, origin, 429)
}

func TestLiveAdmission(t *testing.T) {
	h := &liveHub{}
	now := time.Now()
	for range 3 {
		if !h.admit("visitor A", now) {
			t.Fatal("first three visits should fit")
		}
	}
	if h.admit("visitor A", now) {
		t.Fatal("per-address limit missing")
	}
	for range 3 {
		if !h.admit("visitor B", now) {
			t.Fatal("A consumed B's allowance")
		}
	}
	if h.admit("visitor C", now) || !h.admit("visitor A", now.Add(time.Minute)) {
		t.Fatal("global limit or window reset failed")
	}
}

func TestLiveSocket(t *testing.T) {
	t.Chdir(t.TempDir())
	const path = "live.sock"
	l, err := liveListener(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	info, err := os.Stat(path)
	if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0660 {
		t.Fatal("wrong socket type or permissions", err)
	}
	if second, err := liveListener(path); err == nil {
		second.Close()
		t.Fatal("replaced a running listener")
	}
}

func TestLiveCapacity(t *testing.T) {
	h := &liveHub{ctx: t.Context()}
	check := func(method string, cookie *http.Cookie, status, used int) {
		t.Helper()
		r := liveRequest(method, "session", "")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var got struct {
			Active   bool         `json:"active"`
			Capacity liveCapacity `json:"capacity"`
		}
		if w.Code != status || json.Unmarshal(w.Body.Bytes(), &got) != nil ||
			got.Active != (cookie != nil) || got.Capacity != (liveCapacity{Used: used, Available: liveSlots - used}) {
			t.Fatalf("unexpected status %d or capacity %s", w.Code, w.Body)
		}
		for _, s := range h.slots {
			if s != nil && strings.Contains(w.Body.String(), s.token) {
				t.Fatal("leaked a token")
			}
		}
	}
	check("GET", nil, 200, 0)
	s := newLiveSession(t.Context())
	defer s.cancel()
	h.slots[0] = s
	s.streams = 3
	touched := s.touched
	check("GET", nil, 200, 1)
	check("GET", &http.Cookie{Name: liveCookie, Value: s.token}, 200, 1)
	if s.touched != touched || s.streams != 3 {
		t.Fatal("poll changed session activity")
	}
	for i := 1; i < liveSlots; i++ {
		h.slots[i] = newLiveSession(t.Context())
		t.Cleanup(h.slots[i].cancel)
	}
	check("GET", nil, 200, liveSlots)
	check("POST", nil, 429, liveSlots)
	s.cancel()
	check("GET", nil, 200, liveSlots)
	h.slots[0] = nil
	check("GET", nil, 200, liveSlots-1)
}
