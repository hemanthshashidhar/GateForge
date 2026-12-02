# Configuration reference

Run `go run ./cmd/gateforge validate config/local.yaml` before serving. YAML is limited to one document of at most 1 MiB. Unknown struct fields and duplicate mapping keys are rejected. Credential presence is checked at serve time to allow validation in an unprivileged build environment.

| Field | Meaning |
|---|---|
| listen, admin | Separate numeric IP:port listeners. Use loopback on the host. Compose explicitly binds container interfaces and publishes only to loopback. |
| body_bytes | Maximum forwarded request body, 1 byte to 1 GiB. The demo uses 1 MiB. |
| health | Path, interval between completed sweeps, per-probe timeout and consecutive fail/recover thresholds. |
| breaker | Failed completions per fixed window, cooldown and successful half-open probes required. |
| pools | 1–64 named groups, each with algorithm, per-node active limit (1–4096), and 1–64 nodes. |
| nodes | Unique ID, administrator-supplied HTTP(S) origin without path, credentials or query, and integer weight 1–100. |
| routes | 1–256 selectors. ID, path, exact/prefix match, pool and timeout are required. |
| method, priority | Empty method accepts all supported incoming methods. Higher integer priority wins. |
| rewrite | Replace the matched path while preserving its suffix and the query. Omit to preserve path. |
| key_env | Environment variable providing the expected X-Api-Key. Minimum 16 bytes and distinct from the admin key. |
| retries | 0–2 extra attempts for bodyless GET/HEAD. A route-wide token budget admits up to five retries per second with burst five. |
| rate | Tokens per_second, burst, maximum clients, idle duration. Idle must cover a full refill. |
| cache | Exact public GET only. Configure entries, bytes, body_bytes and ttl. Caching is disabled when omitted. |

```yaml
- id: catalog
  method: GET
  match: prefix
  path: /catalog
  rewrite: /v1
  priority: 10
  pool: main
  timeout: 800ms
  retries: 1
  rate: {per_second: 20, burst: 40, clients: 512, idle: 1m}
```

This maps GET /catalog/items?q=1 to /v1/items?q=1 on an eligible main node. /catalogue is outside that prefix. Precedence is priority, longest matching path, exact, then method-specific. Ambiguous identical selectors fail validation. Operators own the security consequences of overlapping routes. Use prefix protection for an entire subtree, including its trailing-slash variant.

Paths are case sensitive. Paths containing dot segments, repeated slashes, encoded slashes, backslashes, semicolons, percent literals or controls are rejected; ordinary encoded characters are normalized when forwarding. Query strings must parse successfully. Application routes intentionally do not implement arbitrary TCP forwarding, upgrades or request trailers.

Configuration is static for a process lifetime. Restart to apply a new validated file. Budget total memory across configured routes: per-route capacities add together, and in-flight bodies and Go runtime overhead are additional to cache storage.
