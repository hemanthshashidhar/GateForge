package gateway

import (
	"container/list"
	"math"
	"net/url"
	"sync"
	"time"
)

type bucket struct {
	key    string
	tokens float64
	last   time.Time
}
type limiter struct {
	mu      sync.Mutex
	config  Rate
	now     func() time.Time
	clients map[string]*list.Element
	order   list.List
	denied  uint64
}

func newLimiter(c Rate, now func() time.Time) *limiter {
	return &limiter{config: c, now: now, clients: map[string]*list.Element{}}
}
func (l *limiter) expire(now time.Time) {
	for e := l.order.Back(); e != nil; e = l.order.Back() {
		b := e.Value.(*bucket)
		if now.Sub(b.last) < l.config.Idle {
			break
		}
		delete(l.clients, b.key)
		l.order.Remove(e)
	}
}
func (l *limiter) allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.expire(now)
	e := l.clients[key]
	if e == nil {
		if len(l.clients) >= l.config.Clients {
			l.denied++
			return false, l.config.Idle - now.Sub(l.order.Back().Value.(*bucket).last)
		}
		e = l.order.PushFront(&bucket{key, float64(l.config.Burst), now})
		l.clients[key] = e
	}
	b := e.Value.(*bucket)
	b.tokens = math.Min(float64(l.config.Burst), b.tokens+now.Sub(b.last).Seconds()*l.config.PerSecond)
	b.last = now
	l.order.MoveToFront(e)
	if b.tokens < 1 {
		l.denied++
		return false, time.Duration(math.Ceil((1 - b.tokens) / l.config.PerSecond * 1e9))
	}
	b.tokens--
	return true, 0
}

type circuit struct {
	state                       string
	generation                  uint64
	failures, inflight, success int
	since                       time.Time
	transitions                 uint64
}

func (c *circuit) change(state string, now time.Time) {
	c.state = state
	c.generation++
	c.failures = 0
	c.inflight = 0
	c.success = 0
	c.since = now
	c.transitions++
}
func (c *circuit) available(now time.Time, b Breaker) bool {
	switch c.state {
	case "open":
		return now.Sub(c.since) >= b.Cooldown
	case "half_open":
		return c.success+c.inflight < b.Probes
	}
	return true
}
func (c *circuit) start(now time.Time) uint64 {
	if c.state == "open" {
		c.change("half_open", now)
	}
	if c.state == "half_open" {
		c.inflight++
	}
	return c.generation
}

type outcome int

const (
	neutral outcome = iota
	good
	bad
)

func (c *circuit) finish(gen uint64, result outcome, now time.Time, b Breaker) {
	if gen != c.generation {
		return
	}
	if c.state == "half_open" {
		c.inflight--
		switch result {
		case bad:
			c.change("open", now)
		case good:
			c.success++
			if c.success == b.Probes {
				c.change("closed", now)
			}
		}
		return
	}
	if result != bad {
		return
	}
	if c.failures == 0 || now.Sub(c.since) >= b.Window {
		c.since = now
		c.failures = 0
	}
	c.failures++
	if c.failures >= b.Fail {
		c.change("open", now)
	}
}

type endpoint struct {
	Node
	target                *url.URL
	healthy, known        bool
	streak, active, score int
	count                 uint64
	circuit               circuit
	latency               histogram
}
type pool struct {
	mu      sync.Mutex
	nodes   []*endpoint
	cursor  int
	config  PoolConfig
	breaker Breaker
	now     func() time.Time
}

func newPool(cfg PoolConfig, b Breaker, now func() time.Time) *pool {
	p := &pool{config: cfg, breaker: b, now: now}
	for _, n := range cfg.Nodes {
		u, _ := url.Parse(n.URL)
		p.nodes = append(p.nodes, &endpoint{Node: n, target: u, circuit: circuit{state: "closed"}})
	}
	return p
}

type lease struct {
	p   *pool
	n   *endpoint
	gen uint64
}

func (p *pool) take(skip map[*endpoint]bool) *lease {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	winner := -1
	total := 0
	for j := range p.nodes {
		i := (p.cursor + j) % len(p.nodes)
		n := p.nodes[i]
		if skip[n] || !n.healthy || n.active >= p.config.Limit || !n.circuit.available(now, p.breaker) {
			n.score = 0
			continue
		}
		switch p.config.Algorithm {
		case "weighted":
			n.score += n.Weight
			total += n.Weight
			if winner < 0 || n.score > p.nodes[winner].score {
				winner = i
			}
		case "least_active":
			if winner < 0 || n.active < p.nodes[winner].active {
				winner = i
			}
		default:
			if winner < 0 {
				winner = i
			}
		}
	}
	if winner < 0 {
		return nil
	}
	n := p.nodes[winner]
	n.score -= total
	p.cursor = (winner + 1) % len(p.nodes)
	n.active++
	n.count++
	return &lease{p, n, n.circuit.start(now)}
}
func (l *lease) release(o outcome) {
	p := l.p
	p.mu.Lock()
	defer p.mu.Unlock()
	l.n.active--
	l.n.circuit.finish(l.gen, o, p.now(), p.breaker)
}
func (p *pool) checked(n *endpoint, ok bool, h Health) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ok {
		if n.streak < 0 {
			n.streak = 0
		}
		if n.streak < h.Recover {
			n.streak++
		}
		if n.streak >= h.Recover {
			n.healthy = true
			n.known = true
		}
	} else {
		if n.streak > 0 {
			n.streak = 0
		}
		if n.streak > -h.Fail {
			n.streak--
		}
		if n.streak <= -h.Fail {
			n.healthy = false
			n.known = true
		}
	}
}
