.PHONY: test race check demo up down bench
test:
	go test ./...
race:
	go test -race ./...
check:
	test -z "$$(gofmt -l cmd internal)"
	go vet ./...
	go test ./...
	go test -race ./...
	go build ./cmd/...
	go run ./cmd/gateforge validate config/local.yaml
	go run ./cmd/gateforge validate config/compose.yaml
demo:
	python3 scripts/demo.py
up:
	docker compose up -d --build --wait
down:
	docker compose down
bench:
	go test ./internal/gateway -run '^$$' -bench . -benchmem -count=3
