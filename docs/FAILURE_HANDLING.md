# Failure handling

A new request first competes for a bounded connection and route admission. A rate rejection returns 429 with Retry-After. Cache hits finish here. The route deadline begins before the first network attempt and covers backoff and body transfer. Network operations inherit the client context.

| Condition before final response headers | Outcome |
|---|---|
| Invalid target, upgrade, CONNECT or request trailers | 400 |
| No route / denied credential | 404 / 401 |
| Known oversized body or streaming limit error observed by transport | 413 |
| No eligible upstream, including full bulkheads | 503 |
| Dial, TLS or protocol failure | 502 |
| Overall deadline expires | 504 |
| Backend response including 4xx or 5xx | Original response, subject to retry eligibility |

A rolling pool cursor chooses among healthy, unsaturated nodes whose circuit permits admission. Health uses active GET probes, treats only 2xx as success and follows no redirects. Circuits instead use application exchanges. Transport failures, interrupted upstream reads, deadlines during network exchange and 5xx count as failures. Other completed statuses count as success. Caller cancellation is neutral. Healthy probes alone cannot close an open circuit.

Bodyless GET and HEAD can retry transport errors and HTTP 502/503/504 before forwarding a final response. Each retry needs an unused eligible node, a route retry token and remaining time. Full jitter samples a delay below 10 ms on the first retry and 20 ms on the second. A failed attempt consumes a reservation until an alternative has been chosen. If none exists, the original result is returned. A retry token can be consumed during unsuccessful alternative selection. The transport also implements Go's own connection-reuse recovery for safe cases.

The gateway strips idempotency marker headers before forwarding. There is no request body replay buffer or application-level retry for writes. Once headers have reached the caller, the gateway cannot replace them with a JSON error. A failed stream is interrupted. A body limit caps bytes sent upstream; a streaming upstream can see a partial request or respond early. Applications requiring atomic writes must stage and validate their inputs.

This design bounds retry amplification across simultaneous requests to one process. Adding replicas multiplies local budgets. The per-node bulkhead sheds overload immediately; queueing at this layer would consume memory and deadline while masking load.
