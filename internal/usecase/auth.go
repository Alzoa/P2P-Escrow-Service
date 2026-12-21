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
	"time"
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
	GenerateRefreshToken(userID int64) (token string, jti string, err error)
	ParseToken(strToken string) (*authenticator.Claims, error)
	RefreshTTL() time.Duration
}

type RefreshTokenStore interface {
	Save(ctx context.Context, jti string, userID int64, ttl time.Duration) error
	Consume(ctx context.Context, jti string) (int64, error)
	Delete(ctx context.Context, jti string) error
}

type AuthUsecase struct {
	users         UserRepository
	wallets       WalletRepository
	tx            TxManager
	hasher        PasswordHasher
	tokens        TokenManager
	refreshTokens RefreshTokenStore
}

func NewAuthUsecase(
	users UserRepository,
	wallets WalletRepository,
	tx TxManager,
	hasher PasswordHasher,
	tokens TokenManager,
	refreshTokens RefreshTokenStore,
) *AuthUsecase {
	return &AuthUsecase{
		users:         users,
		wallets:       wallets,
		tx:            tx,
		hasher:        hasher,
		tokens:        tokens,
		refreshTokens: refreshTokens,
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

	return u.issueTokens(ctx, user)
}

func (u *AuthUsecase) issueTokens(ctx context.Context, user *entity.User) (*AuthOutput, error) {
	accessToken, err := u.tokens.GenerateAccessToken(user.ID)
	if err != nil {
		return nil, fmt.Errorf("generate access token failed: %w", err)
	}
	refreshToken, jti, err := u.tokens.GenerateRefreshToken(user.ID)
	if err != nil {
		return nil, fmt.Errorf("generate refresh token failed: %w", err)
	}
	if err := u.refreshTokens.Save(ctx, jti, user.ID, u.tokens.RefreshTTL()); err != nil {
		return nil, fmt.Errorf("save refresh token failed: %w", err)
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

	return u.issueTokens(ctx, user)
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
	if claims.ID == "" {
		return nil, authenticator.ErrInvalidToken
	}

	user, err := u.users.GetByID(ctx, claims.UserID)
	if err != nil {
		return nil, fmt.Errorf("err get by id: %w", err)
	}

	storedUserID, err := u.refreshTokens.Consume(ctx, claims.ID)
	if err != nil {
		return nil, fmt.Errorf("consume refresh token failed: %w", err)
	}
	if storedUserID != user.ID {
		return nil, entity.ErrTokenRevoked
	}

	return u.issueTokens(ctx, user)
}

func (u *AuthUsecase) Logout(ctx context.Context, refreshToken string) error {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return entity.ErrInvalidInput
	}

	claims, err := u.tokens.ParseToken(refreshToken)
	if err != nil {
		if errors.Is(err, authenticator.ErrExpiredToken) {
			return nil
		}
		return fmt.Errorf("err token: %w", err)
	}
	if claims.Type != authenticator.TokenTypeRefresh {
		return entity.ErrInvalidTokenType
	}
	if claims.ID == "" {
		return authenticator.ErrInvalidToken
	}

	if err := u.refreshTokens.Delete(ctx, claims.ID); err != nil {
		return fmt.Errorf("delete refresh token failed: %w", err)
	}

	return nil
}
