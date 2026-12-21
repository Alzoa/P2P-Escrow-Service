package authenticator

import (
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestNewTokenManager(t *testing.T) {
	tests := []struct {
		name       string
		secretKey  string
		accessTTL  time.Duration
		refreshTTL time.Duration
		wantErr    bool
	}{
		{
			name:       "valid parameters",
			secretKey:  "super-secret-key",
			accessTTL:  15 * time.Minute,
			refreshTTL: 24 * time.Hour,
			wantErr:    false,
		},
		{
			name:       "empty secret key",
			secretKey:  "",
			accessTTL:  15 * time.Minute,
			refreshTTL: 24 * time.Hour,
			wantErr:    true,
		},
		{
			name:       "zero access ttl",
			secretKey:  "super-secret-key",
			accessTTL:  0,
			refreshTTL: 24 * time.Hour,
			wantErr:    true,
		},
		{
			name:       "negative access ttl",
			secretKey:  "super-secret-key",
			accessTTL:  -5 * time.Minute,
			refreshTTL: 24 * time.Hour,
			wantErr:    true,
		},
		{
			name:       "zero refresh ttl",
			secretKey:  "super-secret-key",
			accessTTL:  15 * time.Minute,
			refreshTTL: 0,
			wantErr:    true,
		},
		{
			name:       "negative refresh ttl",
			secretKey:  "super-secret-key",
			accessTTL:  15 * time.Minute,
			refreshTTL: -time.Hour,
			wantErr:    true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tm, err := NewTokenManager(tc.secretKey, tc.accessTTL, tc.refreshTTL)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tm == nil {
				t.Fatalf("expected non-nil TokenManager")
			}
			if tm.RefreshTTL() != tc.refreshTTL {
				t.Fatalf("RefreshTTL() = %v, want %v", tm.RefreshTTL(), tc.refreshTTL)
			}
		})
	}
}

func TestTokenManager_GenerateAndParse(t *testing.T) {
	tm, err := NewTokenManager("test-secret-key-32-bytes-minimum", 15*time.Minute, 720*time.Hour)
	if err != nil {
		t.Fatalf("NewTokenManager failed: %v", err)
	}

	t.Run("access token roundtrip and unique jti", func(t *testing.T) {
		tok1, err := tm.GenerateAccessToken(42)
		if err != nil {
			t.Fatalf("GenerateAccessToken(1) error: %v", err)
		}
		tok2, err := tm.GenerateAccessToken(42)
		if err != nil {
			t.Fatalf("GenerateAccessToken(2) error: %v", err)
		}

		claims1, err := tm.ParseToken(tok1)
		if err != nil {
			t.Fatalf("ParseToken(1) error: %v", err)
		}
		claims2, err := tm.ParseToken(tok2)
		if err != nil {
			t.Fatalf("ParseToken(2) error: %v", err)
		}

		if claims1.UserID != 42 {
			t.Errorf("UserID = %d, want 42", claims1.UserID)
		}
		if claims1.Type != TokenTypeAccess {
			t.Errorf("Type = %q, want %q", claims1.Type, TokenTypeAccess)
		}
		if claims1.ID == "" || claims2.ID == "" {
			t.Errorf("expected non-empty jti, got %q and %q", claims1.ID, claims2.ID)
		}
		if claims1.ID == claims2.ID {
			t.Errorf("expected unique jti for distinct tokens, got identical %q", claims1.ID)
		}
	})

	t.Run("refresh token roundtrip and unique jti", func(t *testing.T) {
		tok1, jti1, err := tm.GenerateRefreshToken(77)
		if err != nil {
			t.Fatalf("GenerateRefreshToken(1) error: %v", err)
		}
		tok2, jti2, err := tm.GenerateRefreshToken(77)
		if err != nil {
			t.Fatalf("GenerateRefreshToken(2) error: %v", err)
		}

		if jti1 == "" || jti2 == "" || jti1 == jti2 {
			t.Fatalf("expected distinct non-empty jti values, got %q and %q", jti1, jti2)
		}

		claims1, err := tm.ParseToken(tok1)
		if err != nil {
			t.Fatalf("ParseToken(1) error: %v", err)
		}
		if claims1.UserID != 77 {
			t.Errorf("UserID = %d, want 77", claims1.UserID)
		}
		if claims1.Type != TokenTypeRefresh {
			t.Errorf("Type = %q, want %q", claims1.Type, TokenTypeRefresh)
		}
		if claims1.ID != jti1 {
			t.Errorf("Claims.ID = %q, want %q", claims1.ID, jti1)
		}

		claims2, err := tm.ParseToken(tok2)
		if err != nil {
			t.Fatalf("ParseToken(2) error: %v", err)
		}
		if claims2.ID != jti2 {
			t.Errorf("Claims.ID = %q, want %q", claims2.ID, jti2)
		}
	})
}

func TestTokenManager_ParseTokenErrors(t *testing.T) {
	const secret = "primary-secret-key"
	tm, err := NewTokenManager(secret, 15*time.Minute, 24*time.Hour)
	if err != nil {
		t.Fatalf("NewTokenManager failed: %v", err)
	}

	otherTM, err := NewTokenManager("other-secret-key", 15*time.Minute, 24*time.Hour)
	if err != nil {
		t.Fatalf("NewTokenManager(other) failed: %v", err)
	}
	wrongSecretToken, err := otherTM.GenerateAccessToken(1)
	if err != nil {
		t.Fatalf("GenerateAccessToken(other) failed: %v", err)
	}

	expiredClaims := Claims{
		UserID: 1,
		Type:   TokenTypeAccess,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        "expired-jti",
			IssuedAt:  jwt.NewNumericDate(time.Now().Add(-2 * time.Hour)),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(-1 * time.Hour)),
		},
	}
	expiredToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, expiredClaims).SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("sign expired token failed: %v", err)
	}

	noneClaims := Claims{
		UserID: 1,
		Type:   TokenTypeAccess,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        "none-jti",
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}
	noneAlgToken, err := jwt.NewWithClaims(jwt.SigningMethodNone, noneClaims).SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatalf("sign none-alg token failed: %v", err)
	}

	tests := []struct {
		name    string
		token   string
		wantErr error
	}{
		{
			name:    "expired token",
			token:   expiredToken,
			wantErr: ErrExpiredToken,
		},
		{
			name:    "wrong signing secret",
			token:   wrongSecretToken,
			wantErr: ErrInvalidToken,
		},
		{
			name:    "malformed token string",
			token:   "not-a-valid.jwt.token",
			wantErr: ErrInvalidToken,
		},
		{
			name:    "empty token string",
			token:   "",
			wantErr: ErrInvalidToken,
		},
		{
			name:    "non-HMAC signing method",
			token:   noneAlgToken,
			wantErr: ErrInvalidMethod,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			claims, err := tm.ParseToken(tc.token)
			if claims != nil {
				t.Errorf("expected nil claims, got %+v", claims)
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("ParseToken() error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}
