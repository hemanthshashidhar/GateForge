package gateway

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func fixture(t testing.TB) *Config {
	t.Helper()
	f, e := os.Open("../../config/local.yaml")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	c, e := Load(f)
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func TestPool(t *testing.T) {
	c := fixture(t)
	p := newPool(c.Pools["main"], c.Breaker, time.Now)
	if p.take(nil) != nil {
		t.Fatal("unknown admitted")
	}
	for _, n := range p.nodes {
		p.checked(n, true, c.Health)
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				l := p.take(nil)
				if l == nil {
					t.Error("unexpected saturation")
					return
				}
				l.release(good)
			}
		}()
	}
	wg.Wait()
	for _, n := range p.nodes {
		if n.active != 0 || n.count != 500 {
			t.Fatal(n)
		}
	}
	n := p.nodes[0]
	p.checked(n, false, c.Health)
	if !n.healthy {
		t.Fatal("premature ejection")
	}
	p.checked(n, false, c.Health)
	l := p.take(nil)
	if l.n == n {
		t.Fatal("unhealthy selected")
	}
	l.release(good)
	p.checked(n, true, c.Health)
	if !n.healthy {
		t.Fatal("no recovery")
	}
	p.nodes = nil
	if p.take(nil) != nil {
		t.Fatal("empty")
	}
}
func TestLimiter(t *testing.T) {
	now := time.Unix(0, 0)
	l := newLimiter(Rate{2, 3, 1, 2 * time.Second}, func() time.Time { return now })
	var grants atomic.Int32
	var wg sync.WaitGroup
	for range 100 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, _ := l.allow("a"); ok {
				grants.Add(1)
			}
		}()
	}
	wg.Wait()
	if grants.Load() != 3 {
		t.Fatal(grants.Load())
	}
	if ok, d := l.allow("a"); ok || d != 500*time.Millisecond {
		t.Fatal(ok, d)
	}
	now = now.Add(250 * time.Millisecond)
	if ok, d := l.allow("a"); ok || d != 250*time.Millisecond {
		t.Fatal(ok, d)
	}
	now = now.Add(250 * time.Millisecond)
	if ok, _ := l.allow("a"); !ok {
		t.Fatal("missing refill")
	}
	if ok, _ := l.allow("b"); ok {
		t.Fatal("capacity")
	}
	now = now.Add(2 * time.Second)
	if ok, _ := l.allow("b"); !ok || len(l.clients) != 1 {
		t.Fatal("expiry")
	}
}
func TestBreaker(t *testing.T) {
	cfg := fixture(t)
	now := time.Now()
	cfg.Breaker.Probes = 2
	p := newPool(cfg.Pools["main"], cfg.Breaker, func() time.Time { return now })
	p.nodes = p.nodes[:1]
	n := p.nodes[0]
	n.healthy = true
	old := p.take(nil)
	p.take(nil).release(bad)
	now = now.Add(cfg.Breaker.Window)
	for range 2 {
		p.take(nil).release(bad)
	}
	if n.circuit.state != "closed" {
		t.Fatal("window")
	}
	p.take(nil).release(bad)
	if p.take(nil) != nil {
		t.Fatal("open admitted")
	}
	now = now.Add(cfg.Breaker.Cooldown)
	var wg sync.WaitGroup
	ch := make(chan *lease, 20)
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if l := p.take(nil); l != nil {
				ch <- l
			}
		}()
	}
	wg.Wait()
	close(ch)
	if len(ch) != 2 {
		t.Fatal("probe flood", len(ch))
	}
	a, b := <-ch, <-ch
	a.release(bad)
	b.release(good)
	old.release(good)
	if n.circuit.state != "open" {
		t.Fatal("stale transition")
	}
	now = now.Add(cfg.Breaker.Cooldown)
	p.take(nil).release(neutral)
	p.take(nil).release(good)
	p.take(nil).release(good)
	if n.active != 0 || n.circuit.state != "closed" {
		t.Fatal(n)
	}
}
func setup(t *testing.T, h http.HandlerFunc) (*Gateway, *httptest.Server) {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	c := fixture(t)
	for id, p := range c.Pools {
		p.Nodes = []Node{{"local", s.URL, 1}}
		c.Pools[id] = p
	}
	g := New(c)
	t.Cleanup(g.Close)
	g.Check(context.Background())
	return g, s
}
func TestProxy(t *testing.T) {
	g, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			return
		}
		b, _ := io.ReadAll(r.Body)
		fmt.Fprintf(w, "%s %s %s %s %s %s", r.Method, r.URL.RequestURI(), b, r.Header.Get("X-Forwarded-For"), r.Header.Get("X-Hop"), r.Header.Get("X-Api-Key"))
	})
	r := httptest.NewRequest("POST", "/api/v1?a=2", strings.NewReader("stream"))
	r.Header.Set("X-Forwarded-For", "fake")
	r.Header.Set("Connection", "X-Hop")
	r.Header.Set("X-Hop", "bad")
	r.Header.Set("X-Api-Key", "secret")
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	if w.Code != 200 || w.Body.String() != "POST /v1?a=2 stream 192.0.2.1  " {
		t.Fatal(w.Code, w.Body)
	}
	for _, tc := range []struct {
		p    string
		code int
	}{{"/apix", 404}, {"/api/%2fadmin", 400}, {"/api/../x", 400}} {
		w = httptest.NewRecorder()
		g.ServeHTTP(w, httptest.NewRequest("GET", tc.p, nil))
		if w.Code != tc.code {
			t.Fatal(tc, w.Code)
		}
	}
	g.cfg.BodyBytes = 2
	w = httptest.NewRecorder()
	g.ServeHTTP(w, httptest.NewRequest("POST", "/api", strings.NewReader("abc")))
	if w.Code != 413 {
		t.Fatal(w.Code)
	}
	p := g.pools["main"]
	p.checked(p.nodes[0], false, g.cfg.Health)
	p.checked(p.nodes[0], false, g.cfg.Health)
	w = httptest.NewRecorder()
	g.ServeHTTP(w, httptest.NewRequest("GET", "/api", nil))
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
}
func TestCancellationAndDeadline(t *testing.T) {
	started := make(chan struct{}, 2)
	g, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			return
		}
		started <- struct{}{}
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		g.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api", nil).WithContext(ctx))
	}()
	<-started
	cancel()
	<-done
	n := g.pools["main"].nodes[0]
	if n.active != 0 || n.circuit.failures != 0 {
		t.Fatal(n)
	}
	g.cfg.match("GET", "/api").Timeout = 30 * time.Millisecond
	w := httptest.NewRecorder()
	g.ServeHTTP(w, httptest.NewRequest("GET", "/api", nil))
	if w.Code != 504 || n.active != 0 {
		t.Fatal(w.Code, n.active)
	}
}
func FuzzTarget(f *testing.F) {
	for _, s := range []string{"/", "/api/../x", "/a%2Fb"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		r, e := http.NewRequest("GET", s, nil)
		if e == nil && validTarget(r) && (!strings.HasPrefix(r.URL.Path, "/") || r.URL.IsAbs()) {
			t.Fatal(s)
		}
	})
}
