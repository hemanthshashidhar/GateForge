package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"
)

func main() {
	addr := flag.String("listen", "127.0.0.1:8101", "listener")
	controlAddr := flag.String("control", "127.0.0.1:8201", "demo control listener")
	id := flag.String("id", "a", "instance")
	flag.Parse()
	var unhealthy, broken atomic.Bool
	var latency, remaining atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		if unhealthy.Load() {
			w.WriteHeader(503)
		}
		fmt.Fprintln(w, "health")
	})
	controls := http.NewServeMux()
	controls.HandleFunc("POST /control/{mode}", func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("mode") {
		case "healthy":
			unhealthy.Store(false)
		case "unhealthy":
			unhealthy.Store(true)
		case "fail":
			broken.Store(true)
		case "temporary":
			remaining.Store(3)
		case "slow":
			latency.Store(int64(3 * time.Second))
		case "reset":
			unhealthy.Store(false)
			broken.Store(false)
			latency.Store(0)
			remaining.Store(0)
		default:
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("GET /asset", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=30")
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintln(w, "GateForge public asset")
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if d := latency.Load(); d > 0 {
			select {
			case <-time.After(time.Duration(d)):
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("X-Instance", *id)
		w.Header().Set("Content-Type", "application/json")
		failed := broken.Load()
		for n := remaining.Load(); n > 0; n = remaining.Load() {
			if remaining.CompareAndSwap(n, n-1) {
				failed = true
				break
			}
		}
		if failed {
			w.WriteHeader(503)
		}
		json.NewEncoder(w).Encode(map[string]string{"instance": *id, "method": r.Method, "path": r.URL.Path})
	})
	ctrl := &http.Server{Addr: *controlAddr, Handler: controls, ReadHeaderTimeout: 3 * time.Second, IdleTimeout: 30 * time.Second}
	go func() {
		if e := ctrl.ListenAndServe(); e != http.ErrServerClosed {
			log.Fatal(e)
		}
	}()
	defer ctrl.Close()
	s := http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 3 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		s.Shutdown(c)
	}()
	if e := s.ListenAndServe(); e != http.ErrServerClosed {
		log.Fatal(e)
	}
}
