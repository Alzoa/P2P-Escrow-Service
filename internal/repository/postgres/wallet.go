package repository

import (
	"context"
	"errors"
	"escrow-service/internal/entity"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrWalletNotFound = errors.New("wallet not found")

type WalletRepo struct {
	connPool *pgxpool.Pool
}

func NewWalletRepo(conn *pgxpool.Pool) *WalletRepo {
	return &WalletRepo{
		connPool: conn,
	}
}

func (r *WalletRepo) Create(ctx context.Context, wallet *entity.Wallet) error {
	query := `INSERT INTO escrow.wallets (user_id, balance, frozen_balance)
			  VALUES ($1, $2, $3)
			  RETURNING id, currency, created_at, updated_at;			
	`

	if err := r.connPool.QueryRow(ctx, query, wallet.UserID, wallet.Balance, wallet.FrozenBalance).Scan(&wallet.ID, &wallet.Currency, &wallet.CreatedAt, &wallet.UpdatedAt); err != nil {
		return fmt.Errorf("not created wallet: %w", err)
	}

	return nil
}

func (r *WalletRepo) GetByUserID(ctx context.Context, userID int64) (*entity.Wallet, error) {
	query := `SELECT id, user_id, balance, frozen_balance, currency, created_at, updated_at FROM escrow.wallets WHERE user_id = $1`
	w := &entity.Wallet{}

	if err := r.connPool.QueryRow(ctx, query, userID).Scan(&w.ID, &w.UserID, &w.Balance, &w.FrozenBalance, &w.Currency, &w.CreatedAt, &w.UpdatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrWalletNotFound
		}
		return nil, fmt.Errorf("get wallet by user_id: %w", err)
	}
	return w, nil
}
