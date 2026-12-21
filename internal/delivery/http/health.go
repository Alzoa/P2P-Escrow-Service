package httpdelivery

import (
	"context"
	"errors"
	"log"
	"net/http"
	"reflect"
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
	if isNilChecker(postgres) {
		postgres = nil
	}
	if isNilChecker(redis) {
		redis = nil
	}

	return &HealthHandler{
		postgres: postgres,
		redis:    redis,
	}
}

func isNilChecker(c HealthChecker) bool {
	if c == nil {
		return true
	}

	v := reflect.ValueOf(c)
	switch v.Kind() {
	case reflect.Ptr, reflect.Func, reflect.Interface, reflect.Map, reflect.Slice, reflect.Chan:
		return v.IsNil()
	default:
		return false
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
		log.Printf("health check failed for postgres: %v", pgErr)
		deps.Postgres = "unavailable"
		status = "degraded"
		httpStatus = http.StatusServiceUnavailable
	}
	if redisErr != nil {
		log.Printf("health check failed for redis: %v", redisErr)
		deps.Redis = "unavailable"
		status = "degraded"
		httpStatus = http.StatusServiceUnavailable
	}

	writeJSON(w, httpStatus, healthResponse{
		Status:       status,
		Dependencies: deps,
	})
}
