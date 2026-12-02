package gateway

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type digest [32]byte

func (d digest) matches(values []string) bool {
	if len(values) != 1 || values[0] == "" {
		return false
	}
	candidate := sha256.Sum256([]byte(values[0]))
	return subtle.ConstantTimeCompare(d[:], candidate[:]) == 1
}
func (g *Gateway) Credentials(get func(string) string) error {
	key := get("GATEFORGE_ADMIN_KEY")
	if len(key) < 16 {
		return fmt.Errorf("GATEFORGE_ADMIN_KEY requires at least 16 bytes")
	}
	g.adminKey = sha256.Sum256([]byte(key))
	for _, r := range g.cfg.Routes {
		if r.KeyEnv != "" {
			v := get(r.KeyEnv)
			if len(v) < 16 || v == key {
				return fmt.Errorf("route %s requires a distinct application credential of at least 16 bytes", r.ID)
			}
			g.auth[r.ID] = sha256.Sum256([]byte(v))
		}
	}
	return nil
}

type observedWriter struct {
	http.ResponseWriter
	status int
}

func (w *observedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *observedWriter) WriteHeader(s int) {
	if s >= 200 && w.status == 0 {
		w.status = s
	}
	w.ResponseWriter.WriteHeader(s)
}
func (w *observedWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	return w.ResponseWriter.Write(b)
}

type routeStats struct {
	classes  [6]uint64
	duration histogram
	retries  uint64
}
type nodeStatus struct {
	Pool, ID, Circuit       string
	Known, Healthy          bool
	Active                  int
	Selections, Transitions uint64
	Latency                 histogram
}
type routeStatus struct {
	ID, Path, Match, Method, Pool, Rewrite string
	Priority, Retries                      int
	Timeout                                string
	Protected                              bool
	Rate                                   *Rate
	Cache                                  *CacheConfig
}
type traffic struct {
	Classes         [6]uint64
	Latency         histogram
	Retries, Denied uint64
	Buckets         int
}

func (g *Gateway) nodes() []nodeStatus {
	var out []nodeStatus
	for id, p := range g.pools {
		p.mu.Lock()
		for _, n := range p.nodes {
			out = append(out, nodeStatus{id, n.ID, n.circuit.state, n.known, n.healthy, n.active, n.count, n.circuit.transitions, n.latency})
		}
		p.mu.Unlock()
	}
	return out
}
func (g *Gateway) counts() map[string]*traffic {
	out := map[string]*traffic{}
	g.statsMu.Lock()
	for id, s := range g.stats {
		out[id] = &traffic{Classes: s.classes, Latency: s.duration, Retries: s.retries}
	}
	g.statsMu.Unlock()
	for id, l := range g.limits {
		l.mu.Lock()
		l.expire(l.now())
		out[id].Denied = l.denied
		out[id].Buckets = len(l.clients)
		l.mu.Unlock()
	}
	return out
}
func (g *Gateway) Admin() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !g.adminKey.matches(r.Header.Values("X-Admin-Key")) {
			v := r.Header.Values("Authorization")
			if len(v) != 1 || !strings.HasPrefix(v[0], "Bearer ") || !g.adminKey.matches([]string{strings.TrimPrefix(v[0], "Bearer ")}) {
				problem(w, 401)
				return
			}
		}
		if r.Method != "GET" {
			w.Header().Set("Allow", "GET")
			problem(w, 405)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		var data any
		switch r.URL.Path {
		case "/status":
			data = map[string]any{"status": "running", "time": time.Now().UTC(), "pools": len(g.pools), "routes": len(g.cfg.Routes)}
		case "/routes":
			routes := []routeStatus{}
			for _, r := range g.cfg.Routes {
				routes = append(routes, routeStatus{r.ID, r.Path, r.Match, r.Method, r.Pool, r.Rewrite, r.Priority, r.Retries, r.Timeout.String(), r.KeyEnv != "", r.Rate, r.Cache})
			}
			data = routes
		case "/upstreams":
			data = g.nodes()
		case "/cache":
			snapshot := map[string]cacheStats{}
			for id, c := range g.caches {
				snapshot[id] = c.snapshot()
			}
			data = snapshot
		case "/stats":
			data = g.counts()
		case "/metrics":
			w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
			g.metrics(w)
			return
		default:
			problem(w, 404)
			return
		}
		json.NewEncoder(w).Encode(data)
	})
}
func writeHistogram(w io.Writer, name, labels string, h histogram) {
	for i, b := range bounds {
		fmt.Fprintf(w, "%s_bucket{%s,le=%q} %d\n", name, labels, fmt.Sprint(b), h.Counts[i])
	}
	fmt.Fprintf(w, "%s_bucket{%s,le=\"+Inf\"} %d\n%s_count{%s} %d\n%s_sum{%s} %g\n", name, labels, h.N, name, labels, h.N, name, labels, h.Sum)
}
func (g *Gateway) metrics(w io.Writer) {
	for _, name := range []string{"request", "upstream_header"} {
		fmt.Fprintf(w, "# TYPE gateforge_%s_seconds histogram\n", name)
	}
	for id, c := range g.caches {
		s := c.snapshot()
		fmt.Fprintf(w, "gateforge_cache_hits_total{route=%q} %d\ngateforge_cache_misses_total{route=%q} %d\n", id, s.Hits, id, s.Misses)
	}
	for id, s := range g.counts() {
		label := fmt.Sprintf("route=%q", id)
		for i, n := range s.Classes {
			if i >= 2 {
				fmt.Fprintf(w, "gateforge_requests_total{%s,class=\"%dxx\"} %d\n", label, i, n)
			}
		}
		writeHistogram(w, "gateforge_request_seconds", label, s.Latency)
		fmt.Fprintf(w, "gateforge_retries_total{%s} %d\ngateforge_limited_total{%s} %d\n", label, s.Retries, label, s.Denied)
	}
	for _, n := range g.nodes() {
		l := fmt.Sprintf("pool=%q,node=%q", n.Pool, n.ID)
		v := 0
		if n.Healthy {
			v = 1
		}
		state := map[string]int{"closed": 0, "open": 1, "half_open": 2}[n.Circuit]
		fmt.Fprintf(w, "gateforge_healthy{%s} %d\ngateforge_active{%s} %d\ngateforge_selections_total{%s} %d\ngateforge_circuit{%s} %d\ngateforge_transitions_total{%s} %d\n", l, v, l, n.Active, l, n.Selections, l, state, l, n.Transitions)
		writeHistogram(w, "gateforge_upstream_header_seconds", l, n.Latency)
	}
}
