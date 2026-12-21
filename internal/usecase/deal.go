package usecase

import (
	"context"
	"escrow-service/internal/entity"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"
)

type DealRepository interface {
	Create(ctx context.Context, deal *entity.Deal) error
	GetByID(ctx context.Context, id int64) (*entity.Deal, error)
	GetByIDForUpdate(ctx context.Context, id int64) (*entity.Deal, error)
	UpdateStatus(ctx context.Context, id int64, status entity.DealStatus) (time.Time, error)
	ListByUserID(ctx context.Context, userID int64) ([]*entity.Deal, error)
}

type DealWalletRepository interface {
	GetByUserIDForUpdate(ctx context.Context, userID int64) (*entity.Wallet, error)
	Update(ctx context.Context, wallet *entity.Wallet) error
}

type Locker interface {
	Acquire(ctx context.Context, key string, ttl time.Duration) (string, error)
	Release(ctx context.Context, key, token string) error
}

type DealUsecase struct {
	deals   DealRepository
	wallets DealWalletRepository
	tx      TxManager
	locker  Locker
	lockTTL time.Duration
	logger  *slog.Logger
}

func NewDealUsecase(
	deal DealRepository,
	wallet DealWalletRepository,
	tx TxManager,
	locker Locker,
	lockTTL time.Duration,
	logger *slog.Logger,
) *DealUsecase {
	if logger == nil {
		logger = slog.Default()
	}

	return &DealUsecase{
		deals:   deal,
		wallets: wallet,
		tx:      tx,
		locker:  locker,
		lockTTL: lockTTL,
		logger:  logger,
	}
}

type CreateDealInput struct {
	BuyerID     int64
	SellerID    int64
	Amount      decimal.Decimal
	Description string
}

func (u *DealUsecase) transferFrozenToSeller(txCtx context.Context, buyerID, sellerID int64, amount decimal.Decimal) error {
	var buyerWallet, sellerWallet *entity.Wallet
	var err error

	if buyerID == sellerID {
		return entity.ErrSelfDeal
	}
	if buyerID < sellerID {
		buyerWallet, err = u.wallets.GetByUserIDForUpdate(txCtx, buyerID)
		if err != nil {
			return err

		}
		sellerWallet, err = u.wallets.GetByUserIDForUpdate(txCtx, sellerID)
		if err != nil {
			return err
		}
	} else if buyerID > sellerID {
		sellerWallet, err = u.wallets.GetByUserIDForUpdate(txCtx, sellerID)
		if err != nil {
			return err
		}
		buyerWallet, err = u.wallets.GetByUserIDForUpdate(txCtx, buyerID)
		if err != nil {
			return err
		}
	}
	if buyerWallet.FrozenBalance.LessThan(amount) {
		return entity.ErrInsufficientFunds
	}

	newSellerBalance := sellerWallet.Balance.Add(amount)
	if newSellerBalance.GreaterThan(maxAmount) {
		return fmt.Errorf("seller wallet balance overflow: %w", entity.ErrInvalidInput)
	}

	buyerWallet.FrozenBalance = buyerWallet.FrozenBalance.Sub(amount)
	sellerWallet.Balance = newSellerBalance

	if err := u.wallets.Update(txCtx, buyerWallet); err != nil {
		return err
	}
	if err := u.wallets.Update(txCtx, sellerWallet); err != nil {
		return err
	}
	return nil
}

func (u *DealUsecase) refundFrozenToBuyer(txCtx context.Context, buyerID int64, amount decimal.Decimal) error {
	wallet, err := u.wallets.GetByUserIDForUpdate(txCtx, buyerID)
	if err != nil {
		return err
	}

	if wallet.FrozenBalance.LessThan(amount) {
		return entity.ErrInsufficientFunds
	}

	newBalance := wallet.Balance.Add(amount)
	if newBalance.GreaterThan(maxAmount) {
		return fmt.Errorf("buyer wallet balance overflow: %w", entity.ErrInvalidInput)
	}

	wallet.FrozenBalance = wallet.FrozenBalance.Sub(amount)
	wallet.Balance = newBalance

	if err := u.wallets.Update(txCtx, wallet); err != nil {
		return err
	}
	return nil
}

func (u *DealUsecase) withDealLock(ctx context.Context, dealID int64, fn func() error) error {
	key := fmt.Sprintf("lock:deal:%d", dealID)

	token, err := u.locker.Acquire(ctx, key, u.lockTTL)
	if err != nil {
		return fmt.Errorf("acquire deal lock: %w", err)
	}

	defer func() {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()

		if err := u.locker.Release(releaseCtx, key, token); err != nil {
			u.logger.WarnContext(
				releaseCtx,
				"failed to release deal lock",
				slog.Int64("deal_id", dealID),
				slog.String("lock_key", key),
				slog.Any("err", err),
			)
		}
	}()

	return fn()
}

func (u *DealUsecase) Create(ctx context.Context, input CreateDealInput) (*entity.Deal, error) {
	if input.BuyerID <= 0 || input.SellerID <= 0 {
		return nil, entity.ErrInvalidInput
	}
	if input.BuyerID == input.SellerID {
		return nil, entity.ErrSelfDeal
	}
	if err := validateAmount(input.Amount); err != nil {
		return nil, err
	}

	description := strings.TrimSpace(input.Description)

	if utf8.RuneCountInString(description) > 1000 {
		return nil, fmt.Errorf("description is too long(>1000): %w", entity.ErrInvalidInput)
	}

	deal := &entity.Deal{
		BuyerID:     input.BuyerID,
		SellerID:    input.SellerID,
		Amount:      input.Amount,
		Description: description,
	}

	if err := u.deals.Create(ctx, deal); err != nil {
		return nil, fmt.Errorf("not create deals: %w", err)
	}

	return deal, nil
}

func (u *DealUsecase) Fund(ctx context.Context, dealID, userID int64) (*entity.Deal, error) {
	var result *entity.Deal
	if dealID <= 0 || userID <= 0 {
		return nil, entity.ErrInvalidInput
	}

	if err := u.withDealLock(ctx, dealID, func() error {
		return u.tx.WithinTransaction(ctx, func(txCtx context.Context) error {
			deal, err := u.deals.GetByIDForUpdate(txCtx, dealID)
			if err != nil {
				return err
			}
			if deal.BuyerID != userID {
				return entity.ErrAccessDenied
			}
			if deal.Status != entity.DealStatusCreated {
				return entity.ErrInvalidDealStatus
			}

			wallet, err := u.wallets.GetByUserIDForUpdate(txCtx, deal.BuyerID)
			if err != nil {
				return err
			}

			if wallet.Balance.LessThan(deal.Amount) {
				return entity.ErrInsufficientFunds
			}

			newFrozenBalance := wallet.FrozenBalance.Add(deal.Amount)
			if newFrozenBalance.GreaterThan(maxAmount) {
				return fmt.Errorf("wallet frozen balance overflow: %w", entity.ErrInvalidInput)
			}

			wallet.Balance = wallet.Balance.Sub(deal.Amount)
			wallet.FrozenBalance = newFrozenBalance

			if err := u.wallets.Update(txCtx, wallet); err != nil {
				return err
			}
			updatedAt, err := u.deals.UpdateStatus(txCtx, dealID, entity.DealStatusFunded)
			if err != nil {
				return err
			}

			deal.Status = entity.DealStatusFunded
			deal.UpdatedAt = updatedAt
			result = deal
			return nil
		})
	}); err != nil {
		return nil, fmt.Errorf("fund failed: %w", err)
	}
	return result, nil
}

func (u *DealUsecase) Complete(ctx context.Context, dealID, userID int64) (*entity.Deal, error) {
	var result *entity.Deal
	if dealID <= 0 || userID <= 0 {
		return nil, entity.ErrInvalidInput
	}

	if err := u.withDealLock(ctx, dealID, func() error {
		return u.tx.WithinTransaction(ctx, func(txCtx context.Context) error {
			deal, err := u.deals.GetByIDForUpdate(txCtx, dealID)
			if err != nil {
				return err
			}
			if deal.BuyerID != userID {
				return entity.ErrAccessDenied
			}
			if deal.Status != entity.DealStatusFunded {
				return entity.ErrInvalidDealStatus
			}

			if err := u.transferFrozenToSeller(txCtx, deal.BuyerID, deal.SellerID, deal.Amount); err != nil {
				return err
			}

			deal.Status = entity.DealStatusCompleted
			updatedAt, err := u.deals.UpdateStatus(txCtx, dealID, deal.Status)
			if err != nil {
				return err
			}
			deal.UpdatedAt = updatedAt
			result = deal
			return nil
		})
	}); err != nil {
		return nil, fmt.Errorf("complete failed: %w", err)
	}
	return result, nil
}

func (u *DealUsecase) Cancel(ctx context.Context, dealID, userID int64) (*entity.Deal, error) {
	var result *entity.Deal
	if dealID <= 0 || userID <= 0 {
		return nil, entity.ErrInvalidInput
	}

	if err := u.withDealLock(ctx, dealID, func() error {
		return u.tx.WithinTransaction(ctx, func(txCtx context.Context) error {
			deal, err := u.deals.GetByIDForUpdate(txCtx, dealID)
			if err != nil {
				return err
			}

			if userID != deal.BuyerID && userID != deal.SellerID {
				return entity.ErrAccessDenied
			}

			switch deal.Status {

			case entity.DealStatusCreated:
				if userID != deal.BuyerID {
					return entity.ErrAccessDenied
				}

			case entity.DealStatusFunded:
				if userID != deal.SellerID {
					return entity.ErrAccessDenied
				}

				if err := u.refundFrozenToBuyer(txCtx, deal.BuyerID, deal.Amount); err != nil {
					return err
				}

			default:
				return entity.ErrInvalidDealStatus
			}

			deal.Status = entity.DealStatusCanceled
			updatedAt, err := u.deals.UpdateStatus(txCtx, dealID, deal.Status)
			if err != nil {
				return err
			}
			deal.UpdatedAt = updatedAt
			result = deal
			return nil
		})
	}); err != nil {
		return nil, fmt.Errorf("cancel failed: %w", err)
	}
	return result, nil
}

func (u *DealUsecase) Dispute(ctx context.Context, dealID, userID int64) (*entity.Deal, error) {
	var result *entity.Deal
	if dealID <= 0 || userID <= 0 {
		return nil, entity.ErrInvalidInput
	}

	if err := u.withDealLock(ctx, dealID, func() error {
		return u.tx.WithinTransaction(ctx, func(txCtx context.Context) error {
			deal, err := u.deals.GetByIDForUpdate(txCtx, dealID)
			if err != nil {
				return err
			}
			if userID != deal.BuyerID && userID != deal.SellerID {
				return entity.ErrAccessDenied
			}
			if deal.Status != entity.DealStatusFunded {
				return entity.ErrInvalidDealStatus
			}

			deal.Status = entity.DealStatusDisputed
			updatedAt, err := u.deals.UpdateStatus(txCtx, dealID, deal.Status)
			if err != nil {
				return err
			}
			deal.UpdatedAt = updatedAt
			result = deal
			return nil
		})
	}); err != nil {
		return nil, fmt.Errorf("dispute failed: %w", err)
	}
	return result, nil
}

func (u *DealUsecase) ResolveDispute(ctx context.Context, dealID int64, releaseToSeller bool) (*entity.Deal, error) {
	var result *entity.Deal
	if dealID <= 0 {
		return nil, entity.ErrInvalidInput
	}

	if err := u.withDealLock(ctx, dealID, func() error {
		return u.tx.WithinTransaction(ctx, func(txCtx context.Context) error {
			deal, err := u.deals.GetByIDForUpdate(txCtx, dealID)
			if err != nil {
				return err
			}
			if deal.Status != entity.DealStatusDisputed {
				return entity.ErrInvalidDealStatus
			}

			if releaseToSeller {
				if err := u.transferFrozenToSeller(txCtx, deal.BuyerID, deal.SellerID, deal.Amount); err != nil {
					return err
				}
				deal.Status = entity.DealStatusCompleted
			} else {
				if err := u.refundFrozenToBuyer(txCtx, deal.BuyerID, deal.Amount); err != nil {
					return err
				}
				deal.Status = entity.DealStatusCanceled
			}

			updatedAt, err := u.deals.UpdateStatus(txCtx, dealID, deal.Status)
			if err != nil {
				return err
			}
			deal.UpdatedAt = updatedAt
			result = deal
			return nil
		})
	}); err != nil {
		return nil, fmt.Errorf("resolve dispute failed: %w", err)
	}
	return result, nil
}

func (u *DealUsecase) GetByID(ctx context.Context, dealID, userID int64) (*entity.Deal, error) {
	if dealID <= 0 || userID <= 0 {
		return nil, entity.ErrInvalidInput
	}

	deal, err := u.deals.GetByID(ctx, dealID)
	if err != nil {
		return nil, fmt.Errorf("get deal by id: %w", err)
	}

	if userID != deal.BuyerID && userID != deal.SellerID {
		return nil, entity.ErrAccessDenied
	}
	return deal, nil
}

func (u *DealUsecase) ListByUserID(ctx context.Context, userID int64) ([]*entity.Deal, error) {
	if userID <= 0 {
		return nil, entity.ErrInvalidInput
	}

	deals, err := u.deals.ListByUserID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list deals by user id: %w", err)
	}

	return deals, nil
}
