# Reading GateForge as a Python developer

Start with `go test ./internal/gateway -run TestPool -v`. Follow one incoming request in `proxy.go`, then follow the reservation it holds in `traffic.go`. Return to the tests when a type's ownership is unclear.

| Go construct | Where to read it | How it affects this gateway |
|---|---|---|
| Packages and exported identifiers | cmd/gateforge/main.go, internal/gateway/config.go | The command imports gateway.Load. A capitalized name is exported. Lowercase match stays inside the package. The internal directory also restricts imports by other modules. |
| Structs and tags | Config, Route, CacheConfig | These typed records serve a role similar to Python dataclasses. YAML tags choose external names. An omitted integer is zero, so validation distinguishes sensible defaults from invalid limits. |
| Slices and maps | Config.Routes, Config.Pools | A slice is a typed view of an underlying array. Sorting Routes changes the compiled precedence. A map stores named pools. Configuration is frozen by convention before serving. |
| Pointers and receivers | pool.take, lease.release | A *pool refers to shared scheduler state. Copying a pool value after using its mutex would copy the lock while still sharing endpoint pointers. Mutation methods therefore use pointer receivers. |
| Interfaces | upstreamAttempt.RoundTrip, Gateway.ServeHTTP | Implementing the required method satisfies http.RoundTripper or http.Handler implicitly. There is no subclass declaration. The standard reverse proxy can use the custom dispatcher as its transport. |
| Errors and defer | run and serve in cmd/gateforge | Go returns errors as values, checked at each boundary. Deferred cleanup closes listeners even when the second bind fails. In a handler, deferred release covers early returns and panics during body copying. |
| Goroutines and channels | health.go | Four goroutines consume typed jobs from a channel. Sending blocks until a worker is available. Closing the channel ends each worker loop. A WaitGroup joins all workers. |
| Mutexes | pool.take and limiter.allow | These lock compound decisions spanning multiple fields. Concurrent Go routines can execute on different cores. A Python GIL analogy does not make a multi-step admission decision safe. |
| Atomics | cmd/backend/main.go | atomic.Bool toggles a failure flag without a mutex. CompareAndSwap reserves one simulated temporary failure without overspending the counter. Compound pool state needs a wider critical section. |
| Context | ServeHTTP, Monitor, TestCancellationAndDeadline | Context carries cancellation and deadlines. Passing it into the outbound request lets a disconnected client release upstream work. Calling cancel releases timer resources. |
| Handlers and middleware | observedWriter in admin.go and ServeHTTP | The handler receives a writer and request. Wrapping the writer records the committed status. Unwrap lets ResponseController discover flushing support needed by streamed responses. |
| Allocation and GC | captureBody.Read and newCache | Appending within a preallocated slice avoids repeated growth. The cache retains references until eviction or expiry on access. Garbage collection can reclaim unreachable objects later; evicting a record does not instantly lower process RSS. |
| Zero values | TestBreaker and circuit | Numeric counters start at zero. An explicit closed state makes startup observable. A nil lease signals no capacity and is checked before dereferencing. |

## Three exercises

1. Run `go test -race ./... -run 'TestPool|TestBreaker'`. Read where each goroutine acquires its lease. Predict how two goroutines could exceed a limit if active were incremented after unlocking. The race detector observes unsynchronized memory accesses in executed paths. Logical races can survive a race-detector run.
2. Run `go test ./internal/gateway -run TestLimiter -v`. A closure returns a time variable controlled by the test. Moving that variable advances refill time without sleeping. Contrast this with the deadline integration test, where a real HTTP request must reach a real timer.
3. Run `go test ./internal/gateway -run '^$' -bench BenchmarkSelect -benchmem -count=3`. ns/op measures the benchmarked operation; B/op and allocs/op track heap allocation. The lease escapes the selecting function. Use `go test -gcflags='-m' ./internal/gateway` to inspect compiler decisions before making an optimization.

Go's scheduler multiplexes goroutines over operating-system threads. More goroutines can overlap network waits on a two-core machine. More CPU-bound workers do not create more physical cores. Compare the concurrent client measurements in BENCHMARKS.md with the single-threaded microbenchmarks.
