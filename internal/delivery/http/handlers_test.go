package httpdelivery

import (
	"context"
	"encoding/json"
	"errors"
	"escrow-service/internal/entity"
	"escrow-service/internal/usecase"
	"escrow-service/pkg/authenticator"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/shopspring/decimal"
)

type stubAuthUsecase struct{}

func (stubAuthUsecase) Register(context.Context, usecase.RegisterInput) (*usecase.AuthOutput, error) {
	return nil, nil
}
func (stubAuthUsecase) Login(context.Context, usecase.LoginInput) (*usecase.AuthOutput, error) {
	return nil, nil
}
func (stubAuthUsecase) Refresh(context.Context, string) (*usecase.AuthOutput, error) { return nil, nil }
func (stubAuthUsecase) Logout(context.Context, string) error                         { return nil }

type stubWalletUsecase struct{}

func (stubWalletUsecase) GetByUserID(context.Context, int64) (*entity.Wallet, error) { return nil, nil }
func (stubWalletUsecase) Deposit(context.Context, int64, decimal.Decimal) (*entity.Wallet, error) {
	return nil, nil
}
func (stubWalletUsecase) Withdraw(context.Context, int64, decimal.Decimal) (*entity.Wallet, error) {
	return nil, nil
}

type stubDealUsecase struct {
	resolveCalls int
	lastDealID   int64
	lastRelease  bool
	resolveDeal  *entity.Deal
	resolveErr   error
}

func (s *stubDealUsecase) Create(context.Context, usecase.CreateDealInput) (*entity.Deal, error) {
	return nil, nil
}
func (s *stubDealUsecase) GetByID(context.Context, int64, int64) (*entity.Deal, error) {
	return nil, nil
}
func (s *stubDealUsecase) ListByUserID(context.Context, int64) ([]*entity.Deal, error) {
	return nil, nil
}
func (s *stubDealUsecase) Fund(context.Context, int64, int64) (*entity.Deal, error) { return nil, nil }
func (s *stubDealUsecase) Complete(context.Context, int64, int64) (*entity.Deal, error) {
	return nil, nil
}
func (s *stubDealUsecase) Cancel(context.Context, int64, int64) (*entity.Deal, error) {
	return nil, nil
}
func (s *stubDealUsecase) Dispute(context.Context, int64, int64) (*entity.Deal, error) {
	return nil, nil
}
func (s *stubDealUsecase) ResolveDispute(_ context.Context, dealID int64, releaseToSeller bool) (*entity.Deal, error) {
	s.resolveCalls++
	s.lastDealID = dealID
	s.lastRelease = releaseToSeller
	if s.resolveErr != nil {
		return nil, s.resolveErr
	}
	return s.resolveDeal, nil
}

func TestDecodeJSON(t *testing.T) {
	type payload struct {
		A int `json:"a"`
	}

	tests := []struct {
		name       string
		body       string
		wantStatus int
		wantCode   string
	}{
		{
			name:       "valid single object",
			body:       `{"a":1}`,
			wantStatus: http.StatusOK,
		},
		{
			name:       "empty body",
			body:       ``,
			wantStatus: http.StatusBadRequest,
			wantCode:   "INVALID_JSON",
		},
		{
			name:       "null literal",
			body:       `null`,
			wantStatus: http.StatusBadRequest,
			wantCode:   "INVALID_JSON",
		},
		{
			name:       "unknown field",
			body:       `{"a":1,"extra":2}`,
			wantStatus: http.StatusBadRequest,
			wantCode:   "INVALID_JSON",
		},
		{
			name:       "trailing JSON object",
			body:       `{"a":1}{"b":2}`,
			wantStatus: http.StatusBadRequest,
			wantCode:   "INVALID_JSON",
		},
		{
			name:       "exceeds maxBodyBytes",
			body:       `{"a":"` + strings.Repeat("x", int(maxBodyBytes)+10) + `"}`,
			wantStatus: http.StatusRequestEntityTooLarge,
			wantCode:   "BODY_TOO_LARGE",
		},
	}

	h := RequestIDMiddleware(testDiscardLogger())(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var dst payload
		if err := decodeJSON(w, r, &dst); err != nil {
			handleError(r.Context(), w, err)
			return
		}
		writeJSON(r.Context(), w, http.StatusOK, dst)
	}))

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/decode", strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantCode != "" {
				if code := decodeErrorCode(t, rec.Body.Bytes()); code != tc.wantCode {
					t.Errorf("code = %q, want %q", code, tc.wantCode)
				}
			}
		})
	}
}

func TestHealthHandler(t *testing.T) {
	okChecker := HealthCheckerFunc(func(context.Context) error { return nil })
	failChecker := HealthCheckerFunc(func(context.Context) error { return errors.New("dial tcp: secret-dsn failed") })

	t.Run("healthy returns 200 ok", func(t *testing.T) {
		h := RequestIDMiddleware(testDiscardLogger())(http.HandlerFunc(NewHealthHandler(okChecker, okChecker).Check))
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var resp healthResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal healthResponse: %v", err)
		}
		if resp.Status != "ok" || resp.Dependencies.Postgres != "ok" || resp.Dependencies.Redis != "ok" {
			t.Fatalf("unexpected health response: %+v", resp)
		}
	})

	t.Run("down dependency returns 503 degraded without leaking error details", func(t *testing.T) {
		h := RequestIDMiddleware(testDiscardLogger())(http.HandlerFunc(NewHealthHandler(okChecker, failChecker).Check))
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "secret-dsn") {
			t.Errorf("health response leaked underlying error details: %s", rec.Body.String())
		}
		var resp healthResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal healthResponse: %v", err)
		}
		if resp.Status != "degraded" || resp.Dependencies.Postgres != "ok" || resp.Dependencies.Redis != "unavailable" {
			t.Fatalf("unexpected degraded response: %+v", resp)
		}
	})

	t.Run("typed nil checker handled safely without panic", func(t *testing.T) {
		var typedNil HealthCheckerFunc
		h := RequestIDMiddleware(testDiscardLogger())(http.HandlerFunc(NewHealthHandler(typedNil, okChecker).Check))
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", rec.Code)
		}
	})
}

func TestRouter_ErrorsAndDealValidation(t *testing.T) {
	dealStub := &stubDealUsecase{
		resolveDeal: &entity.Deal{
			ID:       1,
			BuyerID:  10,
			SellerID: 20,
			Amount:   decimal.RequireFromString("50.00"),
			Currency: "USD",
			Status:   entity.DealStatusCanceled,
		},
	}

	okChecker := HealthCheckerFunc(func(context.Context) error { return nil })
	parser := &stubTokenParser{
		fn: func(tok string) (*authenticator.Claims, error) {
			if tok == "valid-access" {
				return &authenticator.Claims{
					UserID:           10,
					Type:             authenticator.TokenTypeAccess,
					RegisteredClaims: jwt.RegisteredClaims{ID: "jti-1"},
				}, nil
			}
			return nil, authenticator.ErrInvalidToken
		},
	}

	router := NewRouter(RouterDeps{
		Logger:           testDiscardLogger(),
		Health:           NewHealthHandler(okChecker, okChecker),
		Auth:             NewAuthHandler(stubAuthUsecase{}),
		Wallet:           NewWalletHandler(stubWalletUsecase{}),
		Deal:             NewDealHandler(dealStub),
		TokenParser:      parser,
		IdempotencyStore: newFakeIdempotencyStore(),
		AdminAPIKey:      "admin-secret",
	})

	t.Run("404 Not Found in JSON", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/does-not-exist", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound || decodeErrorCode(t, rec.Body.Bytes()) != "NOT_FOUND" {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("405 Method Not Allowed in JSON", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/health", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusMethodNotAllowed || decodeErrorCode(t, rec.Body.Bytes()) != "METHOD_NOT_ALLOWED" {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("ResolveDispute with empty JSON {} returns 400 INVALID_INPUT", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/deals/1/resolve", strings.NewReader(`{}`))
		req.Header.Set("X-Admin-Key", "admin-secret")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest || decodeErrorCode(t, rec.Body.Bytes()) != "INVALID_INPUT" {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if dealStub.resolveCalls != 0 {
			t.Errorf("expected ResolveDispute usecase not to be called, calls=%d", dealStub.resolveCalls)
		}
	})

	t.Run("ResolveDispute with release_to_seller=false calls usecase with false", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/deals/1/resolve", strings.NewReader(`{"release_to_seller":false}`))
		req.Header.Set("X-Admin-Key", "admin-secret")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if dealStub.resolveCalls != 1 || dealStub.lastDealID != 1 || dealStub.lastRelease != false {
			t.Errorf("unexpected resolve call: calls=%d dealID=%d release=%v", dealStub.resolveCalls, dealStub.lastDealID, dealStub.lastRelease)
		}
	})

	t.Run("invalid deal path id returns 400 INVALID_INPUT", func(t *testing.T) {
		for _, id := range []string{"abc", "0", "-5"} {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/deals/"+id, nil)
			req.Header.Set("Authorization", "Bearer valid-access")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest || decodeErrorCode(t, rec.Body.Bytes()) != "INVALID_INPUT" {
				t.Fatalf("id=%q status=%d body=%s", id, rec.Code, rec.Body.String())
			}
		}
	})
}
