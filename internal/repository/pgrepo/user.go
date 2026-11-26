package pgrepo

import (
	"context"
	"errors"
	"escrow-service/internal/entity"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrUserNotFound = errors.New("user not found")
var ErrUserAlreadyExists = errors.New("user already exists")

type UserRepo struct {
	connPool *pgxpool.Pool
}

func NewUserRepo(pool *pgxpool.Pool) *UserRepo {
	return &UserRepo{
		connPool: pool,
	}
}

func (r *UserRepo) Create(ctx context.Context, user *entity.User) error {
	query := `INSERT INTO escrow.users (Username, Email, Password_hash)
			  VALUES ($1, $2, $3)
			  RETURNING id, created_at, updated_at;
	`

	if err := ExtractTx(ctx, r.connPool).QueryRow(ctx, query, user.UserName, user.Email, user.PasswordHash).Scan(&user.ID, &user.CreatedAt, &user.UpdatedAt); err != nil {
		if pgconnErr, ok := err.(*pgconn.PgError); ok && pgconnErr.Code == "23505" {
			return fmt.Errorf("user creation failed: %w", ErrUserAlreadyExists)
		}
		return fmt.Errorf("user creation failed: %w", err)
	}

	return nil
}

func (r *UserRepo) GetByEmail(ctx context.Context, email string) (*entity.User, error) {
	query := `SELECT id, userName, email, password_hash, created_at, updated_at FROM escrow.users WHERE email = $1`
	u := &entity.User{}

	if err := ExtractTx(ctx, r.connPool).QueryRow(ctx, query, email).Scan(&u.ID, &u.UserName, &u.Email, &u.PasswordHash, &u.CreatedAt, &u.UpdatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("get user by email: %w", err)

	}
	return u, nil
}

func (r *UserRepo) GetByID(ctx context.Context, id int64) (*entity.User, error) {
	query := `SELECT id, userName, email, password_hash, created_at, updated_at FROM escrow.users WHERE id = $1`
	u := &entity.User{}

	if err := ExtractTx(ctx, r.connPool).QueryRow(ctx, query, id).Scan(&u.ID, &u.UserName, &u.Email, &u.PasswordHash, &u.CreatedAt, &u.UpdatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("get user by id: %w", err)

	}
	return u, nil

}
