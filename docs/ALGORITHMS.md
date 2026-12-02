# Traffic algorithms

## Dispatch

The loader sorts routes once by descending priority, descending path length, exact before prefix, then method-specific before wildcard. Equal selectors at equal priority are a startup error. Matching scans up to 256 entries. Prefixes end on segment boundaries. A high-priority prefix can intentionally shadow a lower-priority exact route.

Each pool scans at most 64 endpoints under its own mutex. Selection reserves one active slot before unlocking. A handler holds that slot while copying the response body. Saturation sheds load immediately with 503. The limit counts concurrent HTTP requests per configured node in this pool. Independent pools pointing to the same address have independent limits.

* Round robin rotates the starting index after every admission. It suits similar nodes and request costs.
* Smooth weighted round robin adds each eligible weight to its running score, chooses the maximum and subtracts the eligible weight sum from the winner. For weights 3 and 1, both start at zero and the heavier node receives three of four admissions over a complete stable cycle. Eligibility changes reset excluded scores.
* Least active scans for the smallest reservation count and rotates ties. It responds to slow streams and variable work. It cannot see work on another gateway replica or backend work that outlives the HTTP request.

## Token buckets

A route owns a map from TCP peer IP to an element in a recency list. An arrival under the route mutex adds elapsed seconds multiplied by refill rate, clamps at burst, then spends one whole token if available. Fractional tokens survive denials. Retry-After rounds the wait up to whole seconds. A shared NAT address shares a bucket.

The least-recently-seen end of the list makes idle cleanup amortized O(1) per removed client. Cleanup is lazy on access. Once full, the table denies new identities until an idle entry expires. Evicting active clients on demand would let rotating identities replenish their allowances. Validation requires idle time to cover a full refill.

## Failure windows

Each endpoint counts failed completions in a fixed window anchored at the first failure. Window boundaries can split a burst. Crossing the threshold opens the circuit and increments its generation. Cooldown expiry makes the endpoint eligible for limited probes on demand. Reservations plus successful probes cannot exceed the configured probe cohort. Neutral cancellation frees a probe slot. A failed probe reopens immediately. Completing the full successful cohort closes the circuit. Each completion carries its original generation, so an old response can release capacity without changing the current circuit.
