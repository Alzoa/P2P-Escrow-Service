package usecase

import (
	"context"
	"errors"
	"escrow-service/internal/entity"
	"escrow-service/pkg/authenticator"
	"escrow-service/pkg/hasher"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/shopspring/decimal"
)

type fakeTxManager struct {
	calls int
	err   error
}

func (f *fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	f.calls++
	if f.err != nil {
		return f.err
	}
	return fn(ctx)
}

type fakeUserRepo struct {
	nextID        int64
	byID          map[int64]*entity.User
	byEmail       map[string]*entity.User
	createErr     error
	getByEmailErr error
	getByIDErr    error
}

func newFakeUserRepo() *fakeUserRepo {
	return &fakeUserRepo{
		nextID:  1,
		byID:    make(map[int64]*entity.User),
		byEmail: make(map[string]*entity.User),
	}
}

func (r *fakeUserRepo) Create(_ context.Context, user *entity.User) error {
	if r.createErr != nil {
		return r.createErr
	}
	if _, exists := r.byEmail[user.Email]; exists {
		return entity.ErrUserAlreadyExists
	}
	user.ID = r.nextID
	r.nextID++
	now := time.Now().UTC()
	user.CreatedAt = now
	user.UpdatedAt = now
	cp := *user
	r.byID[user.ID] = &cp
	r.byEmail[user.Email] = &cp
	return nil
}

func (r *fakeUserRepo) GetByEmail(_ context.Context, email string) (*entity.User, error) {
	if r.getByEmailErr != nil {
		return nil, r.getByEmailErr
	}
	u, ok := r.byEmail[email]
	if !ok {
		return nil, entity.ErrUserNotFound
	}
	cp := *u
	return &cp, nil
}

func (r *fakeUserRepo) GetByID(_ context.Context, id int64) (*entity.User, error) {
	if r.getByIDErr != nil {
		return nil, r.getByIDErr
	}
	u, ok := r.byID[id]
	if !ok {
		return nil, entity.ErrUserNotFound
	}
	cp := *u
	return &cp, nil
}

type fakeAuthWalletRepo struct {
	created   []*entity.Wallet
	createErr error
}

func (r *fakeAuthWalletRepo) Create(_ context.Context, wallet *entity.Wallet) error {
	if r.createErr != nil {
		return r.createErr
	}
	cp := *wallet
	r.created = append(r.created, &cp)
	return nil
}

type fakePasswordHasher struct {
	hashErr error
}

func (h *fakePasswordHasher) GeneratePasswordHash(password string) (string, error) {
	if h.hashErr != nil {
		return "", h.hashErr
	}
	return "hashed:" + password, nil
}

func (h *fakePasswordHasher) PasswordCheck(hashPass string, pass string) error {
	if hashPass != "hashed:"+pass {
		return hasher.ErrPassIncorrect
	}
	return nil
}

type fakeTokenManager struct {
	seq        int
	refreshTTL time.Duration
	claimsByTk map[string]*authenticator.Claims
	parseFn    func(strToken string) (*authenticator.Claims, error)
}

func newFakeTokenManager(ttl time.Duration) *fakeTokenManager {
	return &fakeTokenManager{
		refreshTTL: ttl,
		claimsByTk: make(map[string]*authenticator.Claims),
	}
}

func (m *fakeTokenManager) GenerateAccessToken(userID int64) (string, error) {
	m.seq++
	jti := fmt.Sprintf("access-jti-%d", m.seq)
	tok := fmt.Sprintf("access-tok-%d", m.seq)
	m.claimsByTk[tok] = &authenticator.Claims{
		UserID:           userID,
		Type:             authenticator.TokenTypeAccess,
		RegisteredClaims: jwt.RegisteredClaims{ID: jti},
	}
	return tok, nil
}

func (m *fakeTokenManager) GenerateRefreshToken(userID int64) (string, string, error) {
	m.seq++
	jti := fmt.Sprintf("refresh-jti-%d", m.seq)
	tok := fmt.Sprintf("refresh-tok-%d", m.seq)
	m.claimsByTk[tok] = &authenticator.Claims{
		UserID:           userID,
		Type:             authenticator.TokenTypeRefresh,
		RegisteredClaims: jwt.RegisteredClaims{ID: jti},
	}
	return tok, jti, nil
}

func (m *fakeTokenManager) ParseToken(strToken string) (*authenticator.Claims, error) {
	if m.parseFn != nil {
		return m.parseFn(strToken)
	}
	claims, ok := m.claimsByTk[strToken]
	if !ok {
		return nil, authenticator.ErrInvalidToken
	}
	cp := *claims
	return &cp, nil
}

func (m *fakeTokenManager) RefreshTTL() time.Duration {
	return m.refreshTTL
}

type fakeRefreshTokenStore struct {
	tokens       map[string]int64
	lastSavedTTL time.Duration
	saveCalls    int
	consumeCalls int
	deleteCalls  int
	saveErr      error
	consumeErr   error
	deleteErr    error
}

func newFakeRefreshTokenStore() *fakeRefreshTokenStore {
	return &fakeRefreshTokenStore{
		tokens: make(map[string]int64),
	}
}

func (s *fakeRefreshTokenStore) Save(_ context.Context, jti string, userID int64, ttl time.Duration) error {
	s.saveCalls++
	if s.saveErr != nil {
		return s.saveErr
	}
	s.tokens[jti] = userID
	s.lastSavedTTL = ttl
	return nil
}

func (s *fakeRefreshTokenStore) Consume(_ context.Context, jti string) (int64, error) {
	s.consumeCalls++
	if s.consumeErr != nil {
		return 0, s.consumeErr
	}
	uid, ok := s.tokens[jti]
	if !ok {
		return 0, entity.ErrTokenRevoked
	}
	delete(s.tokens, jti)
	return uid, nil
}

func (s *fakeRefreshTokenStore) Delete(_ context.Context, jti string) error {
	s.deleteCalls++
	if s.deleteErr != nil {
		return s.deleteErr
	}
	delete(s.tokens, jti)
	return nil
}

func TestAuthUsecase_Register(t *testing.T) {
	t.Run("success creates user, wallet, and saves refresh jti", func(t *testing.T) {
		users := newFakeUserRepo()
		wallets := &fakeAuthWalletRepo{}
		tx := &fakeTxManager{}
		tokens := newFakeTokenManager(720 * time.Hour)
		store := newFakeRefreshTokenStore()
		uc := NewAuthUsecase(users, wallets, tx, &fakePasswordHasher{}, tokens, store)

		out, err := uc.Register(context.Background(), RegisterInput{
			Username: "  alice  ",
			Email:    "  Alice@Example.com ",
			Password: "password123",
		})
		if err != nil {
			t.Fatalf("Register() unexpected error: %v", err)
		}
		if tx.calls != 1 {
			t.Errorf("tx.calls = %d, want 1", tx.calls)
		}
		if out.User.UserName != "alice" || out.User.Email != "alice@example.com" {
			t.Errorf("unexpected normalized user: %+v", out.User)
		}
		if len(wallets.created) != 1 {
			t.Fatalf("expected 1 wallet created, got %d", len(wallets.created))
		}
		w := wallets.created[0]
		if w.UserID != out.User.ID || !w.Balance.Equal(decimal.Zero) || !w.FrozenBalance.Equal(decimal.Zero) {
			t.Errorf("unexpected wallet created: %+v", w)
		}
		if store.saveCalls != 1 || store.lastSavedTTL != 720*time.Hour {
			t.Errorf("expected refresh jti saved with TTL 720h, calls=%d ttl=%v", store.saveCalls, store.lastSavedTTL)
		}
		claims, _ := tokens.ParseToken(out.RefreshToken)
		if uid, ok := store.tokens[claims.ID]; !ok || uid != out.User.ID {
			t.Errorf("refresh jti %q not stored for user %d", claims.ID, out.User.ID)
		}
	})

	t.Run("invalid inputs return ErrInvalidInput", func(t *testing.T) {
		uc := NewAuthUsecase(
			newFakeUserRepo(),
			&fakeAuthWalletRepo{},
			&fakeTxManager{},
			&fakePasswordHasher{},
			newFakeTokenManager(time.Hour),
			newFakeRefreshTokenStore(),
		)

		cases := []struct {
			name  string
			input RegisterInput
		}{
			{"short username", RegisterInput{Username: "ab", Email: "a@b.co", Password: "password123"}},
			{"long username", RegisterInput{Username: strings.Repeat("a", 51), Email: "a@b.co", Password: "password123"}},
			{"invalid email", RegisterInput{Username: "alice", Email: "not-an-email", Password: "password123"}},
			{"named email format", RegisterInput{Username: "alice", Email: "Alice <alice@example.com>", Password: "password123"}},
			{"short password", RegisterInput{Username: "alice", Email: "alice@example.com", Password: "1234567"}},
			{"password over 72 bytes", RegisterInput{Username: "alice", Email: "alice@example.com", Password: strings.Repeat("x", 73)}},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				out, err := uc.Register(context.Background(), tc.input)
				if out != nil {
					t.Errorf("expected nil output, got %+v", out)
				}
				if !errors.Is(err, entity.ErrInvalidInput) {
					t.Fatalf("error = %v, want %v", err, entity.ErrInvalidInput)
				}
			})
		}
	})

	t.Run("wallet creation error fails transaction and does not save tokens", func(t *testing.T) {
		walletErr := errors.New("wallet insert failed")
		wallets := &fakeAuthWalletRepo{createErr: walletErr}
		store := newFakeRefreshTokenStore()
		uc := NewAuthUsecase(
			newFakeUserRepo(),
			wallets,
			&fakeTxManager{},
			&fakePasswordHasher{},
			newFakeTokenManager(time.Hour),
			store,
		)

		out, err := uc.Register(context.Background(), RegisterInput{
			Username: "alice",
			Email:    "alice@example.com",
			Password: "password123",
		})
		if out != nil {
			t.Errorf("expected nil output, got %+v", out)
		}
		if !errors.Is(err, walletErr) {
			t.Fatalf("error = %v, want %v", err, walletErr)
		}
		if store.saveCalls != 0 {
			t.Errorf("expected 0 refresh token saves, got %d", store.saveCalls)
		}
	})
}

func TestAuthUsecase_Login(t *testing.T) {
	users := newFakeUserRepo()
	_ = users.Create(context.Background(), &entity.User{
		UserName:     "alice",
		Email:        "alice@example.com",
		PasswordHash: "hashed:secret123",
	})

	store := newFakeRefreshTokenStore()
	uc := NewAuthUsecase(users, &fakeAuthWalletRepo{}, &fakeTxManager{}, &fakePasswordHasher{}, newFakeTokenManager(time.Hour), store)

	t.Run("success", func(t *testing.T) {
		out, err := uc.Login(context.Background(), LoginInput{
			Email:    "  ALICE@Example.com ",
			Password: "secret123",
		})
		if err != nil {
			t.Fatalf("Login() error: %v", err)
		}
		if out.AccessToken == "" || out.RefreshToken == "" {
			t.Fatalf("expected tokens to be returned")
		}
		if store.saveCalls != 1 {
			t.Errorf("store.saveCalls = %d, want 1", store.saveCalls)
		}
	})

	t.Run("nonexistent user and wrong password both return ErrInvalidLogin", func(t *testing.T) {
		cases := []struct {
			name  string
			input LoginInput
		}{
			{"nonexistent email", LoginInput{Email: "nobody@example.com", Password: "secret123"}},
			{"wrong password", LoginInput{Email: "alice@example.com", Password: "wrong"}},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := uc.Login(context.Background(), tc.input)
				if !errors.Is(err, entity.ErrInvalidLogin) {
					t.Fatalf("error = %v, want %v", err, entity.ErrInvalidLogin)
				}
			})
		}
	})
}

func TestAuthUsecase_Refresh(t *testing.T) {
	setup := func(t *testing.T) (*AuthUsecase, *fakeTokenManager, *fakeRefreshTokenStore, *AuthOutput) {
		t.Helper()
		users := newFakeUserRepo()
		tokens := newFakeTokenManager(24 * time.Hour)
		store := newFakeRefreshTokenStore()
		uc := NewAuthUsecase(users, &fakeAuthWalletRepo{}, &fakeTxManager{}, &fakePasswordHasher{}, tokens, store)

		out, err := uc.Register(context.Background(), RegisterInput{
			Username: "alice",
			Email:    "alice@example.com",
			Password: "password123",
		})
		if err != nil {
			t.Fatalf("Register() failed: %v", err)
		}
		return uc, tokens, store, out
	}

	t.Run("rotation consumes old jti and saves new jti", func(t *testing.T) {
		uc, tokens, store, regOut := setup(t)
		oldClaims, _ := tokens.ParseToken(regOut.RefreshToken)

		refOut, err := uc.Refresh(context.Background(), regOut.RefreshToken)
		if err != nil {
			t.Fatalf("Refresh() error: %v", err)
		}
		if refOut.RefreshToken == regOut.RefreshToken {
			t.Errorf("expected rotated refresh token")
		}
		if _, exists := store.tokens[oldClaims.ID]; exists {
			t.Errorf("old jti %q should have been consumed", oldClaims.ID)
		}
		newClaims, _ := tokens.ParseToken(refOut.RefreshToken)
		if uid, ok := store.tokens[newClaims.ID]; !ok || uid != regOut.User.ID {
			t.Errorf("new jti %q not saved for user %d", newClaims.ID, regOut.User.ID)
		}

		// Replay old token -> ErrTokenRevoked
		_, err = uc.Refresh(context.Background(), regOut.RefreshToken)
		if !errors.Is(err, entity.ErrTokenRevoked) {
			t.Fatalf("replay error = %v, want %v", err, entity.ErrTokenRevoked)
		}
	})

	t.Run("access token rejected with ErrInvalidTokenType", func(t *testing.T) {
		uc, _, _, regOut := setup(t)
		_, err := uc.Refresh(context.Background(), regOut.AccessToken)
		if !errors.Is(err, entity.ErrInvalidTokenType) {
			t.Fatalf("error = %v, want %v", err, entity.ErrInvalidTokenType)
		}
	})

	t.Run("storedUserID mismatch returns ErrTokenRevoked", func(t *testing.T) {
		uc, tokens, store, regOut := setup(t)
		oldClaims, _ := tokens.ParseToken(regOut.RefreshToken)
		store.tokens[oldClaims.ID] = regOut.User.ID + 999

		_, err := uc.Refresh(context.Background(), regOut.RefreshToken)
		if !errors.Is(err, entity.ErrTokenRevoked) {
			t.Fatalf("error = %v, want %v", err, entity.ErrTokenRevoked)
		}
	})

	t.Run("empty jti returns ErrInvalidToken", func(t *testing.T) {
		uc, tokens, _, regOut := setup(t)
		tokens.parseFn = func(string) (*authenticator.Claims, error) {
			return &authenticator.Claims{
				UserID:           regOut.User.ID,
				Type:             authenticator.TokenTypeRefresh,
				RegisteredClaims: jwt.RegisteredClaims{ID: ""},
			}, nil
		}

		_, err := uc.Refresh(context.Background(), "token-without-jti")
		if !errors.Is(err, authenticator.ErrInvalidToken) {
			t.Fatalf("error = %v, want %v", err, authenticator.ErrInvalidToken)
		}
	})
}

func TestAuthUsecase_Logout(t *testing.T) {
	users := newFakeUserRepo()
	tokens := newFakeTokenManager(24 * time.Hour)
	store := newFakeRefreshTokenStore()
	uc := NewAuthUsecase(users, &fakeAuthWalletRepo{}, &fakeTxManager{}, &fakePasswordHasher{}, tokens, store)

	regOut, err := uc.Register(context.Background(), RegisterInput{
		Username: "alice",
		Email:    "alice@example.com",
		Password: "password123",
	})
	if err != nil {
		t.Fatalf("Register() failed: %v", err)
	}

	t.Run("deletes refresh jti", func(t *testing.T) {
		claims, _ := tokens.ParseToken(regOut.RefreshToken)
		if err := uc.Logout(context.Background(), regOut.RefreshToken); err != nil {
			t.Fatalf("Logout() error: %v", err)
		}
		if _, exists := store.tokens[claims.ID]; exists {
			t.Errorf("expected jti %q to be deleted", claims.ID)
		}
	})

	t.Run("expired token is idempotent and returns nil", func(t *testing.T) {
		prevDeleteCalls := store.deleteCalls
		tokens.parseFn = func(string) (*authenticator.Claims, error) {
			return nil, fmt.Errorf("parse: %w", authenticator.ErrExpiredToken)
		}
		defer func() { tokens.parseFn = nil }()

		if err := uc.Logout(context.Background(), "expired-refresh-token"); err != nil {
			t.Fatalf("Logout(expired) error = %v, want nil", err)
		}
		if store.deleteCalls != prevDeleteCalls {
			t.Errorf("expected Delete not to be called for expired token")
		}
	})

	t.Run("access token rejected with ErrInvalidTokenType", func(t *testing.T) {
		err := uc.Logout(context.Background(), regOut.AccessToken)
		if !errors.Is(err, entity.ErrInvalidTokenType) {
			t.Fatalf("Logout(access) error = %v, want %v", err, entity.ErrInvalidTokenType)
		}
	})
}
