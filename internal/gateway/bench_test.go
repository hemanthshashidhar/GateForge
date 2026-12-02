package gateway

import (
	"testing"
	"time"
)

func BenchmarkMatch(b *testing.B) {
	c := fixture(b)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		c.match("GET", "/api/example")
	}
}
func BenchmarkLimit(b *testing.B) {
	l := newLimiter(Rate{100000, 100000, 1, time.Minute}, time.Now)
	b.ReportAllocs()
	for b.Loop() {
		l.allow("loopback")
	}
}
func BenchmarkSelect(b *testing.B) {
	c := fixture(b)
	p := newPool(c.Pools["main"], c.Breaker, time.Now)
	for _, n := range p.nodes {
		n.healthy = true
	}
	b.ReportAllocs()
	for b.Loop() {
		p.take(nil).release(good)
	}
}
func BenchmarkCircuit(b *testing.B) {
	c := circuit{state: "closed"}
	cfg := fixture(b).Breaker
	now := time.Now()
	for b.Loop() {
		c.available(now, cfg)
	}
}
