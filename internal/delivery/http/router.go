package httpdelivery

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

type RouterDeps struct {
	Health           *HealthHandler
	Auth             *AuthHandler
	Wallet           *WalletHandler
	TokenParser      TokenParser
	IdempotencyStore IdempotencyStore
	IdempotencyCfg   IdempotencyConfig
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
	if isNilInterface(deps.TokenParser) {
		panic("httpdelivery: NewRouter requires non-nil TokenParser")
	}
	if isNilInterface(deps.IdempotencyStore) {
		panic("httpdelivery: NewRouter requires non-nil IdempotencyStore")
	}

	authMW := AuthMiddleware(deps.TokenParser)
	idempotencyMW := IdempotencyMiddleware(deps.IdempotencyStore, deps.IdempotencyCfg)

	r := chi.NewRouter()

	r.Use(RecoverMiddleware)

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "route not found")
	})

	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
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
		})
	})

	return r
}
