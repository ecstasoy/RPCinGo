package main

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"strings"
	"time"
)

//go:embed web
var web embed.FS

const listenAddr = "127.0.0.1:8090"

func (d *demo) serveHTTP() error {
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: d.handler(), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
	d.c.wg.Go(func() {
		<-d.c.ctx.Done()
		srv.Close()
	})
	d.c.wg.Go(func() {
		if err := srv.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			d.c.cancel(err)
		}
	})
	log.Printf("RPCinGo: http://%s/", listenAddr)
	return nil
}

func (d *demo) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, web, "web/index.html")
	})
	mux.Handle("GET /web/", http.FileServerFS(web))
	d.registerAPI(mux, "/api/", loadSources())
	return localOnly(listenAddr, mux)
}

func (d *demo) registerAPI(mux *http.ServeMux, prefix string, sources map[string]snippet) {
	mux.HandleFunc("GET "+prefix+"state", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(d.snapshot())
	})
	mux.HandleFunc("GET "+prefix+"events", d.eventsStream)
	mux.HandleFunc("POST "+prefix+"traffic", d.control("running", "start", "pause"))
	for _, name := range nodeIDs {
		mux.HandleFunc("POST "+prefix+"nodes/"+name, d.control("running", "restart", "kill"))
	}
	mux.HandleFunc("POST "+prefix+"once", d.control("send", "once", ""))
	mux.HandleFunc("POST "+prefix+"settings", d.experiment)
	mux.HandleFunc("POST "+prefix+"scale", d.experiment)
	mux.HandleFunc("GET "+prefix+"sources", func(w http.ResponseWriter, r *http.Request) { json.NewEncoder(w).Encode(sources) })
	mux.HandleFunc("POST "+prefix+"fault", d.control("enabled", "inject", "clear"))
}

func localOnly(address string, mux http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Content-Type", "application/json")
		}
		if address == listenAddr {
			w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		} else {
			w.Header().Set("Content-Security-Policy", "object-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		origins := r.Header.Values("Origin")
		if (r.Host != address && r.Host != strings.Replace(address, "127.0.0.1", "localhost", 1)) || len(origins) > 1 ||
			(len(origins) == 1 && origins[0] != "http://"+r.Host) || (r.Header.Get("Sec-Fetch-Site") == "cross-site" && (address == listenAddr || strings.HasPrefix(r.URL.Path, "/api/"))) {
			apiError(w, http.StatusForbidden, "only local same-origin requests are allowed")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func apiError(w http.ResponseWriter, status int, message string) {
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}

// Accept exactly one boolean member, including rejecting duplicate keys.
func readTarget(body io.Reader, field string) (bool, bool) {
	dec := json.NewDecoder(body)
	for _, want := range []any{json.Delim('{'), field} {
		if token, err := dec.Token(); err != nil || token != want {
			return false, false
		}
	}
	value, err := dec.Token()
	enabled, ok := value.(bool)
	if err != nil || !ok {
		return false, false
	}
	if token, err := dec.Token(); err != nil || token != json.Delim('}') {
		return false, false
	}
	_, err = dec.Token()
	return enabled, err == io.EOF
}

func (d *demo) control(field, on, off string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" || r.URL.RawQuery != "" {
			apiError(w, http.StatusBadRequest, "expected application/json and no query parameters")
			return
		}
		target, ok := readTarget(http.MaxBytesReader(w, r.Body, 1024), field)
		if !ok {
			apiError(w, http.StatusBadRequest, "expected a single boolean field: "+field)
			return
		}
		action := off
		if target {
			action = on
		}
		if action == "" {
			apiError(w, 400, "expected send=true")
			return
		}
		d.respond(w, func() error {
			if strings.Contains(r.URL.Path, "/nodes/") {
				return d.process(r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:], target)
			}
			return d.apply(action)
		})
	}
}

func (d *demo) experiment(w http.ResponseWriter, r *http.Request) {
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var cfg settings
	var scale struct {
		Count int `json:"count"`
	}
	var body any = &cfg
	apply := func() error { return d.configure(cfg) }
	if strings.HasSuffix(r.URL.Path, "/scale") {
		body = &scale
		apply = func() error { return d.scale(scale.Count) }
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	dec.DisallowUnknownFields()
	if media != "application/json" || r.URL.RawQuery != "" || dec.Decode(body) != nil || dec.Decode(new(any)) != io.EOF {
		apiError(w, 400, "invalid experiment body")
		return
	}
	d.respond(w, apply)
}

func (d *demo) respond(w http.ResponseWriter, apply func() error) {
	d.mu.Lock()
	d.observeNodes(time.Now())
	if err := apply(); err != nil {
		d.mu.Unlock()
		status := http.StatusConflict
		if errors.Is(err, errInvalid) {
			status = 400
		} else if d.c.ports != 0 && !errors.Is(err, errBusy) {
			log.Printf("live control: %v", err)
			err = errBusy
		}
		apiError(w, status, err.Error())
		return
	}
	v := d.snapshotLocked()
	d.mu.Unlock()
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(v)
}

func (d *demo) eventsStream(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	if r.Method == http.MethodHead {
		return
	}
	rc := http.NewResponseController(w)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	// Each writer samples current state. No subscriber queue or replay backlog.
	for {
		v := d.snapshot()
		data, err := json.Marshal(v)
		if err != nil {
			return
		}
		_ = rc.SetWriteDeadline(time.Now().Add(2 * time.Second))
		if _, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", v.Seq, data); err != nil || rc.Flush() != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-d.c.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
