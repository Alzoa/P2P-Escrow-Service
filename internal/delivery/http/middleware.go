package httpdelivery

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"escrow-service/internal/entity"
	"escrow-service/pkg/authenticator"
	"fmt"
	"io"
	"log/slog"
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
	maxHeaderTokenLength            = 128
	requestIDHeader                 = "X-Request-ID"
	idempotencyKeyHeader            = "Idempotency-Key"
	idempotencyReplayHeader         = "X-Idempotency-Replay"
	adminAPIKeyHeader               = "X-Admin-Key"
	statusClientClosedRequest       = 499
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

type (
	userIDContextKey          struct{}
	requestIDContextKey       struct{}
	loggerContextKey          struct{}
	accessLogFieldsContextKey struct{}
)

type accessLogFields struct {
	userID int64
}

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

func withRequestID(ctx context.Context, requestID string) context.Context {
	return context.WithValue(ctx, requestIDContextKey{}, requestID)
}

func requestIDFromContext(ctx context.Context) (string, bool) {
	requestID, ok := ctx.Value(requestIDContextKey{}).(string)
	if !ok || requestID == "" {
		return "", false
	}
	return requestID, true
}

func withLogger(ctx context.Context, logger *slog.Logger) context.Context {
	return context.WithValue(ctx, loggerContextKey{}, logger)
}

func loggerFromContext(ctx context.Context) *slog.Logger {
	if ctx != nil {
		if logger, ok := ctx.Value(loggerContextKey{}).(*slog.Logger); ok && logger != nil {
			return logger
		}
	}
	return slog.Default()
}

func withAccessLogFields(ctx context.Context, fields *accessLogFields) context.Context {
	return context.WithValue(ctx, accessLogFieldsContextKey{}, fields)
}

func setAccessLogUserID(ctx context.Context, userID int64) {
	if fields, ok := ctx.Value(accessLogFieldsContextKey{}).(*accessLogFields); ok && fields != nil {
		fields.userID = userID
	}
}

type statusResponseWriter struct {
	http.ResponseWriter
	statusCode   int
	wroteHeader  bool
	bytesWritten int
}

func newStatusResponseWriter(w http.ResponseWriter) *statusResponseWriter {
	return &statusResponseWriter{
		ResponseWriter: w,
		statusCode:     http.StatusOK,
	}
}

func (w *statusResponseWriter) WriteHeader(statusCode int) {
	if w.wroteHeader {
		return
	}
	w.statusCode = statusCode
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(statusCode)
}

func (w *statusResponseWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytesWritten += n
	return n, err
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

func isValidHeaderToken(value string) bool {
	if len(value) == 0 || len(value) > maxHeaderTokenLength {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x21 || value[i] > 0x7e {
			return false
		}
	}
	return true
}

func generateRequestID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("fallback-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func RequestIDMiddleware(baseLogger *slog.Logger) func(http.Handler) http.Handler {
	if baseLogger == nil {
		baseLogger = slog.Default()
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqID := r.Header.Get(requestIDHeader)
			if !isValidHeaderToken(reqID) {
				reqID = generateRequestID()
			}

			w.Header().Set(requestIDHeader, reqID)

			reqLogger := baseLogger.With(slog.String("request_id", reqID))
			ctx := withRequestID(r.Context(), reqID)
			ctx = withLogger(ctx, reqLogger)

			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func LoggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		fields := &accessLogFields{}
		r = r.WithContext(withAccessLogFields(r.Context(), fields))
		sw := newStatusResponseWriter(w)

		next.ServeHTTP(sw, r)

		duration := time.Since(start)
		status := sw.statusCode
		clientCanceled := !sw.wroteHeader && r.Context().Err() != nil
		if clientCanceled {
			status = statusClientClosedRequest
		}

		level := slog.LevelInfo
		switch {
		case clientCanceled:
			level = slog.LevelWarn
		case status >= http.StatusInternalServerError:
			level = slog.LevelError
		case status >= http.StatusBadRequest:
			level = slog.LevelWarn
		case r.Method == http.MethodGet && r.URL.Path == "/health" && status == http.StatusOK:
			level = slog.LevelDebug
		}

		attrs := []slog.Attr{
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Int("status", status),
			slog.Int("bytes", sw.bytesWritten),
			slog.Duration("duration", duration),
			slog.Float64("duration_ms", float64(duration.Microseconds())/1000.0),
			slog.String("remote_addr", r.RemoteAddr),
		}
		if clientCanceled {
			attrs = append(attrs, slog.Bool("client_canceled", true))
		}
		if fields.userID > 0 {
			attrs = append(attrs, slog.Int64("user_id", fields.userID))
		}

		loggerFromContext(r.Context()).LogAttrs(r.Context(), level, "http request", attrs...)
	})
}

func RecoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw := newStatusResponseWriter(w)

		defer func() {
			if rec := recover(); rec != nil {
				if err, ok := rec.(error); ok && errors.Is(err, http.ErrAbortHandler) {
					panic(rec)
				}

				loggerFromContext(r.Context()).ErrorContext(
					r.Context(),
					"panic recovered",
					slog.Any("panic", rec),
					slog.String("stack", string(debug.Stack())),
				)

				if !sw.wroteHeader {
					writeError(r.Context(), sw, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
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
				writeError(r.Context(), w, http.StatusUnauthorized, "UNAUTHORIZED", "missing or invalid authorization header")
				return
			}

			claims, err := tokens.ParseToken(parts[1])
			if err != nil {
				handleError(r.Context(), w, err)
				return
			}

			if claims == nil || claims.UserID <= 0 {
				handleError(r.Context(), w, authenticator.ErrInvalidToken)
				return
			}
			if claims.Type != authenticator.TokenTypeAccess {
				handleError(r.Context(), w, entity.ErrInvalidTokenType)
				return
			}

			setAccessLogUserID(r.Context(), claims.UserID)
			ctx := withUserID(r.Context(), claims.UserID)
			ctx = withLogger(ctx, loggerFromContext(ctx).With(slog.Int64("user_id", claims.UserID)))
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func AdminMiddleware(apiKey string) func(http.Handler) http.Handler {
	expected := strings.TrimSpace(apiKey)
	if expected == "" {
		panic("httpdelivery: AdminMiddleware requires non-empty admin API key")
	}
	expectedBytes := []byte(expected)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			provided := strings.TrimSpace(r.Header.Get(adminAPIKeyHeader))
			if provided == "" || subtle.ConstantTimeCompare([]byte(provided), expectedBytes) != 1 {
				writeError(r.Context(), w, http.StatusUnauthorized, "UNAUTHORIZED", "invalid admin api key")
				return
			}

			next.ServeHTTP(w, r)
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
				handleError(r.Context(), w, errors.New("idempotency middleware requires authenticated user in context"))
				return
			}

			idemKey := strings.TrimSpace(r.Header.Get(idempotencyKeyHeader))
			if idemKey == "" {
				writeError(r.Context(), w, http.StatusBadRequest, "INVALID_IDEMPOTENCY_KEY", "Idempotency-Key header is required")
				return
			}
			if !isValidHeaderToken(idemKey) {
				writeError(r.Context(), w, http.StatusBadRequest, "INVALID_IDEMPOTENCY_KEY", "invalid Idempotency-Key header")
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
						handleError(r.Context(), w, mapped)
						return
					}
					handleError(r.Context(), w, fmt.Errorf("read request body: %w", err))
					return
				}
				r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			}

			redisKey := fmt.Sprintf("idem:%d:%s", userID, idemKey)
			requestHash := hashRequest(r.Method, r.URL.Path, bodyBytes)

			existing, acquired, err := store.Acquire(r.Context(), redisKey, requestHash, processingTTL)
			if err != nil {
				handleError(r.Context(), w, err)
				return
			}

			if !acquired {
				if existing == nil {
					handleError(r.Context(), w, errors.New("idempotency store returned nil record without acquiring lock"))
					return
				}
				writeReplayedResponse(r.Context(), w, existing)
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
					loggerFromContext(cleanupCtx).ErrorContext(
						cleanupCtx,
						"failed to delete idempotency key after panic",
						slog.String("redis_key", redisKey),
						slog.Any("err", err),
					)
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
					loggerFromContext(opCtx).ErrorContext(
						opCtx,
						"failed to delete idempotency key",
						slog.String("redis_key", redisKey),
						slog.Any("err", err),
					)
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
				loggerFromContext(opCtx).ErrorContext(
					opCtx,
					"failed to complete idempotency key",
					slog.String("redis_key", redisKey),
					slog.Any("err", err),
				)
			}
			finalized = true
		})
	}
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

func writeReplayedResponse(ctx context.Context, w http.ResponseWriter, record *entity.IdempotencyRecord) {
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
		loggerFromContext(ctx).WarnContext(ctx, "failed to write replayed idempotency response", slog.Any("err", err))
	}
}
