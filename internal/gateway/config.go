package gateway

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"net"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

type Config struct {
	Listen, Admin string
	BodyBytes     int64 `yaml:"body_bytes"`
	Health        Health
	Breaker       Breaker
	Pools         map[string]PoolConfig
	Routes        []Route
}
type Health struct {
	Path              string
	Interval, Timeout time.Duration
	Fail, Recover     int
}
type Breaker struct {
	Fail, Probes     int
	Window, Cooldown time.Duration
}
type PoolConfig struct {
	Algorithm string
	Limit     int
	Nodes     []Node
}
type Node struct {
	ID, URL string
	Weight  int
}
type Rate struct {
	PerSecond      float64 `yaml:"per_second"`
	Burst, Clients int
	Idle           time.Duration
}
type Route struct {
	Cache                                  *CacheConfig
	ID, Path, Match, Method, Pool, Rewrite string
	Priority                               int
	Timeout                                time.Duration
	Rate                                   *Rate
	KeyEnv                                 string `yaml:"key_env"`
	Retries                                int
}

var identifier = regexp.MustCompile("^[a-zA-Z][a-zA-Z0-9_]{0,63}$")

func cleanPath(s string) bool {
	return strings.HasPrefix(s, "/") && strings.IndexFunc(s, func(r rune) bool { return r < 32 || r == 127 }) < 0 && path.Clean(s) == s && !strings.ContainsAny(s, "%?#;\\")
}
func validPort(u *url.URL) bool {
	if strings.HasSuffix(u.Host, ":") {
		return false
	}
	p := u.Port()
	if p == "" {
		return true
	}
	n, e := strconv.Atoi(p)
	return e == nil && n > 0 && n <= 65535
}
func duration(d time.Duration) bool { return d > 0 && d <= 24*time.Hour }
func Load(r io.Reader) (*Config, error) {
	b, e := io.ReadAll(io.LimitReader(r, (1<<20)+1))
	if e != nil {
		return nil, e
	}
	if len(b) > 1<<20 {
		return nil, fmt.Errorf("configuration exceeds 1 MiB")
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var c Config
	if e = dec.Decode(&c); e != nil {
		return nil, e
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return nil, fmt.Errorf("expected one YAML document")
	}
	for _, addr := range []string{c.Listen, c.Admin} {
		host, port, e := net.SplitHostPort(addr)
		n, pe := strconv.Atoi(port)
		if e != nil || net.ParseIP(host) == nil || pe != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("listener requires numeric IP and port: %q", addr)
		}
	}
	if c.Listen == c.Admin || c.BodyBytes < 1 || c.BodyBytes > 1<<30 {
		return nil, fmt.Errorf("invalid listener separation or body_bytes")
	}
	h, bk := c.Health, c.Breaker
	if !cleanPath(h.Path) || !duration(h.Interval) || !duration(h.Timeout) || h.Fail < 1 || h.Recover < 1 || bk.Fail < 1 || bk.Probes < 1 || bk.Probes > 32 || !duration(bk.Window) || !duration(bk.Cooldown) {
		return nil, fmt.Errorf("invalid health or breaker settings")
	}
	if len(c.Pools) == 0 || len(c.Pools) > 64 || len(c.Routes) == 0 || len(c.Routes) > 256 {
		return nil, fmt.Errorf("expected 1..64 pools and 1..256 routes")
	}
	for id, p := range c.Pools {
		if !identifier.MatchString(id) || p.Limit < 1 || p.Limit > 4096 || len(p.Nodes) < 1 || len(p.Nodes) > 64 {
			return nil, fmt.Errorf("invalid pool %q capacity or nodes", id)
		}
		switch p.Algorithm {
		case "round_robin", "weighted", "least_active":
		default:
			return nil, fmt.Errorf("pool %s: unknown algorithm", id)
		}
		seen := map[string]bool{}
		for _, n := range p.Nodes {
			u, e := url.Parse(n.URL)
			if e != nil || u.Hostname() == "" || !validPort(u) || (u.Scheme != "http" && u.Scheme != "https") {
				return nil, fmt.Errorf("pool %s node %s: expected HTTP(S) origin with valid host and port", id, n.ID)
			}
			if u.User != nil || u.Path != "" || u.ForceQuery || u.RawQuery != "" || strings.Contains(n.URL, "#") {
				return nil, fmt.Errorf("pool %s node %s: origin must omit userinfo, path, query and fragment", id, n.ID)
			}
			if seen[n.ID] || seen[n.URL] || !identifier.MatchString(n.ID) || n.Weight < 1 || n.Weight > 100 {
				return nil, fmt.Errorf("pool %s: invalid or duplicate node %q or weight outside 1..100", id, n.ID)
			}
			seen[n.ID] = true
			seen[n.URL] = true
		}
	}
	ids := map[string]bool{}
	for i, r := range c.Routes {
		if !identifier.MatchString(r.ID) || ids[r.ID] || r.ID == "unmatched" {
			return nil, fmt.Errorf("invalid or duplicate route ID %q", r.ID)
		}
		if c.Pools[r.Pool].Limit == 0 {
			return nil, fmt.Errorf("route %s: unknown pool %q", r.ID, r.Pool)
		}
		if !cleanPath(r.Path) || (r.Match != "exact" && r.Match != "prefix") || (r.Rewrite != "" && !cleanPath(r.Rewrite)) {
			return nil, fmt.Errorf("route %s: invalid path, match or rewrite", r.ID)
		}
		if !duration(r.Timeout) || r.Retries < 0 || r.Retries > 2 || (r.KeyEnv != "" && !identifier.MatchString(r.KeyEnv)) {
			return nil, fmt.Errorf("route %s: invalid timeout, retries or key_env", r.ID)
		}
		if cc := r.Cache; cc != nil {
			if r.KeyEnv != "" || r.Method != "GET" || r.Match != "exact" {
				return nil, fmt.Errorf("route %s: caching requires an unprotected exact GET", r.ID)
			}
			if !duration(cc.TTL) || cc.Entries < 1 || cc.Entries > 4096 || cc.Bytes < 1 || cc.Bytes > 32<<20 ||
				cc.BodyBytes < 1 || cc.BodyBytes > 1<<20 || cc.BodyBytes > cc.Bytes {
				return nil, fmt.Errorf("route %s: invalid cache TTL or capacity", r.ID)
			}
		}
		switch r.Method {
		case "", "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS":
		default:
			return nil, fmt.Errorf("route %s: invalid method", r.ID)
		}
		if l := r.Rate; l != nil && (math.IsNaN(l.PerSecond) || l.PerSecond < 0.001 || l.PerSecond > 1e6 || l.Burst < 1 || l.Burst > 1e6 || l.Clients < 1 || l.Clients > 100000 || !duration(l.Idle) || l.Idle.Seconds() < float64(l.Burst)/l.PerSecond) {
			return nil, fmt.Errorf("route %s: invalid rate or idle below full refill time", r.ID)
		}
		ids[r.ID] = true
		for _, s := range c.Routes[:i] {
			if r.Priority == s.Priority && r.Path == s.Path && r.Match == s.Match && r.Method == s.Method {
				return nil, fmt.Errorf("ambiguous routes %s and %s", s.ID, r.ID)
			}
		}
	}
	sort.SliceStable(c.Routes, func(i, j int) bool {
		a, b := c.Routes[i], c.Routes[j]
		if a.Priority != b.Priority {
			return a.Priority > b.Priority
		}
		if len(a.Path) != len(b.Path) {
			return len(a.Path) > len(b.Path)
		}
		if a.Match != b.Match {
			return a.Match == "exact"
		}
		return a.Method != "" && b.Method == ""
	})
	return &c, nil
}
func (c *Config) match(method, p string) *Route {
	for i := range c.Routes {
		r := &c.Routes[i]
		if (r.Method == "" || r.Method == method) && (p == r.Path || (r.Match == "prefix" && (r.Path == "/" || strings.HasPrefix(p, r.Path+"/")))) {
			return r
		}
	}
	return nil
}
func (r Route) rewritten(p string) string {
	if r.Rewrite == "" {
		return p
	}
	suffix := strings.TrimPrefix(p, r.Path)
	if suffix == "" {
		return r.Rewrite
	}
	return strings.TrimRight(r.Rewrite, "/") + "/" + strings.TrimLeft(suffix, "/")
}
