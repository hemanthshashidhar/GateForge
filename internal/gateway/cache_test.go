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

func TestCacheIsolation(t *testing.T) {
	var calls atomic.Int32
	g, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			return
		}
		calls.Add(1)
		w.Header().Set("Cache-Control", "public, max-age=30")
		w.Header().Set("Vary", "Accept-Language")
		io.WriteString(w, "hello "+r.Header.Get("Accept-Language"))
	})
	get := func(lang, header, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Accept-Language", lang)
		if header != "" {
			r.Header.Set(header, "sensitive")
		}
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		return w
	}
	for _, lang := range []string{"en", "fr", "en"} {
		if w := get(lang, "", "/asset"); w.Body.String() != "hello "+lang {
			t.Fatal(w.Body)
		}
	}
	if calls.Load() != 2 || g.caches["asset"].snapshot().Hits != 1 {
		t.Fatal("cache reuse", calls.Load())
	}
	for _, h := range []string{"Authorization", "Cookie", "X-Api-Key", "Cache-Control", "Range", "If-None-Match"} {
		get("en", h, "/asset")
	}
	get("en", "", "/asset?a=b")
	if calls.Load() != 9 {
		t.Fatal(calls.Load())
	}
	for _, tc := range []struct{ k, v string }{{"Vary", "User-Agent"}, {"Set-Cookie", "id=1"}, {"Cache-Control", "private"}, {"Cache-Control", "public, no-store, max-age=30"}, {"Cache-Control", "public, max-age=0"}, {"Age", "60"}} {
		c := newCache(CacheConfig{2, 1024, 256, time.Minute}, time.Now)
		h := http.Header{}
		h.Set("Cache-Control", "public, max-age=30")
		h.Set(tc.k, tc.v)
		r := &http.Response{StatusCode: 200, ContentLength: 1, Header: h, Body: io.NopCloser(strings.NewReader("a"))}
		c.capture(variant{}, r)
		io.ReadAll(r.Body)
		if c.snapshot().Entries != 0 {
			t.Fatal(tc)
		}
	}
	g.Check(context.Background())
}
func TestCacheBounds(t *testing.T) {
	now := time.Now()
	c := newCache(CacheConfig{3, 6, 4, time.Minute}, func() time.Time { return now })
	put := func(k string) { c.put(&cached{key: variant{k}, size: 3, expires: now.Add(time.Second)}) }
	put("a")
	put("b")
	c.get(variant{"a"})
	put("c")
	if c.get(variant{"b"}) != nil || c.snapshot().Bytes != 6 {
		t.Fatal("byte LRU")
	}
	c.cfg.Entries = 2
	c.cfg.Bytes = 100
	put("d")
	if c.get(variant{"a"}) != nil || c.snapshot().Entries != 2 {
		t.Fatal("entry LRU")
	}
	now = now.Add(time.Second)
	if c.get(variant{"d"}) != nil {
		t.Fatal("stale hit")
	}
}
