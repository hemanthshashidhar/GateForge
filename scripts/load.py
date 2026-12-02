"""Closed-loop HTTP/1.1 benchmark for the local GateForge demo."""
import argparse
import collections
import concurrent.futures
import http.client
import json
import math
import pathlib
import threading
import time
import os


def process(pid):
    if not pid:
        return None
    fields = pathlib.Path(f"/proc/{pid}/stat").read_text().split()
    return (int(fields[13]) + int(fields[14])) / os.sysconf("SC_CLK_TCK")


def run(port, path, concurrency, seconds, pid):
    barrier = threading.Barrier(concurrency + 1)
    deadline = [0.0]

    def worker():
        conn = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
        durations, statuses, nodes = [], collections.Counter(), collections.Counter()
        barrier.wait()
        while time.perf_counter() < deadline[0]:
            before = time.perf_counter_ns()
            try:
                conn.request("GET", path)
                res = conn.getresponse()
                res.read()
                statuses[res.status] += 1
                nodes[res.getheader("X-Instance", "unknown")] += 1
            except (OSError, http.client.HTTPException):
                statuses[0] += 1
                conn.close()
            durations.append((time.perf_counter_ns() - before) / 1e6)
        conn.close()
        return durations, statuses, nodes

    with concurrent.futures.ThreadPoolExecutor(concurrency) as executor:
        jobs = [executor.submit(worker) for _ in range(concurrency)]
        cpu = process(pid)
        start = time.perf_counter()
        deadline[0] = start + seconds
        barrier.wait()
        samples, statuses, nodes = [], collections.Counter(), collections.Counter()
        for job in jobs:
            values, counts, instances = job.result()
            samples.extend(values)
            statuses.update(counts)
            nodes.update(instances)
        elapsed = time.perf_counter() - start
    samples.sort()
    count = len(samples)
    result = dict(port=port, concurrency=concurrency, seconds=round(elapsed, 3),
                  requests=count, rps=round(count / elapsed, 1), statuses=statuses,
                  errors_pct=round(100 * sum(v for k, v in statuses.items() if not 200 <= k < 300) / count, 2),
                  limited=statuses[429], instances=nodes)
    for q in (50, 95, 99):
        result[f"p{q}_ms"] = round(samples[math.ceil(q * count / 100) - 1], 3)
    if pid:
        result["gateway_cpu_core_pct"] = round(100 * (process(pid) - cpu) / elapsed, 1)
        result["gateway_rss_kib_end"] = int(pathlib.Path(f"/proc/{pid}/statm").read_text().split()[1]) * os.sysconf("SC_PAGE_SIZE") // 1024
    print(json.dumps(result), flush=True)


if __name__ == "__main__":
    p = argparse.ArgumentParser()
    p.add_argument("--seconds", type=int, default=5, choices=range(1, 61))
    p.add_argument("--gateway-pid", type=int)
    args = p.parse_args()
    for clients in (1, 8, 32):
        for port, path in ((8101, "/"), (8080, "/api")):
            run(port, path, clients, args.seconds, args.gateway_pid)
