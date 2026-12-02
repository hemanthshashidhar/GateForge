# Architecture

GateForge runs one Go process with two independent HTTP servers. One handles application traffic. The other serves read-only operational snapshots and Prometheus exposition after authenticating the caller. The demo runs its two upstreams in separate processes so process failure really severs network connectivity.

```mermaid
flowchart LR
 Client --> Listener[Bounded listener]
 Listener --> Route[Validate target and match route]
 Route --> Auth[API key and token bucket]
 Auth --> Cache[Public GET cache]
 Cache --> Proxy[ReverseProxy]
 Proxy --> Pool[Reserve upstream]
 Pool --> Transport[Shared HTTP transport]
 Transport --> A[Backend A]
 Transport --> B[Backend B]
 Monitor[Health workers] --> A
 Monitor --> B
 Monitor --> Pool
 Prom[Prometheus] --> Admin[Protected admin listener]
 Grafana --> Prom
```

Startup loads one YAML document, validates dependencies, sorts routes, resolves environment credentials, binds both sockets and starts the monitor. Unknown health initially excludes each node. An unsuccessful second bind closes the first listener. SIGINT or SIGTERM cancels the monitor and starts graceful drain.

The gateway creates a per-request ReverseProxy and attempt object. They carry request-local state and delegate socket pooling to one long-lived Transport. This keeps retry selection before final response commitment. The body flows through the standard library copier. A successful cache candidate tees at most the configured object size while streaming. A cache hit still passes authentication and rate admission.

The control surface reads counters and copies pool state under short locks. Serialization happens after releasing those locks. Individual snapshots are internally synchronized. Multiple pools do not share one transaction. Prometheus and Grafana can stop independently of the request path.

## Code map

| Location | Responsibility |
|---|---|
| cmd/gateforge | CLI, dual listeners, startup and drain |
| cmd/backend | Identifiable demo service and separate failure controls |
| internal/gateway/config.go | Strict parsing, validation, precedence and rewriting |
| internal/gateway/proxy.go | HTTP lifecycle, transport, retries, status and request records |
| internal/gateway/traffic.go | Reservations, scheduler, breaker and limiter |
| internal/gateway/health.go | Bounded probe batches |
| internal/gateway/listener.go | TCP admission |
| internal/gateway/cache.go | Public response eligibility and bounded LRU |
| internal/gateway/admin.go | Credentials, statistics, exposition and inspection |
| config, monitoring | Local and Compose configuration, scrape and dashboard provisioning |
| scripts | Local launcher, failure walkthrough and load harness |

The scheduler and breaker share the same pool lock because a breaker permit and an active request slot must be acquired together. No network operation runs under that lock. The system favors a small number of concrete types over a pluggable middleware ecosystem. There is one runtime module dependency for YAML.
