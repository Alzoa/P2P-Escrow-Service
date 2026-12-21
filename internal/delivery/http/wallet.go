package httpdelivery

import (
	"context"
	"errors"
	"escrow-service/internal/entity"
	"net/http"
	"time"

	"github.com/shopspring/decimal"
)

type WalletUsecase interface {
	GetByUserID(ctx context.Context, userID int64) (*entity.Wallet, error)
	Deposit(ctx context.Context, userID int64, amount decimal.Decimal) (*entity.Wallet, error)
	Withdraw(ctx context.Context, userID int64, amount decimal.Decimal) (*entity.Wallet, error)
}

type WalletHandler struct {
	wallets WalletUsecase
}

func NewWalletHandler(wallets WalletUsecase) *WalletHandler {
	if isNilInterface(wallets) {
		panic("httpdelivery: NewWalletHandler requires non-nil WalletUsecase")
	}

	return &WalletHandler{
		wallets: wallets,
	}
}

type walletAmountRequest struct {
	Amount decimal.Decimal `json:"amount"`
}

type walletResponse struct {
	ID            int64     `json:"id"`
	UserID        int64     `json:"user_id"`
	Balance       string    `json:"balance"`
	FrozenBalance string    `json:"frozen_balance"`
	Currency      string    `json:"currency"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func toWalletResponse(wallet *entity.Wallet) (walletResponse, error) {
	if wallet == nil {
		return walletResponse{}, errors.New("wallet usecase returned nil wallet")
	}

	return walletResponse{
		ID:            wallet.ID,
		UserID:        wallet.UserID,
		Balance:       wallet.Balance.StringFixed(2),
		FrozenBalance: wallet.FrozenBalance.StringFixed(2),
		Currency:      wallet.Currency,
		CreatedAt:     wallet.CreatedAt,
		UpdatedAt:     wallet.UpdatedAt,
	}, nil
}

func writeWalletResponse(ctx context.Context, w http.ResponseWriter, status int, wallet *entity.Wallet) {
	resp, err := toWalletResponse(wallet)
	if err != nil {
		handleError(ctx, w, err)
		return
	}

	writeJSON(ctx, w, status, resp)
}

func (h *WalletHandler) GetMyWallet(w http.ResponseWriter, r *http.Request) {
	userID, ok := userIDFromContext(r.Context())
	if !ok {
		handleError(r.Context(), w, errors.New("authenticated user not found in context"))
		return
	}

	wallet, err := h.wallets.GetByUserID(r.Context(), userID)
	if err != nil {
		handleError(r.Context(), w, err)
		return
	}

	writeWalletResponse(r.Context(), w, http.StatusOK, wallet)
}

func (h *WalletHandler) Deposit(w http.ResponseWriter, r *http.Request) {
	userID, ok := userIDFromContext(r.Context())
	if !ok {
		handleError(r.Context(), w, errors.New("authenticated user not found in context"))
		return
	}

	var req walletAmountRequest
	if err := decodeJSON(w, r, &req); err != nil {
		handleError(r.Context(), w, err)
		return
	}

	wallet, err := h.wallets.Deposit(r.Context(), userID, req.Amount)
	if err != nil {
		handleError(r.Context(), w, err)
		return
	}

	writeWalletResponse(r.Context(), w, http.StatusOK, wallet)
}

func (h *WalletHandler) Withdraw(w http.ResponseWriter, r *http.Request) {
	userID, ok := userIDFromContext(r.Context())
	if !ok {
		handleError(r.Context(), w, errors.New("authenticated user not found in context"))
		return
	}

	var req walletAmountRequest
	if err := decodeJSON(w, r, &req); err != nil {
		handleError(r.Context(), w, err)
		return
	}

	wallet, err := h.wallets.Withdraw(r.Context(), userID, req.Amount)
	if err != nil {
		handleError(r.Context(), w, err)
		return
	}

	writeWalletResponse(r.Context(), w, http.StatusOK, wallet)
}
