.PHONY: run build vet test test-integration compose-up compose-down compose-logs migrate-up migrate-down in-database redis-cli redis-logs
-include .env
export

run:
	go run ./cmd/app

build:
	go build -o bin/escrow-service ./cmd/app

vet:
	go vet -tags=integration ./...

test:
	CGO_ENABLED=1 go test -race -v ./...

test-integration:
	CGO_ENABLED=1 go test -race -tags=integration -v ./internal/integration/...

compose-up:
	@docker compose up -d

compose-down:
	@docker compose down

compose-logs:
	@docker compose logs -f postgres_db

migrate-up:
	migrate -path $(MIGRATIONS_PATH) -database "$(DB_URL)" up

migrate-down:
	migrate -path $(MIGRATIONS_PATH) -database "$(DB_URL)" down 1

in-database:
	docker compose exec postgres_db psql -U $(POSTGRES_USER) -d $(POSTGRES_DB)

redis-cli:
	@REDISCLI_AUTH="$$REDIS_PASSWORD" docker exec -it -e REDISCLI_AUTH $(REDIS_CONTAINER_NAME) redis-cli

redis-logs:
	@docker compose logs -f redis
