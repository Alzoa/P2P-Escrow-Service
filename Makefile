.PHONY: compose-up compose-down compose-logs migrate-up migrate-down in-database
-include .env
export 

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
	@docker exec -it $(CONTAINER_NAME) psql -U $(POSTGRES_USER) -d $(POSTGRES_DB)