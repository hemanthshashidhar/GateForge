package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAlgorithms(t *testing.T) {
	c := fixture(t)
	p := newPool(c.Pools["weighted"], c.Breaker, time.Now)
	for _, n := range p.nodes {
		n.healthy = true
	}
	for range 40 {
		p.take(nil).release(good)
	}
	if p.nodes[0].count != 30 || p.nodes[1].count != 10 {
		t.Fatal("weight distribution")
	}
	p.config.Algorithm = "least_active"
	p.config.Limit = 1
	a := p.take(nil)
	b := p.take(nil)
	if a.n == b.n || p.take(nil) != nil {
		t.Fatal("bulkhead")
	}
	b.release(good)
	for range 8 {
		l := p.take(nil)
		if l.n == a.n {
			t.Fatal("busy node selected")
		}
		l.release(good)
	}
	a.release(good)
}
func TestRetry(t *testing.T) {
	var calls atomic.Int32
	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			calls.Add(1)
			w.WriteHeader(503)
		}
	}))
	defer fail.Close()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer up.Close()
	for _, tc := range []struct {
		method, body string
		status       int
		tries        uint64
	}{{"GET", "", 200, 1}, {"GET", "stream", 503, 0}, {"POST", "", 503, 0}} {
		c := fixture(t)
		p := c.Pools["main"]
		p.Nodes[0].URL = fail.URL
		p.Nodes[1].URL = up.URL
		c.Pools = map[string]PoolConfig{"main": p}
		g := New(c)
		g.Check(context.Background())
		w := httptest.NewRecorder()
		g.ServeHTTP(w, httptest.NewRequest(tc.method, "/resilient", strings.NewReader(tc.body)))
		if w.Code != tc.status || g.counts()["resilient"].Retries != tc.tries {
			t.Fatal(tc, w.Code, g.counts())
		}
		g.Close()
	}
}
func TestAccessAndStats(t *testing.T) {
	g, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "" {
			t.Error("leaked key")
		}
	})
	keys := func(k string) string {
		if k == "GATEFORGE_ADMIN_KEY" {
			return "local-admin-example"
		}
		return "local-api-example"
	}
	if e := g.Credentials(keys); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		path, key string
		want      int
	}{{"/private", "", 401}, {"/private", "local-api-example", 200}, {"/limited", "", 200}, {"/limited", "", 200}, {"/limited", "", 429}} {
		r := httptest.NewRequest("GET", tc.path, nil)
		r.Header.Set("X-Api-Key", tc.key)
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if w.Code != tc.want || (tc.want == 429 && w.Header().Get("Retry-After") == "") {
			t.Fatal(tc, w.Code)
		}
	}
	for _, path := range []string{"/routes", "/upstreams", "/status", "/stats", "/metrics"} {
		r := httptest.NewRequest("GET", path, nil)
		w := httptest.NewRecorder()
		g.Admin().ServeHTTP(w, r)
		if w.Code != 401 {
			t.Fatal(path, w.Code)
		}
		w = httptest.NewRecorder()
		r.Header.Set("Authorization", "Bearer local-admin-example")
		g.Admin().ServeHTTP(w, r)
		if w.Code != 200 || strings.Contains(w.Body.String(), "local-api-example") {
			t.Fatal(path, w.Code)
		}
		if path == "/metrics" && !strings.Contains(w.Body.String(), "gateforge_limited_total{route=\"limited\"} 1") {
			t.Fatal(w.Body)
		}
	}
}
func TestUnknownSizeLimit(t *testing.T) {
	g, _ := setup(t, func(w http.ResponseWriter, r *http.Request) { io.Copy(io.Discard, r.Body) })
	g.cfg.BodyBytes = 2
	s := httptest.NewServer(g)
	defer s.Close()
	res, e := http.Post(s.URL+"/api", "text/plain", io.NopCloser(strings.NewReader("abcdef")))
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	if res.StatusCode != 413 {
		t.Fatal(res.StatusCode)
	}
}
