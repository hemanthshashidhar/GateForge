package main

import (
	"context"
	"errors"
	"fmt"
	"gateforge/internal/gateway"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

func run(ctx context.Context, args []string) error {
	if len(args) == 2 && args[0] == "probe" {
		return probe(ctx, args[1])
	}
	if len(args) != 2 || (args[0] != "validate" && args[0] != "serve") {
		return errors.New("usage: gateforge validate|serve FILE.yaml")
	}
	f, e := os.Open(args[1])
	if e != nil {
		return e
	}
	defer f.Close()
	c, e := gateway.Load(f)
	if e != nil {
		return e
	}
	if args[0] == "validate" {
		fmt.Println("configuration valid")
		return nil
	}
	g := gateway.New(c)
	defer g.Close()
	if e := g.Credentials(os.Getenv); e != nil {
		return e
	}
	servers := []*http.Server{gateway.Server(c.Listen, g), gateway.Server(c.Admin, g.Admin())}
	return serve(ctx, servers, g.Monitor)
}
func serve(ctx context.Context, servers []*http.Server, monitor func(context.Context)) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var listeners []net.Listener
	for _, s := range servers {
		l, e := net.Listen("tcp", s.Addr)
		if e != nil {
			return e
		}
		defer l.Close()
		listeners = append(listeners, gateway.LimitConnections(l, 512))
	}
	var workers sync.WaitGroup
	workers.Add(1)
	go func() { defer workers.Done(); monitor(ctx) }()
	errs := make(chan error, len(servers))
	for i, s := range servers {
		go func() { errs <- s.Serve(listeners[i]) }()
	}
	var failure error
	select {
	case <-ctx.Done():
	case failure = <-errs:
	}
	stop()
	deadline, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, s := range servers {
		if e := s.Shutdown(deadline); e != nil {
			s.Close()
			failure = errors.Join(failure, e)
		}
	}
	workers.Wait()
	return failure
}
func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if e := run(ctx, os.Args[1:]); e != nil {
		slog.Error("gateway stopped", "error", e)
		os.Exit(1)
	}
}
