package main

import (
	"context"
	"gateforge/internal/gateway"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestShutdownDrains(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	listener := make(chan string, 1)
	s := gateway.Server("127.0.0.1:0", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(started); <-release; w.WriteHeader(204) }))
	s.BaseContext = func(l net.Listener) context.Context { listener <- l.Addr().String(); return context.Background() }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	monitorStopped := make(chan struct{})
	go func() {
		done <- serve(ctx, []*http.Server{s}, func(ctx context.Context) { <-ctx.Done(); close(monitorStopped) })
	}()
	addr := <-listener
	result := make(chan int, 1)
	go func() {
		res, e := http.Get("http://" + addr)
		if e != nil {
			result <- 0
			return
		}
		res.Body.Close()
		result <- res.StatusCode
	}()
	<-started
	cancel()
	<-monitorStopped
	select {
	case <-done:
		t.Fatal("abandoned live handler")
	default:
	}
	close(release)
	if code := <-result; code != 204 {
		t.Fatal(code)
	}
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown stalled")
	}
}
