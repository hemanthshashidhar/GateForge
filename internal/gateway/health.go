package gateway

import (
	"context"
	"net/http"
	"sync"
	"time"
)

func (g *Gateway) Check(ctx context.Context) {
	type job struct {
		p *pool
		n *endpoint
	}
	jobs := make(chan job)
	var wg sync.WaitGroup
	client := http.Client{Transport: g.transport, Timeout: g.cfg.Health.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				req, _ := http.NewRequestWithContext(ctx, "GET", j.n.URL+g.cfg.Health.Path, nil)
				res, e := client.Do(req)
				ok := e == nil && res.StatusCode >= 200 && res.StatusCode < 300
				if res != nil {
					res.Body.Close()
				}
				if ctx.Err() == nil {
					j.p.checked(j.n, ok, g.cfg.Health)
				}
			}
		}()
	}
outer:
	for _, p := range g.pools {
		for _, n := range p.nodes {
			select {
			case jobs <- job{p, n}:
			case <-ctx.Done():
				break outer
			}
		}
	}
	close(jobs)
	wg.Wait()
}
func (g *Gateway) Monitor(ctx context.Context) {
	for ctx.Err() == nil {
		g.Check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(g.cfg.Health.Interval):
		}
	}
}
