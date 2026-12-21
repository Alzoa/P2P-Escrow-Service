package httpdelivery

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
)

type RouterDeps struct {
	Logger           *slog.Logger
	Health           *HealthHandler
	Auth             *AuthHandler
	Wallet           *WalletHandler
	Deal             *DealHandler
	TokenParser      TokenParser
	IdempotencyStore IdempotencyStore
	IdempotencyCfg   IdempotencyConfig
	AdminAPIKey      string
}

func NewRouter(deps RouterDeps) http.Handler {
	if deps.Health == nil {
		panic("httpdelivery: NewRouter requires non-nil Health handler")
	}
	if deps.Auth == nil {
		panic("httpdelivery: NewRouter requires non-nil Auth handler")
	}
	if deps.Wallet == nil {
		panic("httpdelivery: NewRouter requires non-nil Wallet handler")
	}
	if deps.Deal == nil {
		panic("httpdelivery: NewRouter requires non-nil Deal handler")
	}
	if isNilInterface(deps.TokenParser) {
		panic("httpdelivery: NewRouter requires non-nil TokenParser")
	}
	if isNilInterface(deps.IdempotencyStore) {
		panic("httpdelivery: NewRouter requires non-nil IdempotencyStore")
	}

	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}

	authMW := AuthMiddleware(deps.TokenParser)
	idempotencyMW := IdempotencyMiddleware(deps.IdempotencyStore, deps.IdempotencyCfg)
	adminMW := AdminMiddleware(deps.AdminAPIKey)

	r := chi.NewRouter()

	r.Use(RequestIDMiddleware(logger))
	r.Use(LoggingMiddleware)
	r.Use(RecoverMiddleware)

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		writeError(r.Context(), w, http.StatusNotFound, "NOT_FOUND", "route not found")
	})

	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		writeError(r.Context(), w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
	})

	r.Get("/health", deps.Health.Check)

	r.Route("/api/v1", func(r chi.Router) {
		r.Route("/auth", func(r chi.Router) {
			r.Post("/register", deps.Auth.Register)
			r.Post("/login", deps.Auth.Login)
			r.Post("/refresh", deps.Auth.Refresh)
			r.Post("/logout", deps.Auth.Logout)
		})

		r.Group(func(r chi.Router) {
			r.Use(authMW)

			r.Route("/wallets", func(r chi.Router) {
				r.Get("/me", deps.Wallet.GetMyWallet)
				r.With(idempotencyMW).Post("/deposit", deps.Wallet.Deposit)
				r.With(idempotencyMW).Post("/withdraw", deps.Wallet.Withdraw)
			})

			r.Route("/deals", func(r chi.Router) {
				r.With(idempotencyMW).Post("/", deps.Deal.Create)
				r.Get("/", deps.Deal.List)
				r.Get("/{id}", deps.Deal.GetByID)
				r.With(idempotencyMW).Post("/{id}/fund", deps.Deal.Fund)
				r.With(idempotencyMW).Post("/{id}/complete", deps.Deal.Complete)
				r.With(idempotencyMW).Post("/{id}/cancel", deps.Deal.Cancel)
				r.With(idempotencyMW).Post("/{id}/dispute", deps.Deal.Dispute)
			})
		})

		r.Route("/admin", func(r chi.Router) {
			r.Use(adminMW)

			r.Post("/deals/{id}/resolve", deps.Deal.ResolveDispute)
		})
	})

	return r
}
