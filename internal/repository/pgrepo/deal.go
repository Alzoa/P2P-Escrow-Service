package pgrepo

import (
	"context"
	"errors"
	"escrow-service/internal/entity"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type DealRepo struct {
	connPool *pgxpool.Pool
}

func NewDealRepo(pool *pgxpool.Pool) *DealRepo {
	return &DealRepo{
		connPool: pool,
	}
}

func (r *DealRepo) Create(ctx context.Context, deal *entity.Deal) error {
	query := `INSERT INTO escrow.deals (buyer_id, seller_id, amount, description)
				VALUES ($1, $2, $3, $4)
				RETURNING id, currency, status, created_at, updated_at; 
	`

	if err := ExtractTx(ctx, r.connPool).QueryRow(ctx, query, deal.BuyerID, deal.SellerID, deal.Amount, deal.Description).Scan(&deal.ID, &deal.Currency, &deal.Status, &deal.CreatedAt, &deal.UpdatedAt); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			return fmt.Errorf("deal creation failed: %w", entity.ErrUserNotFound)
		}
		return fmt.Errorf("deal creation failed: %w", err)
	}

	return nil
}

func (r *DealRepo) GetByID(ctx context.Context, id int64) (*entity.Deal, error) {
	query := `SELECT id, buyer_id, seller_id, amount, currency, status, description, created_at, updated_at FROM escrow.deals WHERE id = $1`
	d := &entity.Deal{}

	if err := ExtractTx(ctx, r.connPool).QueryRow(ctx, query, id).Scan(&d.ID, &d.BuyerID, &d.SellerID, &d.Amount, &d.Currency, &d.Status, &d.Description, &d.CreatedAt, &d.UpdatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, entity.ErrDealNotFound
		}
		return nil, fmt.Errorf("get deal by id: %w", err)
	}
	return d, nil
}

func (r *DealRepo) GetByIDForUpdate(ctx context.Context, id int64) (*entity.Deal, error) {
	query := `SELECT id, buyer_id, seller_id, amount, currency, status, description, created_at, updated_at FROM escrow.deals WHERE id = $1 FOR UPDATE;`
	d := &entity.Deal{}

	if err := ExtractTx(ctx, r.connPool).QueryRow(ctx, query, id).Scan(&d.ID, &d.BuyerID, &d.SellerID, &d.Amount, &d.Currency, &d.Status, &d.Description, &d.CreatedAt, &d.UpdatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, entity.ErrDealNotFound
		}
		return nil, fmt.Errorf("get deal by id for update: %w", err)
	}
	return d, nil
}

func (r *DealRepo) UpdateStatus(ctx context.Context, id int64, status entity.DealStatus) (time.Time, error) {
	query := `UPDATE escrow.deals
			  SET
			  	status = $1, updated_at = NOW()
				WHERE id = $2
				RETURNING updated_at`

	var updatedAt time.Time
	if err := ExtractTx(ctx, r.connPool).QueryRow(ctx, query, status, id).Scan(&updatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return time.Time{}, entity.ErrDealNotFound
		}
		return time.Time{}, fmt.Errorf("failed updated status: %w", err)
	}
	return updatedAt, nil
}

func (r *DealRepo) ListByUserID(ctx context.Context, userID int64) ([]*entity.Deal, error) {
	query := `SELECT id, buyer_id, seller_id, amount, currency, status, description, created_at, updated_at 
				FROM escrow.deals 
				WHERE buyer_id = $1 OR seller_id = $1 
				ORDER BY created_at DESC`

	rows, err := ExtractTx(ctx, r.connPool).Query(ctx, query, userID)
	if err != nil {
		return nil, fmt.Errorf("query error: %w", err)
	}

	defer rows.Close()

	dealList := make([]*entity.Deal, 0)

	for rows.Next() {
		d := &entity.Deal{}
		if err := rows.Scan(&d.ID, &d.BuyerID, &d.SellerID, &d.Amount, &d.Currency, &d.Status, &d.Description, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan error: %w", err)
		}
		dealList = append(dealList, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows iteration error: %w", err)
	}
	return dealList, nil
}