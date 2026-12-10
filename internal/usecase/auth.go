package usecase

import (
	"context"
	"errors"
	"escrow-service/internal/entity"
	"escrow-service/pkg/authenticator"
	"escrow-service/pkg/hasher"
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

type PasswordHasher interface {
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
	hasher  PasswordHasher
	tokens  TokenManager
}

func NewAuthUsecase(
	users UserRepository,
	wallets WalletRepository,
	tx TxManager,
	hasher PasswordHasher,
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

type LoginInput struct {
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

	if err := u.tx.WithinTransaction(ctx, 
		func(txCtx context.Context) error {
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

func (u *AuthUsecase) Login(ctx context.Context, input LoginInput) (*AuthOutput, error) {
	password := input.Password
	email := input.Email
	email = strings.TrimSpace(email)
	email = strings.ToLower(email)

	if email == "" || password == "" {
		return nil, entity.ErrInvalidInput
	}

	user, err := u.users.GetByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, entity.ErrUserNotFound) {
			return nil, entity.ErrInvalidLogin
		}
		return nil, fmt.Errorf("user get by email: %w", err)
	}

	if err := u.hasher.PasswordCheck(user.PasswordHash, password); errors.Is(err, hasher.ErrPassIncorrect) {
		return nil, entity.ErrInvalidLogin
	} else if err != nil {
		return nil, fmt.Errorf("password check: %w", err)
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

func (u *AuthUsecase) Refresh(ctx context.Context, refreshToken string) (*AuthOutput, error) {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return nil, entity.ErrInvalidInput
	}

	claims, err := u.tokens.ParseToken(refreshToken)
	if err != nil {
		return nil, fmt.Errorf("err token: %w", err)
	}
	if claims.Type != authenticator.TokenTypeRefresh {
		return nil, entity.ErrInvalidTokenType
	}

	user, err := u.users.GetByID(ctx, claims.UserID)
	if err != nil {
		return nil, fmt.Errorf("err get by id: %w", err)
	}

	accessToken, err := u.tokens.GenerateAccessToken(user.ID)
	if err != nil {
		return nil, fmt.Errorf("generate access token failed: %w", err)
	}
	refreshTokenNew, err := u.tokens.GenerateRefreshToken(user.ID)
	if err != nil {
		return nil, fmt.Errorf("generate refresh token failed: %w", err)
	}

	return &AuthOutput{
		User:         user,
		AccessToken:  accessToken,
		RefreshToken: refreshTokenNew,
	}, nil
}
