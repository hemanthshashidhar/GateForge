# Threat model

The public listener accepts untrusted HTTP clients. Config files, environment credentials, operating system, DNS resolver, configured upstreams and the private demo container network are trusted. An operator able to edit configuration can select internal network destinations. Backend controls and the bundled monitoring credentials are local demonstration facilities.

## Trust boundaries

* Routes select only configured origins. Request Host, query, absolute-form URI and forwarding headers cannot choose the destination. Environment proxy settings are disabled on the shared transport. External HTTPS uses normal certificate verification and the system CA bundle.
* Forwarded, X-Forwarded-* and X-Real-IP are discarded. The gateway writes peer IP and its HTTP scheme. There is no trusted front-proxy exception. A preceding proxy or NAT groups its clients under one rate budget.
* Protected application routes compare SHA-256 digests of API keys in constant time. Administrative reads require a separate secret via X-Admin-Key or Bearer. GateForge consumes its own key headers. Ordinary application Authorization and Cookie headers can reach the configured backend.
* Request IDs are replaced with random 128-bit identifiers. Request logs contain route and node IDs, method, status, timing and retries. Header values, paths, queries and bodies are excluded. Metrics use configured identifiers and bounded status classes.
* Each listener admits 512 TCP connections. Header reads expire after 5 seconds, complete request reads after 30 seconds, idle connections after 60 seconds and writes after two minutes. Header limit is 32 KiB subject to Go's reader buffer allowance. Per-node capacity also bounds streaming exchanges.
* Cache access requires an exact configured GET without query or body and a narrow request-header allowlist. Credentials, cookies, conditional requests and ranges bypass it. Responses must declare public and positive max-age, fit the body limit, and use supported response headers and Vary fields. A backend declaring a representation public is a trust decision.

## Remaining exposure

Public and admin listeners speak plaintext HTTP in this release. Use the loopback defaults. The Compose network admits other services to the demo backend control ports and the admin credential is intentionally synthetic. A public deployment needs secure ingress, credential rotation, network isolation, hardened monitoring images and operational review.

Rate limiting is local, keyed by peer IP and runs after parsing headers. It cannot absorb volumetric denial of service. Per-route bounds add with configuration size. TLS trust follows system DNS and CA policy, without destination pinning. Operator-supplied route priorities can shadow protection. Backend authorization must account for its own path normalization and aliases.

The gateway cannot revoke data cached on another replica, undo a partial upload, or hide secret values that a backend explicitly includes in a public response. No response payload inspection or DLP is performed.
