"""Exercise only fixed loopback listeners. Run with the demo stack idle."""
import collections
import concurrent.futures
import http.client
import json
import os
import time

ADMIN = {"Authorization": "Bearer " + os.getenv("GATEFORGE_ADMIN_KEY", "local-admin-example")}


def call(port, path, method="GET", headers=None):
    c = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
    try:
        c.request(method, path, headers=headers or {})
        r = c.getresponse()
        return r.status, r.read().decode(), r.getheader("X-Instance")
    finally:
        c.close()


def control(n, mode):
    assert call(8200 + n, "/control/" + mode, "POST")[0] == 204


def state():
    return json.loads(call(9091, "/upstreams", headers=ADMIN)[1])


def until(check):
    end = time.monotonic() + 12
    while time.monotonic() < end:
        if check():
            return
        time.sleep(.1)
    raise RuntimeError("deadline waiting for observed state")


def demo():
    for n in (1, 2):
        control(n, "reset")
    until(lambda: all(n["Healthy"] for n in state()))
    for path, expected in (("/api", [4, 4]), ("/weighted", [2, 6]), ("/least", [4, 4])):
        counts = collections.Counter(call(8080, path)[2] for _ in range(8))
        assert sorted(counts.values()) == expected, counts
        print(path, dict(counts))
    print("routing", call(8080, "/api/items?limit=3"))
    assert call(8080, "/private")[0] == 401
    assert call(8080, "/private", headers={"X-Api-Key": os.getenv("GATEFORGE_API_KEY", "local-api-example")})[0] == 200
    statuses = [call(8080, "/limited")[0] for _ in range(4)]
    assert 429 in statuses, statuses
    print("rate limiting", statuses)
    control(1, "unhealthy")
    until(lambda: all(not n["Healthy"] for n in state() if n["ID"] == "a"))
    assert all(call(8080, "/api")[2] == "2" for _ in range(5))
    print("health exclusion verified")
    control(1, "healthy")
    until(lambda: all(n["Healthy"] for n in state()))
    control(1, "fail")
    for _ in range(8):
        call(8080, "/api")
    circuit = lambda: next(n["Circuit"] for n in state() if n["Pool"] == "main" and n["ID"] == "a")
    assert circuit() == "open"
    print("main/a circuit open")
    control(1, "reset")
    def recovered():
        call(8080, "/api")
        return circuit() == "closed"
    until(recovered)
    print("probe closed circuit")
    control(1, "slow")
    assert 504 in [call(8080, "/api")[0] for _ in range(2)]
    control(1, "reset")
    print("upstream deadline verified")
    with concurrent.futures.ThreadPoolExecutor(12) as workers:
        statuses = list(workers.map(lambda _: call(8080, "/least")[0], range(48)))
    assert statuses == [200] * 48
    metrics = call(9091, "/metrics", headers=ADMIN)
    assert metrics[0] == 200 and "gateforge_request_seconds_bucket" in metrics[1]
    print("48 concurrent-scenario requests succeeded; authenticated histogram scrape succeeded")


if __name__ == "__main__":
    try:
        demo()
    finally:
        for instance in (1, 2):
            control(instance, "reset")
