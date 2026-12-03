package postgres

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
)

func NewPostgres(ctx context.Context, url string, maxPoolSize int32) (*pgxpool.Pool, error) {
	configPGX, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse pgx config: %w", err)
	}

	configPGX.MaxConns = maxPoolSize

	pool, err := pgxpool.NewWithConfig(ctx, configPGX) 
	if err != nil {
		return nil, fmt.Errorf("not create pool: %w", err)
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("not connection for DB: %w", err)
	}

	return pool, nil
}