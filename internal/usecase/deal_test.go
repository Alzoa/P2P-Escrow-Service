package usecase

import (
	"context"
	"errors"
	"escrow-service/internal/entity"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

type fakeDealRepo struct {
	nextID int64
	deals  map[int64]*entity.Deal
}

func newFakeDealRepo(ds ...*entity.Deal) *fakeDealRepo {
	m := make(map[int64]*entity.Deal, len(ds))
	var maxID int64
	for _, d := range ds {
		cp := *d
		m[d.ID] = &cp
		if d.ID > maxID {
			maxID = d.ID
		}
	}
	return &fakeDealRepo{nextID: maxID + 1, deals: m}
}

func (r *fakeDealRepo) Create(_ context.Context, deal *entity.Deal) error {
	deal.ID = r.nextID
	r.nextID++
	deal.Currency = "USD"
	deal.Status = entity.DealStatusCreated
	now := time.Now().UTC()
	deal.CreatedAt = now
	deal.UpdatedAt = now
	cp := *deal
	r.deals[deal.ID] = &cp
	return nil
}

func (r *fakeDealRepo) GetByID(_ context.Context, id int64) (*entity.Deal, error) {
	d, ok := r.deals[id]
	if !ok {
		return nil, entity.ErrDealNotFound
	}
	cp := *d
	return &cp, nil
}

func (r *fakeDealRepo) GetByIDForUpdate(ctx context.Context, id int64) (*entity.Deal, error) {
	return r.GetByID(ctx, id)
}

func (r *fakeDealRepo) UpdateStatus(_ context.Context, id int64, status entity.DealStatus) (time.Time, error) {
	d, ok := r.deals[id]
	if !ok {
		return time.Time{}, entity.ErrDealNotFound
	}
	now := time.Now().UTC()
	d.Status = status
	d.UpdatedAt = now
	return now, nil
}

func (r *fakeDealRepo) ListByUserID(_ context.Context, userID int64) ([]*entity.Deal, error) {
	out := make([]*entity.Deal, 0)
	for _, d := range r.deals {
		if d.BuyerID == userID || d.SellerID == userID {
			cp := *d
			out = append(out, &cp)
		}
	}
	return out, nil
}

type fakeDealWalletRepo struct {
	wallets   map[int64]*entity.Wallet
	lockOrder []int64
}

func newFakeDealWalletRepo(ws ...*entity.Wallet) *fakeDealWalletRepo {
	m := make(map[int64]*entity.Wallet, len(ws))
	for _, w := range ws {
		cp := *w
		m[w.UserID] = &cp
	}
	return &fakeDealWalletRepo{wallets: m}
}

func (r *fakeDealWalletRepo) GetByUserIDForUpdate(_ context.Context, userID int64) (*entity.Wallet, error) {
	r.lockOrder = append(r.lockOrder, userID)
	w, ok := r.wallets[userID]
	if !ok {
		return nil, entity.ErrWalletNotFound
	}
	cp := *w
	return &cp, nil
}

func (r *fakeDealWalletRepo) Update(_ context.Context, wallet *entity.Wallet) error {
	cp := *wallet
	r.wallets[wallet.UserID] = &cp
	return nil
}

type fakeLocker struct {
	acquireErr    error
	tokenToReturn string
	acquireKey    string
	releaseKey    string
	releaseToken  string
	releaseCalls  int
}

func (l *fakeLocker) Acquire(_ context.Context, key string, _ time.Duration) (string, error) {
	l.acquireKey = key
	if l.acquireErr != nil {
		return "", l.acquireErr
	}
	tok := l.tokenToReturn
	if tok == "" {
		tok = "lock-token-1"
	}
	return tok, nil
}

func (l *fakeLocker) Release(_ context.Context, key, token string) error {
	l.releaseCalls++
	l.releaseKey = key
	l.releaseToken = token
	return nil
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestDealUsecase_Create(t *testing.T) {
	uc := NewDealUsecase(newFakeDealRepo(), newFakeDealWalletRepo(), &fakeTxManager{}, &fakeLocker{}, 5*time.Second, discardLogger())

	t.Run("success including 1000 Cyrillic runes", func(t *testing.T) {
		desc := strings.Repeat("я", 1000)
		deal, err := uc.Create(context.Background(), CreateDealInput{
			BuyerID:     1,
			SellerID:    2,
			Amount:      decimal.RequireFromString("100.00"),
			Description: "  " + desc + "  ",
		})
		if err != nil {
			t.Fatalf("Create() error: %v", err)
		}
		if deal.Status != entity.DealStatusCreated {
			t.Errorf("Status = %q, want %q", deal.Status, entity.DealStatusCreated)
		}
		if deal.Description != desc {
			t.Errorf("Description not trimmed properly")
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		cases := []struct {
			name    string
			input   CreateDealInput
			wantErr error
		}{
			{
				name: "self deal",
				input: CreateDealInput{
					BuyerID:  1,
					SellerID: 1,
					Amount:   decimal.RequireFromString("10.00"),
				},
				wantErr: entity.ErrSelfDeal,
			},
			{
				name: "zero amount",
				input: CreateDealInput{
					BuyerID:  1,
					SellerID: 2,
					Amount:   decimal.Zero,
				},
				wantErr: entity.ErrInvalidInput,
			},
			{
				name: "amount with 3 decimals",
				input: CreateDealInput{
					BuyerID:  1,
					SellerID: 2,
					Amount:   decimal.RequireFromString("10.123"),
				},
				wantErr: entity.ErrInvalidInput,
			},
			{
				name: "description over 1000 Cyrillic runes",
				input: CreateDealInput{
					BuyerID:     1,
					SellerID:    2,
					Amount:      decimal.RequireFromString("10.00"),
					Description: strings.Repeat("я", 1001),
				},
				wantErr: entity.ErrInvalidInput,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := uc.Create(context.Background(), tc.input)
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Create() error = %v, want %v", err, tc.wantErr)
				}
			})
		}
	})
}

func TestDealUsecase_StateMachine(t *testing.T) {
	ctx := context.Background()

	t.Run("happy path fund and complete", func(t *testing.T) {
		deals := newFakeDealRepo(&entity.Deal{
			ID:       1,
			BuyerID:  10,
			SellerID: 20,
			Amount:   decimal.RequireFromString("100.00"),
			Status:   entity.DealStatusCreated,
		})
		wallets := newFakeDealWalletRepo(
			&entity.Wallet{UserID: 10, Balance: decimal.RequireFromString("250.00"), FrozenBalance: decimal.Zero},
			&entity.Wallet{UserID: 20, Balance: decimal.RequireFromString("10.00"), FrozenBalance: decimal.Zero},
		)
		uc := NewDealUsecase(deals, wallets, &fakeTxManager{}, &fakeLocker{}, 5*time.Second, discardLogger())

		// Seller cannot fund
		if _, err := uc.Fund(ctx, 1, 20); !errors.Is(err, entity.ErrAccessDenied) {
			t.Fatalf("seller Fund() error = %v, want ErrAccessDenied", err)
		}

		// Buyer funds
		d, err := uc.Fund(ctx, 1, 10)
		if err != nil {
			t.Fatalf("buyer Fund() error: %v", err)
		}
		if d.Status != entity.DealStatusFunded {
			t.Fatalf("Status = %q, want funded", d.Status)
		}
		if wallets.wallets[10].Balance.StringFixed(2) != "150.00" || wallets.wallets[10].FrozenBalance.StringFixed(2) != "100.00" {
			t.Fatalf("unexpected buyer wallet after fund: %+v", wallets.wallets[10])
		}

		// Second fund -> ErrInvalidDealStatus
		if _, err := uc.Fund(ctx, 1, 10); !errors.Is(err, entity.ErrInvalidDealStatus) {
			t.Fatalf("second Fund() error = %v, want ErrInvalidDealStatus", err)
		}

		// Seller cannot complete
		if _, err := uc.Complete(ctx, 1, 20); !errors.Is(err, entity.ErrAccessDenied) {
			t.Fatalf("seller Complete() error = %v, want ErrAccessDenied", err)
		}

		// Buyer completes
		d, err = uc.Complete(ctx, 1, 10)
		if err != nil {
			t.Fatalf("buyer Complete() error: %v", err)
		}
		if d.Status != entity.DealStatusCompleted {
			t.Fatalf("Status = %q, want completed", d.Status)
		}
		if wallets.wallets[10].FrozenBalance.StringFixed(2) != "0.00" {
			t.Errorf("buyer FrozenBalance = %s, want 0.00", wallets.wallets[10].FrozenBalance.StringFixed(2))
		}
		if wallets.wallets[20].Balance.StringFixed(2) != "110.00" {
			t.Errorf("seller Balance = %s, want 110.00", wallets.wallets[20].Balance.StringFixed(2))
		}
	})

	t.Run("cancel from created and funded", func(t *testing.T) {
		deals := newFakeDealRepo(
			&entity.Deal{ID: 1, BuyerID: 10, SellerID: 20, Amount: decimal.RequireFromString("50.00"), Status: entity.DealStatusCreated},
			&entity.Deal{ID: 2, BuyerID: 10, SellerID: 20, Amount: decimal.RequireFromString("50.00"), Status: entity.DealStatusFunded},
		)
		wallets := newFakeDealWalletRepo(
			&entity.Wallet{UserID: 10, Balance: decimal.RequireFromString("100.00"), FrozenBalance: decimal.RequireFromString("50.00")},
			&entity.Wallet{UserID: 20, Balance: decimal.Zero, FrozenBalance: decimal.Zero},
		)
		uc := NewDealUsecase(deals, wallets, &fakeTxManager{}, &fakeLocker{}, 5*time.Second, discardLogger())

		// Created: seller denied, buyer succeeds
		if _, err := uc.Cancel(ctx, 1, 20); !errors.Is(err, entity.ErrAccessDenied) {
			t.Fatalf("seller Cancel(created) = %v, want ErrAccessDenied", err)
		}
		d1, err := uc.Cancel(ctx, 1, 10)
		if err != nil || d1.Status != entity.DealStatusCanceled {
			t.Fatalf("buyer Cancel(created) = (%+v, %v), want canceled", d1, err)
		}

		// Funded: buyer denied, seller succeeds and refunds buyer
		if _, err := uc.Cancel(ctx, 2, 10); !errors.Is(err, entity.ErrAccessDenied) {
			t.Fatalf("buyer Cancel(funded) = %v, want ErrAccessDenied", err)
		}
		d2, err := uc.Cancel(ctx, 2, 20)
		if err != nil || d2.Status != entity.DealStatusCanceled {
			t.Fatalf("seller Cancel(funded) = (%+v, %v), want canceled", d2, err)
		}
		if wallets.wallets[10].Balance.StringFixed(2) != "150.00" || wallets.wallets[10].FrozenBalance.StringFixed(2) != "0.00" {
			t.Errorf("buyer wallet not refunded after funded cancel: %+v", wallets.wallets[10])
		}
	})

	t.Run("dispute and resolve both directions", func(t *testing.T) {
		deals := newFakeDealRepo(
			&entity.Deal{ID: 1, BuyerID: 10, SellerID: 20, Amount: decimal.RequireFromString("40.00"), Status: entity.DealStatusFunded},
			&entity.Deal{ID: 2, BuyerID: 10, SellerID: 20, Amount: decimal.RequireFromString("60.00"), Status: entity.DealStatusFunded},
		)
		wallets := newFakeDealWalletRepo(
			&entity.Wallet{UserID: 10, Balance: decimal.RequireFromString("50.00"), FrozenBalance: decimal.RequireFromString("100.00")},
			&entity.Wallet{UserID: 20, Balance: decimal.RequireFromString("10.00"), FrozenBalance: decimal.Zero},
		)
		uc := NewDealUsecase(deals, wallets, &fakeTxManager{}, &fakeLocker{}, 5*time.Second, discardLogger())

		// Stranger cannot dispute
		if _, err := uc.Dispute(ctx, 1, 99); !errors.Is(err, entity.ErrAccessDenied) {
			t.Fatalf("stranger Dispute() = %v, want ErrAccessDenied", err)
		}
		// Resolve non-disputed -> ErrInvalidDealStatus
		if _, err := uc.ResolveDispute(ctx, 1, true); !errors.Is(err, entity.ErrInvalidDealStatus) {
			t.Fatalf("ResolveDispute(funded) = %v, want ErrInvalidDealStatus", err)
		}

		// Dispute both
		if _, err := uc.Dispute(ctx, 1, 10); err != nil {
			t.Fatalf("Dispute(1) error: %v", err)
		}
		if _, err := uc.Dispute(ctx, 2, 20); err != nil {
			t.Fatalf("Dispute(2) error: %v", err)
		}

		// Resolve 1 -> release to seller
		d1, err := uc.ResolveDispute(ctx, 1, true)
		if err != nil || d1.Status != entity.DealStatusCompleted {
			t.Fatalf("ResolveDispute(1, true) = (%+v, %v), want completed", d1, err)
		}
		if wallets.wallets[20].Balance.StringFixed(2) != "50.00" || wallets.wallets[10].FrozenBalance.StringFixed(2) != "60.00" {
			t.Fatalf("unexpected balances after releaseToSeller=true: buyer=%+v seller=%+v", wallets.wallets[10], wallets.wallets[20])
		}

		// Resolve 2 -> refund buyer
		d2, err := uc.ResolveDispute(ctx, 2, false)
		if err != nil || d2.Status != entity.DealStatusCanceled {
			t.Fatalf("ResolveDispute(2, false) = (%+v, %v), want canceled", d2, err)
		}
		if wallets.wallets[10].Balance.StringFixed(2) != "110.00" || wallets.wallets[10].FrozenBalance.StringFixed(2) != "0.00" {
			t.Fatalf("unexpected buyer wallet after refund: %+v", wallets.wallets[10])
		}
	})
}

func TestDealUsecase_Complete_LockOrdering(t *testing.T) {
	tests := []struct {
		name      string
		buyerID   int64
		sellerID  int64
		wantOrder []int64
	}{
		{
			name:      "buyerID < sellerID locks buyer then seller",
			buyerID:   2,
			sellerID:  7,
			wantOrder: []int64{2, 7},
		},
		{
			name:      "buyerID > sellerID locks seller then buyer",
			buyerID:   9,
			sellerID:  3,
			wantOrder: []int64{3, 9},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			deals := newFakeDealRepo(&entity.Deal{
				ID:       1,
				BuyerID:  tc.buyerID,
				SellerID: tc.sellerID,
				Amount:   decimal.RequireFromString("50.00"),
				Status:   entity.DealStatusFunded,
			})
			wallets := newFakeDealWalletRepo(
				&entity.Wallet{UserID: tc.buyerID, Balance: decimal.Zero, FrozenBalance: decimal.RequireFromString("50.00")},
				&entity.Wallet{UserID: tc.sellerID, Balance: decimal.Zero, FrozenBalance: decimal.Zero},
			)
			uc := NewDealUsecase(deals, wallets, &fakeTxManager{}, &fakeLocker{}, 5*time.Second, discardLogger())

			if _, err := uc.Complete(context.Background(), 1, tc.buyerID); err != nil {
				t.Fatalf("Complete() error: %v", err)
			}
			if !reflect.DeepEqual(wallets.lockOrder, tc.wantOrder) {
				t.Fatalf("GetByUserIDForUpdate call order = %v, want %v", wallets.lockOrder, tc.wantOrder)
			}
		})
	}
}

func TestDealUsecase_DistributedLock(t *testing.T) {
	t.Run("busy lock skips transaction", func(t *testing.T) {
		locker := &fakeLocker{acquireErr: entity.ErrResourceLocked}
		tx := &fakeTxManager{}
		uc := NewDealUsecase(newFakeDealRepo(), newFakeDealWalletRepo(), tx, locker, 5*time.Second, discardLogger())

		_, err := uc.Fund(context.Background(), 42, 10)
		if !errors.Is(err, entity.ErrResourceLocked) {
			t.Fatalf("Fund() error = %v, want ErrResourceLocked", err)
		}
		if tx.calls != 0 {
			t.Errorf("tx.calls = %d, want 0 when lock is busy", tx.calls)
		}
		if locker.releaseCalls != 0 {
			t.Errorf("releaseCalls = %d, want 0 when acquire failed", locker.releaseCalls)
		}
	})

	t.Run("lock is released with exact token even when transaction fails", func(t *testing.T) {
		locker := &fakeLocker{tokenToReturn: "unique-lock-token-99"}
		tx := &fakeTxManager{}
		deals := newFakeDealRepo(&entity.Deal{
			ID:       42,
			BuyerID:  10,
			SellerID: 20,
			Amount:   decimal.RequireFromString("500.00"),
			Status:   entity.DealStatusCreated,
		})
		wallets := newFakeDealWalletRepo(
			&entity.Wallet{UserID: 10, Balance: decimal.RequireFromString("10.00"), FrozenBalance: decimal.Zero},
		)
		uc := NewDealUsecase(deals, wallets, tx, locker, 5*time.Second, discardLogger())

		_, err := uc.Fund(context.Background(), 42, 10)
		if !errors.Is(err, entity.ErrInsufficientFunds) {
			t.Fatalf("Fund() error = %v, want ErrInsufficientFunds", err)
		}
		if locker.releaseCalls != 1 {
			t.Fatalf("releaseCalls = %d, want 1", locker.releaseCalls)
		}
		if locker.releaseKey != "lock:deal:42" || locker.releaseToken != "unique-lock-token-99" {
			t.Errorf("Release(%q, %q), want (%q, %q)", locker.releaseKey, locker.releaseToken, "lock:deal:42", "unique-lock-token-99")
		}
	})
}
