# GateForge

GateForge is a Go HTTP API gateway for exploring what happens when upstream capacity, latency and health change under concurrent traffic. It streams requests through a shared transport, reserves backend capacity atomically, sheds excess work, and exposes the decisions through a separate authenticated listener. Run the entire demonstration on a laptop.

```mermaid
flowchart LR
 Client --> Routes[Route and authenticate]
 Routes --> Limit[Token bucket]
 Limit --> Cache[Optional public cache]
 Cache --> LB[Scheduler and per-node breakers]
 LB --> A[Backend A]
 LB --> B[Backend B]
 Probes[Health workers] --> LB
 Admin[Admin and metrics] --> LB
 Prometheus --> Admin
 Grafana --> Prometheus
```

## Run it

Requires Docker Engine with Compose v2 and Python 3 for the walkthrough. Initial setup downloads the Go build dependencies and monitoring images. All workload and failure tests use local services.

```bash
docker compose up -d --build --wait
curl -i http://127.0.0.1:8080/api/items
python3 scripts/demo.py
python3 scripts/monitoring.py
docker compose down
```

Grafana is at http://127.0.0.1:3000/d/gateforge, with the demo login admin / local-grafana-example. Prometheus is at http://127.0.0.1:9090. The demo publishes ports on loopback. The monitoring password and application key can be overridden using .env.example.

For native development, install Go 1.27.x and a C compiler for race testing. From the repository root:

```bash
go mod download
go run ./cmd/gateforge validate config/local.yaml
./scripts/local.sh
# In another terminal
python3 scripts/demo.py
curl -s http://127.0.0.1:9091/upstreams -H 'X-Admin-Key: local-admin-example'
```

The launcher supplies synthetic credentials and runs until interrupted. To run only the gateway with existing configured upstreams:

```bash
export GATEFORGE_ADMIN_KEY=local-admin-example
export GATEFORGE_API_KEY=local-api-example
go run ./cmd/gateforge serve config/local.yaml
```

## Request path

| Mechanism | Behavior |
|---|---|
| Routing | Strict YAML, exact or segment prefix, optional method and prefix replacement. Priority, longest path, exactness and method specificity resolve overlaps. |
| Forwarding | Standard httputil.ReverseProxy, pooled net/http transport, context cancellation, streamed bodies, configured deadlines, hop-by-hop removal and fresh forwarding identity. |
| Balancing | Round robin for uniform nodes; smooth weighted round robin for capacity ratios; least active for variable service time. Selection and reservation share a pool lock. |
| Admission | Per-route, per-peer token buckets, fractional refill, bounded identity tables and lazy idle expiry. Per-node active limits return 503 when saturated. |
| Isolation | Active threshold-based health sweeps plus independent per-node closed/open/half-open breakers. Probe permits carry generations so old completions cannot corrupt recovered circuits. |
| Retry | Up to two configured extra attempts for bodyless GET/HEAD, alternate healthy nodes, jitter and a shared per-route retry budget within the original deadline. |
| Cache | Opt-in, exact public GET routes. Bounded LRU, TTL and explicit public max-age, variant keys, bypass for credentials, cookies, queries and unsupported representations. |
| Security | Constant-time credential verification, separate admin secret, bounded connections/headers/bodies, numeric bind addresses and fixed upstream origins. |
| Operations | Structured slog request events, Prometheus counters and histograms, eight Grafana panels, read-only status/routes/upstreams/stats/cache endpoints and graceful drain. |

```yaml
# One route inside routes; main refers to a configured pool.
- {id: catalog, path: /catalog, match: prefix, method: GET, pool: main, rewrite: /v1, timeout: 800ms, retries: 1}
```

A peer can select /catalog/books but cannot choose an outbound host. Unknown startup health denies admissions until successful probes. Health and breaker state apply to each node within its configured pool. The same origin in two pools has independent accounting.

## Observe a failure

Run `python3 scripts/demo.py` to exercise ten local scenarios, including an unhealthy node, a green health endpoint with failed application traffic, subsequent breaker recovery, and a deadline. Use `docker compose logs -f gateway` to follow request ID, selected upstream, route, duration, status and retry count. Header values, queries and bodies are excluded from request logs.

| Signal | Interpretation |
|---|---|
| rate(gateforge_requests_total[1m]) | Completed requests per second by route and HTTP class. |
| gateforge_request_seconds | Client-facing request duration histogram. Use sum by (le) before histogram_quantile across instances. |
| gateforge_upstream_header_seconds | Attempt time until upstream headers or transport error. Body transfer is outside this measurement. |
| gateforge_active, gateforge_selections_total | Current reservations and cumulative admissions by upstream. |
| gateforge_healthy, gateforge_circuit | Health 1 permits traffic; breaker values 0 closed, 1 open, 2 half-open. |
| gateforge_limited_total, gateforge_retries_total | Rate denials and dispatched extra attempts. |
| gateforge_cache_hits_total, gateforge_cache_misses_total | Eligible lookups, excluding bypassed traffic. |

## Verification and performance

```bash
make check
go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
go test ./internal/gateway -fuzz '^FuzzTarget$' -fuzztime=10s
make bench
python3 scripts/load.py --seconds 5
```

Tests use loopback HTTP servers, injected clocks and synchronization channels. Coverage includes route precedence, streaming limits, headers, retry eligibility, credential isolation, stale breaker generations, concurrent probing and shutdown drain. GitHub Actions builds the binaries and image, starts Compose, and runs the local demo.

On the actual two-core AMD host, the eight-worker five-second sample completed **1,323.6 proxied requests/s**, p50 **5.367 ms**, p95 **11.792 ms**, p99 **15.924 ms**, with **zero HTTP errors**. Direct backend throughput was 1,963.7 requests/s under the same client concurrency. At 32 workers, proxied p95 reached 55.265 ms. The run used an uncached route and a co-located load generator. Full configuration, raw samples, allocation measurements and limitations are in [Benchmarks](docs/BENCHMARKS.md).

## Explore the repository

| Start here | Contents |
|---|---|
| [Architecture](docs/ARCHITECTURE.md) | Component diagram, source map and lifecycle |
| [Algorithms](docs/ALGORITHMS.md) and [concurrency](docs/CONCURRENCY.md) | Selection, token accounting, generations, synchronization and bounded workers |
| [Configuration](docs/CONFIGURATION.md) | Fields, validation, routing examples and limits |
| [Failure handling](docs/FAILURE_HANDLING.md) and [threat model](docs/THREAT_MODEL.md) | Deadlines, protocol boundaries, retry rules and trust |
| [Demonstration](docs/DEMO.md) | Exact commands, controls and monitoring |
| [Go learning guide](docs/GO_LEARNING_GUIDE.md) | Codebase walkthrough for Python developers |
| [Interview guide](docs/INTERVIEW_GUIDE.md) | Five-minute presentation and ten implementation questions |
| [Progress checkpoint](docs/STATUS.md) | Checks executed, remaining work and verification boundaries |

## Scope and next improvements

This release uses plaintext HTTP/1.x listeners. HTTPS upstreams use the standard Transport, system trust store and negotiated protocol. Tunneling, WebSocket upgrades, inbound HTTP/2 deployment configuration and arbitrary request trailers are outside the supported protocol surface. Cache entries may stay stale until expiry and concurrent misses may fetch the same object. Host RAM usage includes in-flight network buffers, goroutine stacks and Go runtime overhead beyond configured storage budgets.

1. Characterize slow-client and long-stream behavior on separate load-generator hardware, including sustained profiles and repeated samples.
2. Add configurable secure ingress and credential rotation before considering exposed deployments.
3. Add atomic reload with explicit policy for in-flight generations and cache invalidation.
4. Evaluate shared rate limiting when deploying multiple replicas; define store-outage behavior as part of that design.

MIT licensed. No external API credentials, paid services or cluster are required.
