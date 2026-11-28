up:
	docker compose up -d

reset:
	docker compose down -v && docker compose up -d

dev:
	PGSHARD_DEBUG=1 go run ./cmd/pgshard/main.go

build:
	go build ./...

test:
	go test ./...

race:
	go test -race ./...

lint:
	go vet ./...
	staticcheck ./...