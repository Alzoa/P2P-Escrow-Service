package httpdelivery

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

type RouterDeps struct {
	Health           *HealthHandler
	TokenParser      TokenParser
	IdempotencyStore IdempotencyStore
	IdempotencyCfg   IdempotencyConfig
}

func NewRouter(deps RouterDeps) http.Handler {
	if deps.Health == nil {
		panic("httpdelivery: NewRouter requires non-nil Health handler")
	}
	if isNilInterface(deps.TokenParser) {
		panic("httpdelivery: NewRouter requires non-nil TokenParser")
	}
	if isNilInterface(deps.IdempotencyStore) {
		panic("httpdelivery: NewRouter requires non-nil IdempotencyStore")
	}

	r := chi.NewRouter()

	r.Use(RecoverMiddleware)

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "route not found")
	})

	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
	})

	r.Get("/health", deps.Health.Check)

	return r
}
