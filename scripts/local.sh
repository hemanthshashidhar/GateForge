#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p .local
go build -o .local/backend ./cmd/backend
go build -o .local/gateforge ./cmd/gateforge
pids=()
cleanup() { if (( ${#pids[@]} )); then kill "${pids[@]}" 2>/dev/null || true; wait || true; fi; }
trap cleanup EXIT
trap 'exit 0' INT TERM
for n in 1 2; do
  .local/backend -listen "127.0.0.1:810$n" -control "127.0.0.1:820$n" -id "$n" >".local/backend$n.log" 2>&1 &
  pids+=("$!")
done
export GATEFORGE_ADMIN_KEY="${GATEFORGE_ADMIN_KEY:-local-admin-example}"
export GATEFORGE_API_KEY="${GATEFORGE_API_KEY:-local-api-example}"
.local/gateforge serve config/local.yaml >.local/gateway.log 2>&1 &
pids+=("$!")
echo "$!" >.local/gateway.pid
echo "Gateway starting on http://127.0.0.1:8080. Ctrl-C stops the demo."
wait -n
