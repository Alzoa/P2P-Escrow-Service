package httpdelivery

import (
	"bytes"
	"context"
	"encoding/json"
	"escrow-service/internal/entity"
	"escrow-service/pkg/authenticator"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func testDiscardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type stubTokenParser struct {
	fn func(strToken string) (*authenticator.Claims, error)
}

func (s *stubTokenParser) ParseToken(strToken string) (*authenticator.Claims, error) {
	return s.fn(strToken)
}

type fakeIdempotencyStore struct {
	mu            sync.Mutex
	records       map[string]*entity.IdempotencyRecord
	completeCalls int
	deleteCalls   int
}

func newFakeIdempotencyStore() *fakeIdempotencyStore {
	return &fakeIdempotencyStore{
		records: make(map[string]*entity.IdempotencyRecord),
	}
}

func (s *fakeIdempotencyStore) Acquire(_ context.Context, key, requestHash string, _ time.Duration) (*entity.IdempotencyRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if existing, ok := s.records[key]; ok {
		if existing.RequestHash != requestHash {
			return nil, false, entity.ErrIdempotencyMismatch
		}
		if existing.Status == entity.IdempotencyStatusProcessing {
			return nil, false, entity.ErrIdempotencyInProgress
		}
		cp := *existing
		return &cp, false, nil
	}

	s.records[key] = &entity.IdempotencyRecord{
		Status:      entity.IdempotencyStatusProcessing,
		RequestHash: requestHash,
		CreatedAt:   time.Now().UTC(),
	}
	return nil, true, nil
}

func (s *fakeIdempotencyStore) Complete(_ context.Context, key string, record *entity.IdempotencyRecord, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.completeCalls++
	cp := *record
	cp.Status = entity.IdempotencyStatusCompleted
	s.records[key] = &cp
	return nil
}

func (s *fakeIdempotencyStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.deleteCalls++
	delete(s.records, key)
	return nil
}

func decodeErrorCode(t *testing.T, body []byte) string {
	t.Helper()
	var resp errorResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("failed to unmarshal errorResponse %q: %v", string(body), err)
	}
	return resp.Error.Code
}

func TestRequestIDMiddleware(t *testing.T) {
	mw := RequestIDMiddleware(testDiscardLogger())

	t.Run("preserves valid X-Request-ID", func(t *testing.T) {
		var gotCtxID string
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotCtxID, _ = requestIDFromContext(r.Context())
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.Header.Set("X-Request-ID", "trace-abc-123")
		rec := httptest.NewRecorder()

		h.ServeHTTP(rec, req)

		if got := rec.Header().Get("X-Request-ID"); got != "trace-abc-123" {
			t.Errorf("response X-Request-ID = %q, want %q", got, "trace-abc-123")
		}
		if gotCtxID != "trace-abc-123" {
			t.Errorf("context request_id = %q, want %q", gotCtxID, "trace-abc-123")
		}
	})

	t.Run("regenerates when missing or invalid", func(t *testing.T) {
		cases := []struct {
			name   string
			header string
		}{
			{"missing", ""},
			{"with space", "bad request id"},
			{"with newline", "bad\nid"},
			{"too long", strings.Repeat("a", 129)},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var gotCtxID string
				h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					gotCtxID, _ = requestIDFromContext(r.Context())
					w.WriteHeader(http.StatusOK)
				}))

				req := httptest.NewRequest(http.MethodGet, "/test", nil)
				if tc.header != "" {
					req.Header.Set("X-Request-ID", tc.header)
				}
				rec := httptest.NewRecorder()

				h.ServeHTTP(rec, req)

				got := rec.Header().Get("X-Request-ID")
				if len(got) != 32 {
					t.Errorf("expected generated 32-char hex request_id, got %q", got)
				}
				if got != gotCtxID {
					t.Errorf("header X-Request-ID %q != context %q", got, gotCtxID)
				}
			})
		}
	})
}

func TestRecoverMiddleware(t *testing.T) {
	base := RequestIDMiddleware(testDiscardLogger())

	t.Run("recovers panic and returns 500 JSON", func(t *testing.T) {
		h := base(RecoverMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			panic("boom")
		})))

		req := httptest.NewRequest(http.MethodGet, "/panic", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
		if code := decodeErrorCode(t, rec.Body.Bytes()); code != "INTERNAL_ERROR" {
			t.Errorf("error code = %q, want INTERNAL_ERROR", code)
		}
	})

	t.Run("re-panics http.ErrAbortHandler", func(t *testing.T) {
		h := base(RecoverMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			panic(http.ErrAbortHandler)
		})))

		defer func() {
			rec := recover()
			if rec != http.ErrAbortHandler {
				t.Fatalf("expected http.ErrAbortHandler panic, got %v", rec)
			}
		}()

		req := httptest.NewRequest(http.MethodGet, "/abort", nil)
		h.ServeHTTP(httptest.NewRecorder(), req)
	})
}

func TestAuthMiddleware(t *testing.T) {
	parser := &stubTokenParser{
		fn: func(tok string) (*authenticator.Claims, error) {
			switch tok {
			case "valid-access":
				return &authenticator.Claims{
					UserID:           42,
					Type:             authenticator.TokenTypeAccess,
					RegisteredClaims: jwt.RegisteredClaims{ID: "jti-1"},
				}, nil
			case "valid-refresh":
				return &authenticator.Claims{
					UserID:           42,
					Type:             authenticator.TokenTypeRefresh,
					RegisteredClaims: jwt.RegisteredClaims{ID: "jti-2"},
				}, nil
			case "expired-token":
				return nil, authenticator.ErrExpiredToken
			default:
				return nil, authenticator.ErrInvalidToken
			}
		},
	}

	var capturedUserID int64
	h := RequestIDMiddleware(testDiscardLogger())(AuthMiddleware(parser)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedUserID, _ = userIDFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})))

	tests := []struct {
		name       string
		authHeader string
		wantStatus int
		wantCode   string
		wantUserID int64
	}{
		{"missing header", "", http.StatusUnauthorized, "UNAUTHORIZED", 0},
		{"wrong scheme", "Basic dXNlcjpwYXNz", http.StatusUnauthorized, "UNAUTHORIZED", 0},
		{"bearer without token", "Bearer ", http.StatusUnauthorized, "UNAUTHORIZED", 0},
		{"extra whitespace token", "Bearer a b", http.StatusUnauthorized, "UNAUTHORIZED", 0},
		{"expired token", "Bearer expired-token", http.StatusUnauthorized, "TOKEN_EXPIRED", 0},
		{"refresh token rejected", "Bearer valid-refresh", http.StatusUnauthorized, "UNAUTHORIZED", 0},
		{"valid access token", "bearer valid-access", http.StatusOK, "", 42},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			capturedUserID = 0
			req := httptest.NewRequest(http.MethodGet, "/protected", nil)
			if tc.authHeader != "" {
				req.Header.Set("Authorization", tc.authHeader)
			}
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
			if capturedUserID != tc.wantUserID {
				t.Errorf("userID in context = %d, want %d", capturedUserID, tc.wantUserID)
			}
		})
	}
}

func TestAdminMiddleware(t *testing.T) {
	h := RequestIDMiddleware(testDiscardLogger())(AdminMiddleware("top-secret-admin-key")(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	tests := []struct {
		name       string
		key        string
		wantStatus int
	}{
		{"missing key", "", http.StatusUnauthorized},
		{"wrong key", "wrong-key", http.StatusUnauthorized},
		{"valid key", "top-secret-admin-key", http.StatusOK},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/deals/1/resolve", nil)
			if tc.key != "" {
				req.Header.Set("X-Admin-Key", tc.key)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
		})
	}
}

func TestIdempotencyMiddleware(t *testing.T) {
	withAuthUser := func(next http.Handler) http.Handler {
		return RequestIDMiddleware(testDiscardLogger())(RecoverMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(withUserID(r.Context(), 7)))
		})))
	}

	t.Run("missing and invalid Idempotency-Key return 400", func(t *testing.T) {
		store := newFakeIdempotencyStore()
		h := withAuthUser(IdempotencyMiddleware(store, IdempotencyConfig{})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})))

		for _, key := range []string{"", "has space", strings.Repeat("k", 129)} {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/wallets/deposit", strings.NewReader(`{"amount":"10.00"}`))
			if key != "" {
				req.Header.Set("Idempotency-Key", key)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("key=%q status = %d, want 400", key, rec.Code)
			}
			if code := decodeErrorCode(t, rec.Body.Bytes()); code != "INVALID_IDEMPOTENCY_KEY" {
				t.Errorf("code = %q, want INVALID_IDEMPOTENCY_KEY", code)
			}
		}
	})

	t.Run("first request completes, replay skips handler, different body or URL returns 422", func(t *testing.T) {
		store := newFakeIdempotencyStore()
		handlerCalls := 0
		h := withAuthUser(IdempotencyMiddleware(store, IdempotencyConfig{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handlerCalls++
			bodyBytes, _ := io.ReadAll(r.Body)
			if string(bodyBytes) != `{"amount":"100.00"}` {
				t.Errorf("restored r.Body = %q, want original JSON", string(bodyBytes))
			}
			writeJSON(r.Context(), w, http.StatusCreated, map[string]string{"balance": "100.00"})
		})))

		// 1st request
		req1 := httptest.NewRequest(http.MethodPost, "/api/v1/wallets/deposit", strings.NewReader(`{"amount":"100.00"}`))
		req1.Header.Set("Idempotency-Key", "idem-1")
		rec1 := httptest.NewRecorder()
		h.ServeHTTP(rec1, req1)

		if rec1.Code != http.StatusCreated || handlerCalls != 1 || store.completeCalls != 1 {
			t.Fatalf("first call: status=%d calls=%d complete=%d", rec1.Code, handlerCalls, store.completeCalls)
		}

		// Replay with identical key and body
		req2 := httptest.NewRequest(http.MethodPost, "/api/v1/wallets/deposit", strings.NewReader(`{"amount":"100.00"}`))
		req2.Header.Set("Idempotency-Key", "idem-1")
		rec2 := httptest.NewRecorder()
		h.ServeHTTP(rec2, req2)

		if rec2.Code != http.StatusCreated || rec2.Header().Get("X-Idempotency-Replay") != "true" || handlerCalls != 1 {
			t.Fatalf("replay call: status=%d replay=%q calls=%d", rec2.Code, rec2.Header().Get("X-Idempotency-Replay"), handlerCalls)
		}
		if rec2.Body.String() != rec1.Body.String() {
			t.Errorf("replay body = %q, want %q", rec2.Body.String(), rec1.Body.String())
		}

		// Same key, different body -> 422
		req3 := httptest.NewRequest(http.MethodPost, "/api/v1/wallets/deposit", strings.NewReader(`{"amount":"200.00"}`))
		req3.Header.Set("Idempotency-Key", "idem-1")
		rec3 := httptest.NewRecorder()
		h.ServeHTTP(rec3, req3)
		if rec3.Code != http.StatusUnprocessableEntity || decodeErrorCode(t, rec3.Body.Bytes()) != "IDEMPOTENCY_MISMATCH" {
			t.Fatalf("different body: status=%d body=%s", rec3.Code, rec3.Body.String())
		}

		// Same key, same body, different URL -> 422
		req4 := httptest.NewRequest(http.MethodPost, "/api/v1/wallets/withdraw", strings.NewReader(`{"amount":"100.00"}`))
		req4.Header.Set("Idempotency-Key", "idem-1")
		rec4 := httptest.NewRecorder()
		h.ServeHTTP(rec4, req4)
		if rec4.Code != http.StatusUnprocessableEntity || decodeErrorCode(t, rec4.Body.Bytes()) != "IDEMPOTENCY_MISMATCH" {
			t.Fatalf("different URL: status=%d body=%s", rec4.Code, rec4.Body.String())
		}
	})

	t.Run("500, transient ErrResourceLocked, and panic delete key; deterministic 409 completes", func(t *testing.T) {
		cases := []struct {
			name         string
			handler      http.HandlerFunc
			wantStatus   int
			wantComplete int
			wantDelete   int
		}{
			{
				name: "500 internal error deletes key",
				handler: func(w http.ResponseWriter, r *http.Request) {
					writeError(r.Context(), w, http.StatusInternalServerError, "INTERNAL_ERROR", "boom")
				},
				wantStatus:   http.StatusInternalServerError,
				wantComplete: 0,
				wantDelete:   1,
			},
			{
				name: "transient ErrResourceLocked deletes key",
				handler: func(w http.ResponseWriter, r *http.Request) {
					handleError(r.Context(), w, entity.ErrResourceLocked)
				},
				wantStatus:   http.StatusConflict,
				wantComplete: 0,
				wantDelete:   1,
			},
			{
				name: "deterministic ErrInvalidDealStatus completes key",
				handler: func(w http.ResponseWriter, r *http.Request) {
					handleError(r.Context(), w, entity.ErrInvalidDealStatus)
				},
				wantStatus:   http.StatusConflict,
				wantComplete: 1,
				wantDelete:   0,
			},
			{
				name: "panic inside handler deletes key via defer",
				handler: func(http.ResponseWriter, *http.Request) {
					panic("unexpected nil deref")
				},
				wantStatus:   http.StatusInternalServerError,
				wantComplete: 0,
				wantDelete:   1,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				store := newFakeIdempotencyStore()
				h := withAuthUser(IdempotencyMiddleware(store, IdempotencyConfig{})(tc.handler))

				req := httptest.NewRequest(http.MethodPost, "/api/v1/deals/1/fund", bytes.NewReader(nil))
				req.Header.Set("Idempotency-Key", "key-case")
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)

				if rec.Code != tc.wantStatus {
					t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
				}
				if store.completeCalls != tc.wantComplete || store.deleteCalls != tc.wantDelete {
					t.Errorf("completeCalls=%d deleteCalls=%d, want complete=%d delete=%d", store.completeCalls, store.deleteCalls, tc.wantComplete, tc.wantDelete)
				}
			})
		}
	})
}
