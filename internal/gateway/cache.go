package gateway

import (
	"container/list"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type CacheConfig struct {
	Entries, Bytes int
	BodyBytes      int `yaml:"body_bytes"`
	TTL            time.Duration
}
type variant [3]string
type cached struct {
	key             variant
	header          http.Header
	body            []byte
	size            int
	origin, expires time.Time
}
type cacheStats struct {
	Hits, Misses   uint64
	Entries, Bytes int
}
type responseCache struct {
	mu    sync.Mutex
	cfg   CacheConfig
	now   func() time.Time
	items map[variant]*list.Element
	lru   list.List
	stats cacheStats
}

func newCache(cfg CacheConfig, now func() time.Time) *responseCache {
	return &responseCache{cfg: cfg, now: now, items: map[variant]*list.Element{}}
}
func cacheKey(r *http.Request) (variant, bool) {
	var k variant
	if r.Method != "GET" || r.URL.RawQuery != "" || r.URL.ForceQuery || r.ContentLength != 0 || len(r.TransferEncoding) > 0 {
		return k, false
	}
	for name, values := range r.Header {
		if len(values) != 1 || len(values[0]) == 0 || len(values[0]) > 512 {
			return k, false
		}
		switch strings.ToLower(name) {
		case "accept":
			k[0] = values[0]
		case "accept-encoding":
			k[1] = values[0]
		case "accept-language":
			k[2] = values[0]
		case "user-agent":
		default:
			return k, false
		}
	}
	return k, true
}
func (c *responseCache) remove(e *list.Element) {
	v := e.Value.(*cached)
	delete(c.items, v.key)
	c.lru.Remove(e)
	c.stats.Bytes -= v.size
	c.stats.Entries--
}
func (c *responseCache) get(k variant) *cached {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.items[k]; e != nil {
		v := e.Value.(*cached)
		if c.now().Before(v.expires) {
			c.stats.Hits++
			c.lru.MoveToFront(e)
			return v
		}
		c.remove(e)
	}
	c.stats.Misses++
	return nil
}
func (c *responseCache) put(v *cached) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v.size > c.cfg.Bytes || !c.now().Before(v.expires) {
		return
	}
	if e := c.items[v.key]; e != nil {
		c.remove(e)
	}
	for c.stats.Entries >= c.cfg.Entries || c.stats.Bytes+v.size > c.cfg.Bytes {
		c.remove(c.lru.Back())
	}
	c.items[v.key] = c.lru.PushFront(v)
	c.stats.Entries++
	c.stats.Bytes += v.size
}
func (c *responseCache) snapshot() cacheStats { c.mu.Lock(); defer c.mu.Unlock(); return c.stats }
func (v *cached) serve(w http.ResponseWriter, now time.Time) {
	for k, values := range v.header {
		w.Header()[k] = append([]string(nil), values...)
	}
	w.Header().Set("Age", strconv.FormatInt(int64(now.Sub(v.origin)/time.Second), 10))
	w.Write(v.body)
}

// Cache only complete, explicitly public representations with a known small length.
func (c *responseCache) capture(k variant, res *http.Response) {
	if res.StatusCode != 200 || res.ContentLength < 0 || res.ContentLength > int64(c.cfg.BodyBytes) || len(res.Trailer) > 0 {
		return
	}
	size := int(res.ContentLength)
	for _, v := range k {
		size += len(v)
	}
	for name, values := range res.Header {
		switch strings.ToLower(name) {
		case "date", "content-type", "content-encoding", "content-length", "cache-control", "vary":
		default:
			return
		}
		for _, v := range values {
			size += len(name) + len(v)
		}
	}
	if size > c.cfg.Bytes {
		return
	}
	for _, line := range res.Header.Values("Vary") {
		for _, field := range strings.Split(line, ",") {
			switch strings.ToLower(strings.TrimSpace(field)) {
			case "accept", "accept-language", "accept-encoding":
			default:
				return
			}
		}
	}
	var public bool
	var age int64
	for _, line := range res.Header.Values("Cache-Control") {
		for _, part := range strings.Split(line, ",") {
			d := strings.ToLower(strings.TrimSpace(part))
			if d == "public" {
				public = true
				continue
			}
			s, ok := strings.CutPrefix(d, "max-age=")
			if !ok || age != 0 {
				return
			}
			n, e := strconv.ParseInt(s, 10, 32)
			if e != nil || n <= 0 {
				return
			}
			age = n
		}
	}
	if !public || age <= 0 {
		return
	}
	now := c.now()
	origin := now
	if date := res.Header.Get("Date"); date != "" {
		var e error
		origin, e = http.ParseTime(date)
		if e != nil || origin.After(now) {
			return
		}
	}
	expires := origin.Add(time.Duration(age) * time.Second)
	if ceiling := now.Add(c.cfg.TTL); ceiling.Before(expires) {
		expires = ceiling
	}
	if !now.Before(expires) {
		return
	}
	v := &cached{key: k, header: res.Header.Clone(), origin: origin, expires: expires, size: size, body: make([]byte, 0, int(res.ContentLength))}
	res.Body = &captureBody{ReadCloser: res.Body, entry: v, cache: c}
}

type captureBody struct {
	io.ReadCloser
	entry *cached
	cache *responseCache
}

func (b *captureBody) Read(p []byte) (int, error) {
	n, e := b.ReadCloser.Read(p)
	v := b.entry
	if v != nil {
		if n > cap(v.body)-len(v.body) {
			b.entry = nil
		} else {
			v.body = append(v.body, p[:n]...)
			if e != nil {
				b.entry = nil
				if e == io.EOF && len(v.body) == cap(v.body) {
					b.cache.put(v)
				}
			}
		}
	}
	return n, e
}
