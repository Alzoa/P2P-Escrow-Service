package httpdelivery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"escrow-service/internal/entity"
	"escrow-service/pkg/authenticator"
	"fmt"
	"io"
	"log"
	"net/http"
	"reflect"
	"runtime/debug"
	"strings"
	"time"
)

const (
	defaultIdempotencyProcessingTTL = 30 * time.Second
	defaultIdempotencyCompletedTTL  = 24 * time.Hour
	defaultIdempotencyOpTimeout     = 3 * time.Second
	maxIdempotencyKeyLength         = 128
	idempotencyKeyHeader            = "Idempotency-Key"
	idempotencyReplayHeader         = "X-Idempotency-Replay"
)

type TokenParser interface {
	ParseToken(strToken string) (*authenticator.Claims, error)
}

type IdempotencyStore interface {
	Acquire(ctx context.Context, key, requestHash string, processingTTL time.Duration) (*entity.IdempotencyRecord, bool, error)
	Complete(ctx context.Context, key string, record *entity.IdempotencyRecord, completedTTL time.Duration) error
	Delete(ctx context.Context, key string) error
}

type IdempotencyConfig struct {
	ProcessingTTL time.Duration
	CompletedTTL  time.Duration
}

type userIDContextKey struct{}

func withUserID(ctx context.Context, userID int64) context.Context {
	return context.WithValue(ctx, userIDContextKey{}, userID)
}

func userIDFromContext(ctx context.Context) (int64, bool) {
	userID, ok := ctx.Value(userIDContextKey{}).(int64)
	if !ok || userID <= 0 {
		return 0, false
	}
	return userID, true
}

type statusResponseWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

func (w *statusResponseWriter) WriteHeader(statusCode int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(statusCode)
}

func (w *statusResponseWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

type responseRecorder struct {
	http.ResponseWriter
	statusCode     int
	wroteHeader    bool
	transientError bool
	body           bytes.Buffer
}

func newResponseRecorder(w http.ResponseWriter) *responseRecorder {
	return &responseRecorder{
		ResponseWriter: w,
		statusCode:     http.StatusOK,
	}
}

func (r *responseRecorder) WriteHeader(statusCode int) {
	if r.wroteHeader {
		return
	}
	r.statusCode = statusCode
	r.wroteHeader = true
	r.ResponseWriter.WriteHeader(statusCode)
}

func (r *responseRecorder) Write(b []byte) (int, error) {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	r.body.Write(b)
	return r.ResponseWriter.Write(b)
}

func (r *responseRecorder) MarkTransientError() {
	r.transientError = true
}

func (r *responseRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func markTransientError(w http.ResponseWriter) {
	for w != nil {
		if marker, ok := w.(interface{ MarkTransientError() }); ok {
			marker.MarkTransientError()
			return
		}
		unwrapper, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return
		}
		w = unwrapper.Unwrap()
	}
}

func isNilInterface(v any) bool {
	if v == nil {
		return true
	}

	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Func, reflect.Interface, reflect.Map, reflect.Slice, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

func RecoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw := &statusResponseWriter{ResponseWriter: w}

		defer func() {
			if rec := recover(); rec != nil {
				if err, ok := rec.(error); ok && errors.Is(err, http.ErrAbortHandler) {
					panic(rec)
				}

				log.Printf("panic recovered: %v\n%s", rec, debug.Stack())

				if !sw.wroteHeader {
					writeError(sw, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
				}
			}
		}()

		next.ServeHTTP(sw, r)
	})
}

func AuthMiddleware(tokens TokenParser) func(http.Handler) http.Handler {
	if isNilInterface(tokens) {
		panic("httpdelivery: AuthMiddleware requires non-nil TokenParser")
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
			parts := strings.Split(authHeader, " ")
			if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" || strings.ContainsAny(parts[1], "\t\r\n") {
				writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "missing or invalid authorization header")
				return
			}

			claims, err := tokens.ParseToken(parts[1])
			if err != nil {
				handleError(w, err)
				return
			}

			if claims == nil || claims.UserID <= 0 {
				handleError(w, authenticator.ErrInvalidToken)
				return
			}
			if claims.Type != authenticator.TokenTypeAccess {
				handleError(w, entity.ErrInvalidTokenType)
				return
			}

			ctx := withUserID(r.Context(), claims.UserID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func IdempotencyMiddleware(store IdempotencyStore, cfg IdempotencyConfig) func(http.Handler) http.Handler {
	if isNilInterface(store) {
		panic("httpdelivery: IdempotencyMiddleware requires non-nil IdempotencyStore")
	}

	processingTTL := cfg.ProcessingTTL
	if processingTTL <= 0 {
		processingTTL = defaultIdempotencyProcessingTTL
	}
	completedTTL := cfg.CompletedTTL
	if completedTTL <= 0 {
		completedTTL = defaultIdempotencyCompletedTTL
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			userID, ok := userIDFromContext(r.Context())
			if !ok {
				handleError(w, errors.New("idempotency middleware requires authenticated user in context"))
				return
			}

			idemKey := strings.TrimSpace(r.Header.Get(idempotencyKeyHeader))
			if idemKey == "" {
				writeError(w, http.StatusBadRequest, "INVALID_IDEMPOTENCY_KEY", "Idempotency-Key header is required")
				return
			}
			if !isValidIdempotencyKey(idemKey) {
				writeError(w, http.StatusBadRequest, "INVALID_IDEMPOTENCY_KEY", "invalid Idempotency-Key header")
				return
			}

			var bodyBytes []byte
			if r.Body != nil {
				limitedBody := http.MaxBytesReader(w, r.Body, maxBodyBytes)
				var err error
				bodyBytes, err = io.ReadAll(limitedBody)
				_ = limitedBody.Close()
				if err != nil {
					if mapped, ok := classifyTransportOrLimitError(err); ok {
						handleError(w, mapped)
						return
					}
					handleError(w, fmt.Errorf("read request body: %w", err))
					return
				}
				r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			}

			redisKey := fmt.Sprintf("idem:%d:%s", userID, idemKey)
			requestHash := hashRequest(r.Method, r.URL.Path, bodyBytes)

			existing, acquired, err := store.Acquire(r.Context(), redisKey, requestHash, processingTTL)
			if err != nil {
				handleError(w, err)
				return
			}

			if !acquired {
				if existing == nil {
					handleError(w, errors.New("idempotency store returned nil record without acquiring lock"))
					return
				}
				writeReplayedResponse(w, existing)
				return
			}

			finalized := false
			defer func() {
				if finalized {
					return
				}
				cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), defaultIdempotencyOpTimeout)
				defer cancel()

				if err := store.Delete(cleanupCtx, redisKey); err != nil {
					log.Printf("failed to delete idempotency key %s after panic: %v", redisKey, err)
				}
			}()

			rec := newResponseRecorder(w)
			next.ServeHTTP(rec, r)

			opCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), defaultIdempotencyOpTimeout)
			defer cancel()

			shouldDelete := rec.statusCode >= http.StatusInternalServerError ||
				rec.transientError ||
				(!rec.wroteHeader && r.Context().Err() != nil)

			if shouldDelete {
				if err := store.Delete(opCtx, redisKey); err != nil {
					log.Printf("failed to delete idempotency key %s: %v", redisKey, err)
				}
				finalized = true
				return
			}

			record := &entity.IdempotencyRecord{
				RequestHash:  requestHash,
				StatusCode:   rec.statusCode,
				ResponseBody: rec.body.String(),
			}
			if err := store.Complete(opCtx, redisKey, record, completedTTL); err != nil {
				log.Printf("failed to complete idempotency key %s: %v", redisKey, err)
			}
			finalized = true
		})
	}
}

func isValidIdempotencyKey(key string) bool {
	if len(key) == 0 || len(key) > maxIdempotencyKeyLength {
		return false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x21 || key[i] > 0x7e {
			return false
		}
	}
	return true
}

func hashRequest(method, path string, body []byte) string {
	h := sha256.New()
	h.Write([]byte(method))
	h.Write([]byte{0})
	h.Write([]byte(path))
	h.Write([]byte{0})
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

func writeReplayedResponse(w http.ResponseWriter, record *entity.IdempotencyRecord) {
	statusCode := record.StatusCode
	if statusCode == 0 {
		statusCode = http.StatusOK
	}

	w.Header().Set(idempotencyReplayHeader, "true")
	if statusCode == http.StatusNoContent || len(record.ResponseBody) == 0 {
		w.WriteHeader(statusCode)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(statusCode)
	if _, err := w.Write([]byte(record.ResponseBody)); err != nil {
		log.Printf("failed to write replayed idempotency response: %v", err)
	}
}
