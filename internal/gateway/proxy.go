package gateway

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"log/slog"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/http/httputil"
	"net/textproto"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Gateway struct {
	caches    map[string]*responseCache
	cfg       *Config
	pools     map[string]*pool
	limits    map[string]*limiter
	auth      map[string]digest
	adminKey  digest
	budgets   map[string]*limiter
	statsMu   sync.Mutex
	stats     map[string]*routeStats
	transport *http.Transport
}

func New(c *Config) *Gateway {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	t.DisableCompression = true
	t.MaxIdleConns = 128
	t.MaxIdleConnsPerHost = 32
	t.MaxConnsPerHost = 256
	t.MaxResponseHeaderBytes = 64 << 10
	t.DialContext = (&net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	g := &Gateway{caches: map[string]*responseCache{}, cfg: c, stats: map[string]*routeStats{"unmatched": {}}, auth: map[string]digest{}, budgets: map[string]*limiter{}, pools: map[string]*pool{}, limits: map[string]*limiter{}, transport: t}
	for id, p := range c.Pools {
		g.pools[id] = newPool(p, c.Breaker, time.Now)
	}
	for _, r := range c.Routes {
		if r.Cache != nil {
			g.caches[r.ID] = newCache(*r.Cache, time.Now)
		}
		g.stats[r.ID] = &routeStats{}
		if r.Retries > 0 {
			g.budgets[r.ID] = newLimiter(Rate{5, 5, 1, time.Minute}, time.Now)
		}
		if r.Rate != nil {
			g.limits[r.ID] = newLimiter(*r.Rate, time.Now)
		}
	}
	return g
}
func (g *Gateway) Close() { g.transport.CloseIdleConnections() }
func problem(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": http.StatusText(status)})
}
func validTarget(r *http.Request) bool {
	p := r.URL.Path
	encoded := strings.ToLower(r.URL.EscapedPath())
	trimmed := strings.TrimSuffix(p, "/")
	if trimmed == "" {
		trimmed = "/"
	}
	if r.URL.IsAbs() || !strings.HasPrefix(p, "/") || strings.Contains(p, "//") || path.Clean(p) != trimmed || strings.ContainsAny(p, "\\%;") || strings.Contains(encoded, "%2f") || strings.IndexFunc(p, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
		return false
	}
	_, e := url.ParseQuery(r.URL.RawQuery)
	return e == nil
}
func requestID() string { var b [16]byte; cryptorand.Read(b[:]); return hex.EncodeToString(b[:]) }

type histogram struct {
	Counts [8]uint64
	Sum    float64
	N      uint64
}

var bounds = [8]float64{.001, .005, .01, .025, .05, .1, .5, 2}

func (h *histogram) observe(d time.Duration) {
	s := d.Seconds()
	h.N++
	h.Sum += s
	for i, b := range bounds {
		if s <= b {
			h.Counts[i]++
		}
	}
}

type upstreamAttempt struct {
	g     *Gateway
	route *Route

	lease  *lease
	result outcome

	retries int
}

var errNoNode = errors.New("no upstream capacity")

func (a *upstreamAttempt) RoundTrip(req *http.Request) (*http.Response, error) {
	p := a.g.pools[a.route.Pool]
	skip := map[*endpoint]bool{}
	l := p.take(nil)
	if l == nil {
		return nil, errNoNode
	}
	replayable := (req.Method == "GET" || req.Method == "HEAD") && (req.Body == nil || req.Body == http.NoBody)
	for {
		a.lease = l
		skip[l.n] = true
		var informational atomic.Bool
		attemptCtx := req.Context()
		if replayable && a.route.Retries > 0 {
			trace := &httptrace.ClientTrace{Got1xxResponse: func(_ int, _ textproto.MIMEHeader) error { informational.Store(true); return nil }}
			attemptCtx = httptrace.WithClientTrace(attemptCtx, trace)
		}
		out := req.Clone(attemptCtx)
		out.URL.Scheme = l.n.target.Scheme
		out.URL.Host = l.n.target.Host
		out.Host = l.n.target.Host
		start := time.Now()
		res, e := a.g.transport.RoundTrip(out)
		p.mu.Lock()
		l.n.latency.observe(time.Since(start))
		p.mu.Unlock()
		a.result = good
		if e != nil || res.StatusCode >= 500 {
			a.result = bad
		}
		transient := e != nil || res.StatusCode == 502 || res.StatusCode == 503 || res.StatusCode == 504
		if informational.Load() || !replayable || !transient || a.retries >= a.route.Retries || len(skip) >= len(p.nodes) || req.Context().Err() != nil {
			return res, e
		}
		if ok, _ := a.g.budgets[a.route.ID].allow("retry"); !ok {
			return res, e
		}
		delay := time.Duration(rand.Int64N(int64(10*time.Millisecond) << a.retries))
		select {
		case <-req.Context().Done():
			if res != nil {
				res.Body.Close()
			}
			return nil, req.Context().Err()
		case <-time.After(delay):
		}
		next := p.take(skip)
		if next == nil {
			return res, e
		}
		if res != nil {
			res.Body.Close()
		}
		l.release(a.result)
		l = next
		a.retries++
	}
}
func (g *Gateway) ServeHTTP(out http.ResponseWriter, r *http.Request) {
	w := &observedWriter{ResponseWriter: out}
	start := time.Now()
	routeID := "unmatched"
	var a *upstreamAttempt
	defer func() {
		upstream := ""
		retries := 0
		if a != nil {
			retries = a.retries
			if a.lease != nil {
				upstream = a.lease.n.ID
			}
		}
		status := w.status
		if status == 0 {
			status = 200
			if r.Context().Err() != nil {
				status = 499
			}
		}
		elapsed := time.Since(start)
		g.statsMu.Lock()
		s := g.stats[routeID]
		s.classes[min(status/100, 5)]++
		s.duration.observe(elapsed)
		s.retries += uint64(retries)
		g.statsMu.Unlock()
		slog.Info("request", "request_id", w.Header().Get("X-Request-Id"), "route", routeID, "method", r.Method, "status", status, "duration_us", elapsed.Microseconds(), "upstream", upstream, "retries", retries)
	}()

	id := requestID()
	w.Header().Set("X-Request-Id", id)
	if !validTarget(r) || r.Method == "CONNECT" || r.Header.Get("Upgrade") != "" || len(r.Trailer) > 0 {
		problem(w, 400)
		return
	}
	route := g.cfg.match(r.Method, r.URL.Path)
	if route == nil {
		problem(w, 404)
		return
	}
	routeID = route.ID
	if route.KeyEnv != "" && !g.auth[route.ID].matches(r.Header.Values("X-Api-Key")) {
		problem(w, 401)
		return
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if l := g.limits[route.ID]; l != nil {
		if ok, wait := l.allow(ip); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
			problem(w, 429)
			return
		}
	}
	if r.ContentLength > g.cfg.BodyBytes {
		problem(w, 413)
		return
	}
	if r.Body != nil && r.Body != http.NoBody {
		r.Body = http.MaxBytesReader(w, r.Body, g.cfg.BodyBytes)
	}
	cache := g.caches[route.ID]
	var key variant
	if cache != nil {
		var eligible bool
		key, eligible = cacheKey(r)
		if eligible {
			if v := cache.get(key); v != nil {
				v.serve(w, cache.now())
				return
			}
		} else {
			cache = nil
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), route.Timeout)
	defer cancel()
	a = &upstreamAttempt{g: g, route: route}
	defer func() {
		if a.lease != nil {
			if r.Context().Err() != nil {
				a.result = neutral
			}
			a.lease.release(a.result)
		}
	}()
	proxy := httputil.ReverseProxy{Transport: a, ErrorLog: log.New(io.Discard, "", 0), Rewrite: func(pr *httputil.ProxyRequest) {
		pr.Out.URL.Path = route.rewritten(pr.In.URL.Path)
		pr.Out.URL.RawPath = ""
		for k := range pr.Out.Header {
			if strings.HasPrefix(strings.ToLower(k), "x-forwarded-") {
				pr.Out.Header.Del(k)
			}
		}
		for _, k := range []string{"Forwarded", "X-Real-IP", "X-Admin-Key", "X-Api-Key", "Idempotency-Key", "X-Idempotency-Key"} {
			pr.Out.Header.Del(k)
		}
		pr.Out.Header.Set("X-Forwarded-For", ip)
		pr.Out.Header.Set("X-Forwarded-Proto", "http")
		pr.Out.Header.Set("X-Request-Id", id)
	}, ModifyResponse: func(res *http.Response) error {
		res.Header.Del("X-Request-Id")
		res.Body = &trackedBody{res.Body, a}
		if cache != nil {
			cache.capture(key, res)
		}
		return nil
	}, ErrorHandler: func(w http.ResponseWriter, _ *http.Request, e error) {
		var large *http.MaxBytesError
		switch {
		case errors.As(e, &large):
			a.result = neutral
			problem(w, 413)
		case errors.Is(e, errNoNode):
			problem(w, 503)
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			problem(w, 504)
		case r.Context().Err() != nil:
			a.result = neutral
		default:
			problem(w, 502)
		}
	}}
	proxy.ServeHTTP(w, r.WithContext(ctx))
}
func Server(addr string, h http.Handler) *http.Server {
	return &http.Server{DisableGeneralOptionsHandler: true, Addr: addr, Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 2 * time.Minute, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10, ErrorLog: log.New(io.Discard, "", 0)}
}

// A successful header exchange can still end in a truncated response body.
type trackedBody struct {
	io.ReadCloser
	attempt *upstreamAttempt
}

func (b *trackedBody) Read(p []byte) (int, error) {
	n, e := b.ReadCloser.Read(p)
	if e != nil && e != io.EOF {
		b.attempt.result = bad
	}
	return n, e
}
