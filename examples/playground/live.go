package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	liveHost      = "kunhua.sh"
	liveAddr      = "127.0.0.1:8199"
	livePath      = "/api/rpcingo/live/"
	liveCookie    = "rpcingo_live"
	liveNodeLimit = 5
	liveSlots     = 6
	liveTTL       = 10 * time.Minute
	liveIdle      = 60 * time.Second
)

// Each slot owns distinct loopback ports, an etcd namespace, a discovery
// client and real child processes. Never reuse the slot until teardown ends.
type liveHub struct {
	ctx      context.Context
	proxied  bool
	starts   [6]time.Time
	visitors [6]string
	sources  map[string]snippet
	mu       sync.Mutex
	slots    [liveSlots]*liveSession
	wg       sync.WaitGroup
}

type liveSession struct {
	token            string
	ctx              context.Context
	cancel           context.CancelFunc
	expires, touched time.Time
	commands         [6]time.Time
	reads            [12]time.Time
	streams          int
	handler          http.Handler
	ready            chan struct{}
	done             chan struct{}
	requests         sync.RWMutex
}

func newLiveSession(parent context.Context) *liveSession {
	ctx, cancel := context.WithTimeout(parent, liveTTL)
	expires, _ := ctx.Deadline()
	return &liveSession{
		token: rand.Text(), ctx: ctx, cancel: cancel, expires: expires, touched: time.Now(),
		ready: make(chan struct{}), done: make(chan struct{}),
	}
}

// A rolling window allows consecutive edits without a mandatory delay
// between commands. Both the start and edit limits use the hub lock.
func allowLive(now time.Time, history []time.Time, window time.Duration) bool {
	if now.Sub(history[0]) < window {
		return false
	}
	copy(history, history[1:])
	history[len(history)-1] = now
	return true
}

// Caddy overwrites X-Real-IP. Keep only the last six admissions so the
// per-address check has a fixed memory cost, even if all addresses differ.
func (h *liveHub) admit(visitor string, now time.Time) bool {
	count := 0
	for i, start := range h.starts {
		if now.Sub(start) < time.Minute && h.visitors[i] == visitor {
			count++
		}
	}
	if count >= 3 || !allowLive(now, h.starts[:], time.Minute) {
		return false
	}
	copy(h.visitors[:], h.visitors[1:])
	h.visitors[len(h.visitors)-1] = visitor
	return true
}

func (h *liveHub) reserve(visitor string) *liveSession {
	if h.ctx.Err() != nil {
		return nil
	}
	for i, current := range h.slots {
		if current != nil {
			continue
		}
		if h.proxied && !h.admit(visitor, time.Now()) {
			return nil
		}
		s := newLiveSession(h.ctx)
		run := s.touched.UnixNano()
		h.slots[i] = s
		h.wg.Go(func() {
			defer func() {
				s.cancel()
				h.mu.Lock()
				h.slots[i] = nil
				h.mu.Unlock()
				close(s.done)
			}()
			err := runClusterOn(s.ctx, run, portRange(19201+i*liveNodeLimit), func(c *cluster) error {
				d := newDemo(c)
				mux := http.NewServeMux()
				d.registerAPI(mux, livePath, h.sources)
				stream := d.traffic()
				s.handler = mux
				close(s.ready)
				for range stream {
				}
				s.cancel()
				// A control request may still be inside scale or restart.
				s.requests.Lock()
				s.requests.Unlock()
				return context.Cause(c.ctx)
			})
			if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				log.Printf("live slot %d: %v", i, err)
			}
		})
		return s
	}
	return nil
}

func (h *liveHub) expireIdle(now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.slots {
		if s != nil && s.streams == 0 && now.Sub(s.touched) >= liveIdle {
			s.cancel()
		}
	}
}

func (h *liveHub) lookup(r *http.Request) *liveSession {
	c, err := r.Cookie(liveCookie)
	if err != nil {
		return nil
	}
	for _, s := range h.slots {
		if s != nil && s.token == c.Value && s.ctx.Err() == nil {
			return s
		}
	}
	return nil
}

func (h *liveHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	session := r.URL.Path == livePath+"session"
	write := r.Method == http.MethodPost || r.Method == http.MethodDelete
	origin := "http://" + r.Host
	if h.proxied {
		// Only the HTTPS site is allowed, regardless of forwarded headers.
		origin = "https://" + liveHost
		if r.Host != liveHost || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			apiError(w, 403, "invalid site")
			return
		}
	}
	origins := r.Header.Values("Origin")
	if r.URL.RawQuery != "" || len(origins) > 1 || (len(origins) == 1 && origins[0] != origin) ||
		(write && (len(origins) != 1 || r.Header.Get("X-RPCinGo") != "live")) {
		apiError(w, 403, "same-origin Live requests only")
		return
	}
	if session {
		h.session(w, r)
		return
	}
	h.mu.Lock()
	s := h.lookup(r)
	if s == nil {
		h.mu.Unlock()
		apiError(w, 401, "no active experiment")
		return
	}
	stream := r.URL.Path == livePath+"events"
	now := time.Now()
	if (stream && s.streams >= 3) || (write && !allowLive(now, s.commands[:], time.Second)) ||
		(!write && !stream && !allowLive(now, s.reads[:], time.Second)) {
		h.mu.Unlock()
		apiError(w, 429, "slow down")
		return
	}
	if stream {
		s.streams++
		defer func() {
			h.mu.Lock()
			s.streams--
			s.touched = time.Now()
			h.mu.Unlock()
		}()
	}
	s.touched = now
	h.mu.Unlock()
	s.requests.RLock()
	defer s.requests.RUnlock()
	if s.ctx.Err() != nil {
		apiError(w, 410, "expired")
		return
	}
	s.handler.ServeHTTP(w, r)
}

type liveCapacity struct {
	Used      int `json:"used"`
	Available int `json:"available"`
}

// Count reserved slots, including startup and teardown. Reading capacity
// never touches a session's idle timer or reveals other visitors' identities.
func (h *liveHub) capacity() liveCapacity {
	h.mu.Lock()
	defer h.mu.Unlock()
	used := 0
	for _, s := range h.slots {
		if s != nil {
			used++
		}
	}
	return liveCapacity{Used: used, Available: len(h.slots) - used}
}

func (h *liveHub) session(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost && r.Method != http.MethodDelete {
		apiError(w, 405, "invalid method")
		return
	}
	h.mu.Lock()
	s := h.lookup(r)
	start := r.Method == http.MethodPost && s == nil
	if start {
		s = h.reserve(r.Header.Get("X-Real-IP"))
	}
	h.mu.Unlock()
	cookie := &http.Cookie{Name: liveCookie, Path: livePath, Secure: h.proxied, HttpOnly: true, SameSite: http.SameSiteStrictMode}
	if r.Method == http.MethodDelete {
		if s != nil {
			s.cancel()
			select {
			case <-s.done:
			case <-r.Context().Done():
				return
			}
		}
		cookie.MaxAge = -1
		http.SetCookie(w, cookie)
		w.WriteHeader(204)
		return
	}
	if s == nil {
		if start {
			w.WriteHeader(http.StatusTooManyRequests)
			json.NewEncoder(w).Encode(map[string]any{"error": "cluster unavailable", "capacity": h.capacity()})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"active": false, "capacity": h.capacity()})
		return
	}
	if start {
		select {
		case <-s.ready:
		case <-s.done:
			apiError(w, 503, "cluster startup failed")
			return
		case <-time.After(18 * time.Second):
			s.cancel()
			apiError(w, 503, "cluster startup timed out")
			return
		case <-r.Context().Done():
			s.cancel()
			return
		}
		cookie.Value = s.token
		cookie.MaxAge = int(liveTTL.Seconds())
		http.SetCookie(w, cookie)
	}
	json.NewEncoder(w).Encode(map[string]any{"active": true, "capacity": h.capacity(), "seconds": (time.Until(s.expires) + time.Second - 1) / time.Second, "maxNodes": liveNodeLimit})
}

func (h *liveHub) routes(root string) http.Handler {
	mux := http.NewServeMux()
	for _, method := range []string{"GET", "POST", "DELETE"} {
		mux.Handle(method+" "+livePath, h)
	}
	if !h.proxied {
		mux.Handle("GET /", http.FileServer(http.Dir(root)))
		return localOnly(liveAddr, mux)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

// The isolated pod has no external network. Only its proxy socket crosses
// the namespace boundary. Local previews continue to use loopback.
func liveListener(socket string) (net.Listener, error) {
	if socket == "" {
		return net.Listen("tcp", liveAddr)
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socket, 0660); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

func serveLive(ctx context.Context, root string) error {
	if root != "" {
		if _, err := os.Stat(filepath.Join(root, "projects/rpcingo/live/index.html")); err != nil {
			return fmt.Errorf("expected a kunhua.sh export with the Live page: %w", err)
		}
	}
	var socket string
	if root == "" {
		socket = os.Getenv("RPCINGO_LIVE_SOCKET")
	}
	l, err := liveListener(socket)
	if err != nil {
		return err
	}
	defer l.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	h := &liveHub{ctx: ctx, sources: loadSources(), proxied: root == ""}
	srv := &http.Server{Handler: h.routes(root), MaxHeaderBytes: 16 << 10, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				srv.Close()
				return
			case now := <-ticker.C:
				h.expireIdle(now)
			}
		}
	}()
	if h.proxied {
		log.Printf("RPCinGo Live API for https://%s%s on %s", liveHost, livePath, l.Addr())
	} else {
		log.Printf("RPCinGo Live: http://%s/projects/rpcingo/live/", liveAddr)
	}
	err = srv.Serve(l)
	cancel()
	// Synchronize with the final reservation before waiting for all slots.
	h.mu.Lock()
	h.mu.Unlock()
	h.wg.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
