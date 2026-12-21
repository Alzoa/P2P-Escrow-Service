package usecase

import (
	"context"
	"escrow-service/internal/entity"
	"fmt"

	"github.com/shopspring/decimal"
)

const (
	minAmountExponent = -18
	maxAmountExponent = 15
	maxAmountBitLen   = 120
)

var maxAmount = decimal.RequireFromString("9999999999999999.99")

func validateAmount(amount decimal.Decimal) error {
	if amount.Sign() <= 0 {
		return fmt.Errorf("amount must be greater than zero: %w", entity.ErrInvalidInput)
	}
	exp := amount.Exponent()
	if exp > maxAmountExponent || exp < minAmountExponent || amount.Coefficient().BitLen() > maxAmountBitLen {
		return fmt.Errorf("amount is out of allowed range: %w", entity.ErrInvalidInput)
	}
	if amount.GreaterThan(maxAmount) {
		return fmt.Errorf("amount exceeds maximum allowed value: %w", entity.ErrInvalidInput)
	}
	if !amount.Equal(amount.Round(2)) {
		return fmt.Errorf("amount must have at most 2 decimal places: %w", entity.ErrInvalidInput)
	}
	return nil
}

type WalletStore interface {
	GetByUserID(ctx context.Context, userID int64) (*entity.Wallet, error)
	GetByUserIDForUpdate(ctx context.Context, userID int64) (*entity.Wallet, error)
	Update(ctx context.Context, wallet *entity.Wallet) error
}

type WalletUsecase struct {
	wallets WalletStore
	tx      TxManager
}

func NewWalletUsecase(wallets WalletStore, tx TxManager) *WalletUsecase {
	return &WalletUsecase{
		wallets: wallets,
		tx:      tx,
	}
}

func (u *WalletUsecase) GetByUserID(ctx context.Context, userID int64) (*entity.Wallet, error) {
	if userID <= 0 {
		return nil, entity.ErrInvalidInput
	}

	wallet, err := u.wallets.GetByUserID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("get wallet by user id: %w", err)
	}

	return wallet, nil
}

func (u *WalletUsecase) Deposit(ctx context.Context, userID int64, amount decimal.Decimal) (*entity.Wallet, error) {
	if userID <= 0 {
		return nil, entity.ErrInvalidInput
	}
	if err := validateAmount(amount); err != nil {
		return nil, err
	}

	var updated *entity.Wallet
	if err := u.tx.WithinTransaction(ctx, func(txCtx context.Context) error {
		wallet, err := u.wallets.GetByUserIDForUpdate(txCtx, userID)
		if err != nil {
			return err
		}

		newBalance := wallet.Balance.Add(amount)
		if newBalance.GreaterThan(maxAmount) {
			return fmt.Errorf("wallet balance overflow: %w", entity.ErrInvalidInput)
		}

		wallet.Balance = newBalance
		if err := u.wallets.Update(txCtx, wallet); err != nil {
			return err
		}

		updated = wallet
		return nil
	}); err != nil {
		return nil, fmt.Errorf("deposit failed: %w", err)
	}

	return updated, nil
}

func (u *WalletUsecase) Withdraw(ctx context.Context, userID int64, amount decimal.Decimal) (*entity.Wallet, error) {
	if userID <= 0 {
		return nil, entity.ErrInvalidInput
	}
	if err := validateAmount(amount); err != nil {
		return nil, err
	}

	var updated *entity.Wallet
	if err := u.tx.WithinTransaction(ctx, func(txCtx context.Context) error {
		wallet, err := u.wallets.GetByUserIDForUpdate(txCtx, userID)
		if err != nil {
			return err
		}

		if wallet.Balance.LessThan(amount) {
			return entity.ErrInsufficientFunds
		}

		wallet.Balance = wallet.Balance.Sub(amount)
		if err := u.wallets.Update(txCtx, wallet); err != nil {
			return err
		}

		updated = wallet
		return nil
	}); err != nil {
		return nil, fmt.Errorf("withdraw failed: %w", err)
	}

	return updated, nil
}
