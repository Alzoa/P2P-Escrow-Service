package postgres

import (
	"context"
	"escrow-service/internal/config"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
)

func NewPostgres(ctx context.Context, cfg config.PostgresConfig) (*pgxpool.Pool, error) {
	configPGX, err := pgxpool.ParseConfig(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("parse pgx config: %w", err)
	}

	configPGX.MaxConns = cfg.MaxPoolSize

	pool, err := pgxpool.NewWithConfig(ctx, configPGX) 
	if err != nil {
		return nil, fmt.Errorf("Not create pool: %w", err)
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("Not connection for DB: %w", err)
	}

	return pool, nil
}