# Local performance measurements

The host reported an AMD A4-9125 at two cores, 14,931 MiB RAM, Fedora 44 and Linux 7.3.4 x86-64. Measurements used Go 1.27.4 linux/amd64 inside a rootless Debian Bookworm builder container on that host. There were no CPU quotas. Actual hardware differed from the target development laptop.

## End to end

The standard-library Python client used one persistent HTTP/1.1 connection per worker. The direct case sent GET / to backend 1. The proxied case sent GET /api to the gateway and distributed it across two identical backend processes. Both returned a 43-byte JSON payload with a one-character instance identifier. The request body was empty. Server code, client, health checks, JSON access logging and file I/O shared the same host. The gateway used the main round-robin route, 64 active slots per node and a 2 s deadline. Caching, retries and rate limits were disabled on this route.

One five-second closed-loop sample per target and level followed the functional walkthrough. The direct baseline had a single backend; the proxy had two. Both perform identical application work per call. This comparison measures these complete local configurations. It does not isolate the incremental cost of proxy code. No coordinated-omission correction or confidence intervals. Node counts, elapsed time, end RSS and CPU samples are in [load.jsonl](benchmarks/load.jsonl).

| Workers | Target | Requests/s | p50 ms | p95 ms | p99 ms | Gateway CPU % of one core | Gateway RSS KiB at end |
|---:|---|---:|---:|---:|---:|---:|---:|
| 1 | Direct | 1859.2 | 0.482 | 0.800 | 1.335 | 0.0 | 14492 |
| 1 | Proxy | 752.7 | 1.213 | 2.017 | 2.809 | 47.2 | 15532 |
| 8 | Direct | 1963.7 | 3.380 | 9.473 | 13.247 | 0.0 | 15532 |
| 8 | Proxy | 1323.6 | 5.367 | 11.792 | 15.924 | 61.3 | 15644 |
| 32 | Direct | 1969.3 | 12.892 | 40.454 | 61.006 | 0.4 | 15644 |
| 32 | Proxy | 1262.3 | 21.955 | 55.265 | 77.912 | 54.9 | 16132 |

All six samples had zero HTTP errors, transport errors and 429s. At eight workers the gateway distributed 6,625 requests as 3,313 and 3,312. Going from 8 to 32 workers increased tail latency and reduced proxied throughput in this run. CPU is the gateway's process time divided by elapsed time. RSS is a single end-of-sample observation, not peak memory. The end-to-end sample predates addition of the opt-in cache.

## Components

Three timed runs with the Go benchmark harness reported the following medians. The route fixture included the optional asset route. Selection includes acquisition and release; breaker eligibility measures the closed-state predicate without a lock. The limiter benchmark repeatedly addresses one IP, including denials. Background container tooling shared this machine during component measurements. See [micro.txt](benchmarks/micro.txt).

| Operation | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| Route match | 192.2 | 0 | 0 |
| Token bucket | 381.5 | 0 | 0 |
| Pool select and release | 781.1 | 24 | 1 |
| Breaker eligibility | 8.586 | 0 | 0 |

## Reproduce

```bash
go test ./internal/gateway -run '^$' -bench . -benchmem -count=3
./scripts/local.sh
# Second terminal, Linux process sampling
python3 scripts/load.py --seconds 5 --gateway-pid "$(cat .local/gateway.pid)"
# Omit --gateway-pid for use with Compose.
```

For CPU profiling use `go test ./internal/gateway -run '^$' -bench BenchmarkSelect -benchtime=3s -cpuprofile=/tmp/gateforge.prof -o /tmp/gateforge.test` followed by `go tool pprof -top /tmp/gateforge.test /tmp/gateforge.prof`. Compare longer repeated samples and place the load generator on a separate machine before drawing capacity conclusions.
