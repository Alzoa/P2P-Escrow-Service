package httpdelivery

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

type RouterDeps struct {
	Health *HealthHandler
}

func NewRouter(deps RouterDeps) http.Handler {
	r := chi.NewRouter()

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "route not found")
	})

	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
	})

	if deps.Health != nil {
		r.Get("/health", deps.Health.Check)
	}

	return r
}
