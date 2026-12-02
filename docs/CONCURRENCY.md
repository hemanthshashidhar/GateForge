# Concurrency and lifetime

The HTTP server runs handlers concurrently. Route configuration is sorted before serving and then treated as immutable. Request-local forwarding decisions stay with the handler. A bounded listener reserves a permit before Accept and a connection wrapper returns it once on Close. A full listener leaves excess arrivals in the kernel backlog. Public and administrative listeners have separate budgets.

Each pool mutex serializes eligibility, scheduler state, active reservations, breaker transitions and health results. Unlocking between selection and reservation would let many goroutines observe the same free slot. Holding the lock across RoundTrip would serialize network I/O. The selected lease instead lives until completion. The generation check on completion prevents an ABA problem when a circuit has reopened and closed since dispatch.

Each limited route has a separate mutex. The map and recency list change together within a critical section. A map lookup followed by an unlocked decrement would oversubscribe the burst. Cleanup latency can spike after many clients expire together, though configured client capacity bounds the work.

One monitor starts a batch of four workers, feeds them an unbuffered job channel, closes it and joins the workers before scheduling another batch. Cancellation propagates to HTTP probes and unblocks the producer. A slow endpoint increases the sweep duration. Time between sweeps is measured after batch completion.

Shutdown closes admissions, drains handlers with a shared five-second deadline and joins the monitor. The transport owns its connection pool and closes idle sockets on exit. Timers and contexts have request or sweep lifetimes. Run `go test -race ./...` to check executed interleavings. The detector cannot prove absence of deadlocks or races in unexecuted paths.
