package authenticator

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

var ErrInvalidMethod = errors.New("invalid signing method")
var ErrInvalidToken = errors.New("invalid token")
var ErrExpiredToken = errors.New("token is expired")

type TokenType string

const (
	TokenTypeAccess  TokenType = "access"
	TokenTypeRefresh TokenType = "refresh"
)

type Claims struct {
	UserID int64     `json:"user_id"`
	Type   TokenType `json:"token_type"`
	jwt.RegisteredClaims
}

type TokenManager struct {
	secretKey       []byte
	accessTokenTTL  time.Duration
	refreshTokenTTL time.Duration
}

func NewTokenManager(secretKey string, access, refresh time.Duration) (*TokenManager, error) {
	if secretKey == "" || access <= 0 || refresh <= 0 {
		return nil, errors.New("error in secretKey, access or refresh token")
	}
	return &TokenManager{
		secretKey:       []byte(secretKey),
		accessTokenTTL:  access,
		refreshTokenTTL: refresh,
	}, nil
}

func (m *TokenManager) generateToken(userID int64, typeToken TokenType, ttl time.Duration) (string, string, error) {
	now := time.Now()
	claims := Claims{
		UserID: userID,
		Type:   typeToken,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
			IssuedAt:  jwt.NewNumericDate(now),
		},
	}

	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", "", fmt.Errorf("not create crypto token: %w", err)
	}
	jti := hex.EncodeToString(b)
	claims.RegisteredClaims.ID = jti

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString(m.secretKey)
	if err != nil {
		return "", "", fmt.Errorf("not sign token: %w", err)
	}
	return signed, jti, nil
}

func (m *TokenManager) GenerateAccessToken(userID int64) (string, error) {
	token, _, err := m.generateToken(userID, TokenTypeAccess, m.accessTokenTTL)
	if err != nil {
		return "", fmt.Errorf("generate access token: %w", err)
	}
	return token, nil
}

func (m *TokenManager) GenerateRefreshToken(userID int64) (token string, jti string, err error) {
	return m.generateToken(userID, TokenTypeRefresh, m.refreshTokenTTL)
}

func (m *TokenManager) RefreshTTL() time.Duration {
	return m.refreshTokenTTL
}

func (m *TokenManager) ParseToken(strToken string) (*Claims, error) {
	claims := &Claims{}

	parsToken, err := jwt.ParseWithClaims(
		strToken,
		claims,
		func(t *jwt.Token) (any, error) {
			if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
				return nil, ErrInvalidMethod
			}
			return m.secretKey, nil
		},
	)
	if err != nil {
		if errors.Is(err, jwt.ErrTokenExpired) {
			return nil, fmt.Errorf("parse token: %w", ErrExpiredToken)
		}
		if errors.Is(err, ErrInvalidMethod) {
			return nil, fmt.Errorf("parse token: %w", ErrInvalidMethod)
		}
		return nil, fmt.Errorf("parse token: %w", ErrInvalidToken)
	}

	if !parsToken.Valid {
		return nil, ErrInvalidToken
	}
	return claims, nil
}
