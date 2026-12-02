package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Exchange one fragment in each direction before permitting EOF.
func TestStreamingLease(t *testing.T) {
	firstUpload := make(chan struct{})
	finish := make(chan struct{})
	g, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			return
		}
		var b [1]byte
		if _, e := io.ReadFull(r.Body, b[:]); e != nil || b[0] != 'a' {
			t.Error("first upload fragment", e)
			return
		}
		close(firstUpload)
		if _, e := io.ReadAll(r.Body); e != nil {
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "x")
		http.NewResponseController(w).Flush()
		select {
		case <-finish:
			io.WriteString(w, "y")
		case <-r.Context().Done():
		}
	})
	s := httptest.NewServer(g)
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	rd, wr := io.Pipe()
	defer wr.Close()
	req, _ := http.NewRequestWithContext(ctx, "POST", s.URL+"/api/stream", rd)
	result := make(chan *http.Response, 1)
	go func() { res, _ := http.DefaultClient.Do(req); result <- res }()
	if _, e := wr.Write([]byte("a")); e != nil {
		t.Fatal(e)
	}
	select {
	case <-firstUpload:
	case <-ctx.Done():
		t.Fatal("gateway buffered upload")
	}
	wr.Close()
	res := <-result
	if res == nil {
		t.Fatal("missing response")
	}
	defer res.Body.Close()
	var b [1]byte
	if _, e := io.ReadFull(res.Body, b[:]); e != nil || b[0] != 'x' {
		t.Fatal("missing first response fragment", e)
	}
	active := 0
	for _, n := range g.nodes() {
		active += n.Active
	}
	if active != 1 {
		t.Fatal("stream lost reservation", active)
	}
	close(finish)
	body, e := io.ReadAll(res.Body)
	if e != nil || string(body) != "y" {
		t.Fatal(string(body), e)
	}
}
