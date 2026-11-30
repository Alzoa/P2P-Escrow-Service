package usecase

import (
	"context"
	"escrow-service/internal/entity"
	"escrow-service/pkg/authenticator"
	"fmt"
	"net/mail"
	"strings"
	"unicode/utf8"

	"github.com/shopspring/decimal"
)

type UserRepository interface {
	Create(ctx context.Context, user *entity.User) error
	GetByEmail(ctx context.Context, email string) (*entity.User, error)
	GetByID(ctx context.Context, id int64) (*entity.User, error)
}

type WalletRepository interface {
	Create(ctx context.Context, wallet *entity.Wallet) error
}

type TxManager interface {
	WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error
}

type PasswordHash interface {
	GeneratePasswordHash(password string) (string, error)
	PasswordCheck(hashPass string, pass string) error
}

type TokenManager interface {
	GenerateAccessToken(userID int64) (string, error)
	GenerateRefreshToken(userID int64) (string, error)
	ParseToken(strToken string) (*authenticator.Claims, error)
}

type AuthUsecase struct {
	users   UserRepository
	wallets WalletRepository
	tx      TxManager
	hasher  PasswordHash
	tokens  TokenManager
}

func NewAuthUsecase(
	users UserRepository,
	wallets WalletRepository,
	tx TxManager,
	hasher PasswordHash,
	tokens TokenManager,
) *AuthUsecase {
	return &AuthUsecase{
		users:   users,
		wallets: wallets,
		tx:      tx,
		hasher:  hasher,
		tokens:  tokens,
	}
}

type RegisterInput struct {
	Username string
	Email    string
	Password string
}

type AuthOutput struct {
	User         *entity.User
	AccessToken  string
	RefreshToken string
}

func (u *AuthUsecase) Register(ctx context.Context, reg RegisterInput) (*AuthOutput, error) {
	username := reg.Username
	email := reg.Email
	password := reg.Password

	username = strings.TrimSpace(username)
	if utf8.RuneCountInString(username) < 3 || utf8.RuneCountInString(username) > 50 {
		return nil, fmt.Errorf("username short or long: %w", entity.ErrInvalidInput)
	}

	email = strings.TrimSpace(email)
	email = strings.ToLower(email)
	if utf8.RuneCountInString(email) < 5 || utf8.RuneCountInString(email) > 150 {
		return nil, fmt.Errorf("email short or long: %w", entity.ErrInvalidInput)
	}
	address, err := mail.ParseAddress(email)
	if err != nil {
		return nil, fmt.Errorf("err parse address: %w", entity.ErrInvalidInput)
	}
	if address.Address != email {
		return nil, entity.ErrInvalidInput
	}

	if len(password) > 72 || utf8.RuneCountInString(password) < 8 {
		return nil, fmt.Errorf("password incorrect: %w", entity.ErrInvalidInput)
	}

	passwordHash, err := u.hasher.GeneratePasswordHash(password)
	if err != nil {
		return nil, fmt.Errorf("generated password failed: %w", err)
	}

	user := &entity.User{
		UserName:     username,
		Email:        email,
		PasswordHash: passwordHash,
	}

	if err := u.tx.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := u.users.Create(txCtx, user); err != nil {
			return fmt.Errorf("user creation failed: %w", err)
		}

		wallet := &entity.Wallet{
			UserID:        user.ID,
			Balance:       decimal.Zero,
			FrozenBalance: decimal.Zero,
		}

		if err := u.wallets.Create(txCtx, wallet); err != nil {
			return fmt.Errorf("wallet creation failed: %w", err)
		}

		return nil
	}); err != nil {
		return nil, fmt.Errorf("transaction failed: %w", err)
	}

	accessToken, err := u.tokens.GenerateAccessToken(user.ID)
	if err != nil {
		return nil, fmt.Errorf("generate access token failed: %w", err)
	}
	refreshToken, err := u.tokens.GenerateRefreshToken(user.ID)
	if err != nil {
		return nil, fmt.Errorf("generate refresh token failed: %w", err)
	}

	return &AuthOutput{
		User:         user,
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
	}, nil
}
