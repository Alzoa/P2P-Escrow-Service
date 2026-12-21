package httpdelivery

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

const healthCheckTimeout = 2 * time.Second

type HealthChecker interface {
	Ping(ctx context.Context) error
}

type HealthCheckerFunc func(ctx context.Context) error

func (f HealthCheckerFunc) Ping(ctx context.Context) error {
	if f == nil {
		return errors.New("health checker func is nil")
	}
	return f(ctx)
}

type HealthHandler struct {
	postgres HealthChecker
	redis    HealthChecker
}

func NewHealthHandler(postgres, redis HealthChecker) *HealthHandler {
	if isNilInterface(postgres) {
		postgres = nil
	}
	if isNilInterface(redis) {
		redis = nil
	}

	return &HealthHandler{
		postgres: postgres,
		redis:    redis,
	}
}

type healthDependencies struct {
	Postgres string `json:"postgres"`
	Redis    string `json:"redis"`
}

type healthResponse struct {
	Status       string             `json:"status"`
	Dependencies healthDependencies `json:"dependencies"`
}

func (h *HealthHandler) Check(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), healthCheckTimeout)
	defer cancel()

	var (
		pgErr    error
		redisErr error
		wg       sync.WaitGroup
	)

	wg.Add(2)
	go func() {
		defer wg.Done()
		if h.postgres == nil {
			pgErr = errors.New("postgres health checker is nil")
			return
		}
		pgErr = h.postgres.Ping(ctx)
	}()

	go func() {
		defer wg.Done()
		if h.redis == nil {
			redisErr = errors.New("redis health checker is nil")
			return
		}
		redisErr = h.redis.Ping(ctx)
	}()

	wg.Wait()

	deps := healthDependencies{
		Postgres: "ok",
		Redis:    "ok",
	}
	status := "ok"
	httpStatus := http.StatusOK

	if pgErr != nil {
		loggerFromContext(ctx).ErrorContext(ctx, "health check failed", slog.String("dependency", "postgres"), slog.Any("err", pgErr))
		deps.Postgres = "unavailable"
		status = "degraded"
		httpStatus = http.StatusServiceUnavailable
	}
	if redisErr != nil {
		loggerFromContext(ctx).ErrorContext(ctx, "health check failed", slog.String("dependency", "redis"), slog.Any("err", redisErr))
		deps.Redis = "unavailable"
		status = "degraded"
		httpStatus = http.StatusServiceUnavailable
	}

	writeJSON(ctx, w, httpStatus, healthResponse{
		Status:       status,
		Dependencies: deps,
	})
}
