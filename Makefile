.PHONY: build test-unit test-integration migrate seed docker-up docker-down

build:
	go build ./cmd/api ./cmd/migrate ./cmd/seed

test-unit:
	go test -v -race ./internal/...

test-integration:
	go test -tags=integration -v ./tests/integration/...

migrate:
	go run ./cmd/migrate

seed:
	go run ./cmd/seed -articles=1000000 -authors=20000 -workers=4 -batch-size=1000

docker-up:
	docker compose up -d --build

docker-down:
	docker compose down
