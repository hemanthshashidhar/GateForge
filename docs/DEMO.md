# Reproduce the local demonstration

## Start and inspect

From the repository root, start one of the following environments. Both use the same loopback ports.

```bash
# Docker Engine with Compose v2
docker compose up -d --build --wait
docker compose ps
python3 scripts/demo.py
python3 scripts/monitoring.py
docker compose logs --tail=10 gateway
docker compose down
```

```bash
# Native Go, Linux/macOS shell, no monitoring containers
go mod download
./scripts/local.sh
# In a second terminal
python3 scripts/demo.py
```

The launcher builds both binaries under .local, starts two backends, writes logs and the gateway PID there, and stops its children on Ctrl-C. Python scripts use only the standard library. Run the walkthrough on an otherwise idle demo so concurrent benchmark traffic cannot affect the exact distribution assertions.

## Inspect a single request

```bash
curl -i 'http://127.0.0.1:8080/api/items?q=books'
curl -i http://127.0.0.1:8080/private -H 'X-Api-Key: local-api-example'
curl -s http://127.0.0.1:9091/routes -H 'X-Admin-Key: local-admin-example'
curl -s http://127.0.0.1:9091/upstreams -H 'X-Admin-Key: local-admin-example'
curl -s http://127.0.0.1:9091/stats -H 'X-Admin-Key: local-admin-example'
curl -s http://127.0.0.1:9091/metrics -H 'X-Admin-Key: local-admin-example'
curl -i http://127.0.0.1:8080/asset
curl -i http://127.0.0.1:8080/asset
curl -s http://127.0.0.1:9091/cache -H 'X-Admin-Key: local-admin-example'
```

The second eligible asset request within five seconds carries Age. Cache hits still receive a fresh request ID. For the provisioned dashboard, open http://127.0.0.1:3000/d/gateforge and sign in as admin with local-grafana-example. Prometheus targets are at http://127.0.0.1:9090/targets. Allow at least two scrapes for a rate query.

## Controlled failures

Backend 1 listens on 8101 and accepts control requests on 8201. Backend 2 uses 8102 and 8202. POST one of unhealthy, healthy, fail, temporary, slow or reset to its control listener. Unhealthy changes only health responses. Fail returns persistent application 503s. Temporary returns three application failures. Slow inserts three seconds into the normal application handler. Reset clears the flags. The static asset and health handler are separate.

```bash
curl -X POST http://127.0.0.1:8201/control/unhealthy
curl -s http://127.0.0.1:9091/upstreams -H 'X-Admin-Key: local-admin-example'
curl -X POST http://127.0.0.1:8201/control/reset
```

The automated walkthrough waits for observed health thresholds, checks round robin, weighted and least-active tie distribution, checks authentication and 429, isolates backend 1 with application failures, waits for a real recovery probe, induces a 504 and sends 48 requests with 12 concurrent workers. It restores the demo flags on exit. See INTERVIEW_GUIDE.md for a five-minute presentation.
