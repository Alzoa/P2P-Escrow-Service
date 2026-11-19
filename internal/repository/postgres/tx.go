package repository

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type txKey struct{}

type Querier interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type TxManager struct {
	connPool *pgxpool.Pool
}

func NewTxManager(conn *pgxpool.Pool) *TxManager {
	return &TxManager{
		connPool: conn,
	}
}

func (m *TxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	tx, err := m.connPool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("unsuccessful creation begin: %w", err)
	}
	defer tx.Rollback(ctx)
	txCtx := context.WithValue(ctx, txKey{}, tx)
	if err := fn(txCtx); err != nil {
		return fmt.Errorf("error occurred within transaction: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("error commit: %w", err)
	}
	return nil
}

func ExtractTx(ctx context.Context, defaultPool *pgxpool.Pool) Querier {
	if tx, ok := ctx.Value(txKey{}).(pgx.Tx); ok {
		return tx
	}
	return defaultPool
}
