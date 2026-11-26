package main

import (
	"context"
	"escrow-service/internal/config"
	"escrow-service/pkg/postgres"
	"fmt"
	"log"
)

func main() {
	ctx := context.Background()
	cfg := config.MustLoad()
	poolConn, err := postgres.NewPostgres(ctx, cfg.Postgres.URL, cfg.Postgres.MaxPoolSize)
	if err != nil {
		log.Fatalf("failed to init postgres: %v", err)
	}
	defer poolConn.Close()
	fmt.Println("Successful create pool")
}