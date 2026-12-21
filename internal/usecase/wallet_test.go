package usecase

import (
	"context"
	"errors"
	"escrow-service/internal/entity"
	"testing"

	"github.com/shopspring/decimal"
)

type fakeWalletStore struct {
	wallets     map[int64]*entity.Wallet
	updateCalls int
	updateErr   error
}

func newFakeWalletStore(ws ...*entity.Wallet) *fakeWalletStore {
	m := make(map[int64]*entity.Wallet, len(ws))
	for _, w := range ws {
		cp := *w
		m[w.UserID] = &cp
	}
	return &fakeWalletStore{wallets: m}
}

func (s *fakeWalletStore) GetByUserID(_ context.Context, userID int64) (*entity.Wallet, error) {
	w, ok := s.wallets[userID]
	if !ok {
		return nil, entity.ErrWalletNotFound
	}
	cp := *w
	return &cp, nil
}

func (s *fakeWalletStore) GetByUserIDForUpdate(ctx context.Context, userID int64) (*entity.Wallet, error) {
	return s.GetByUserID(ctx, userID)
}

func (s *fakeWalletStore) Update(_ context.Context, wallet *entity.Wallet) error {
	s.updateCalls++
	if s.updateErr != nil {
		return s.updateErr
	}
	cp := *wallet
	s.wallets[wallet.UserID] = &cp
	return nil
}

func TestValidateAmount(t *testing.T) {
	tests := []struct {
		name    string
		amount  decimal.Decimal
		wantErr bool
	}{
		{"valid integer", decimal.RequireFromString("100"), false},
		{"valid two decimals", decimal.RequireFromString("100.55"), false},
		{"valid maxAmount", maxAmount, false},
		{"zero", decimal.Zero, true},
		{"negative", decimal.RequireFromString("-1"), true},
		{"three decimal places", decimal.RequireFromString("10.123"), true},
		{"exceeds maxAmount", maxAmount.Add(decimal.RequireFromString("0.01")), true},
		{"huge positive exponent DoS", decimal.New(1, 1000), true},
		{"huge negative exponent DoS", decimal.New(1, -1000), true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateAmount(tc.amount)
			if tc.wantErr {
				if !errors.Is(err, entity.ErrInvalidInput) {
					t.Fatalf("validateAmount(%s) = %v, want %v", tc.amount, err, entity.ErrInvalidInput)
				}
				return
			}
			if err != nil {
				t.Fatalf("validateAmount(%s) unexpected error: %v", tc.amount, err)
			}
		})
	}
}

func TestWalletUsecase_Deposit(t *testing.T) {
	t.Run("success adds to balance and preserves frozen balance", func(t *testing.T) {
		store := newFakeWalletStore(&entity.Wallet{
			ID:            1,
			UserID:        10,
			Balance:       decimal.RequireFromString("50.00"),
			FrozenBalance: decimal.RequireFromString("25.00"),
			Currency:      "USD",
		})
		tx := &fakeTxManager{}
		uc := NewWalletUsecase(store, tx)

		w, err := uc.Deposit(context.Background(), 10, decimal.RequireFromString("125.50"))
		if err != nil {
			t.Fatalf("Deposit() error: %v", err)
		}
		if tx.calls != 1 || store.updateCalls != 1 {
			t.Errorf("expected 1 tx and 1 update, got tx=%d update=%d", tx.calls, store.updateCalls)
		}
		if w.Balance.StringFixed(2) != "175.50" {
			t.Errorf("Balance = %s, want 175.50", w.Balance.StringFixed(2))
		}
		if w.FrozenBalance.StringFixed(2) != "25.00" {
			t.Errorf("FrozenBalance = %s, want 25.00", w.FrozenBalance.StringFixed(2))
		}
	})

	t.Run("overflow returns ErrInvalidInput without updating wallet", func(t *testing.T) {
		store := newFakeWalletStore(&entity.Wallet{
			ID:            1,
			UserID:        10,
			Balance:       maxAmount.Sub(decimal.RequireFromString("1.00")),
			FrozenBalance: decimal.Zero,
			Currency:      "USD",
		})
		uc := NewWalletUsecase(store, &fakeTxManager{})

		_, err := uc.Deposit(context.Background(), 10, decimal.RequireFromString("1.01"))
		if !errors.Is(err, entity.ErrInvalidInput) {
			t.Fatalf("Deposit(overflow) error = %v, want %v", err, entity.ErrInvalidInput)
		}
		if store.updateCalls != 0 {
			t.Errorf("expected 0 updates on overflow, got %d", store.updateCalls)
		}
	})

	t.Run("invalid userID or amount rejected before transaction", func(t *testing.T) {
		store := newFakeWalletStore()
		tx := &fakeTxManager{}
		uc := NewWalletUsecase(store, tx)

		if _, err := uc.Deposit(context.Background(), 0, decimal.RequireFromString("10.00")); !errors.Is(err, entity.ErrInvalidInput) {
			t.Fatalf("Deposit(userID=0) error = %v, want ErrInvalidInput", err)
		}
		if _, err := uc.Deposit(context.Background(), 10, decimal.New(1, 1000)); !errors.Is(err, entity.ErrInvalidInput) {
			t.Fatalf("Deposit(1e1000) error = %v, want ErrInvalidInput", err)
		}
		if tx.calls != 0 {
			t.Errorf("expected 0 tx calls on validation failure, got %d", tx.calls)
		}
	})
}

func TestWalletUsecase_Withdraw(t *testing.T) {
	t.Run("success subtracts from balance and preserves frozen balance", func(t *testing.T) {
		store := newFakeWalletStore(&entity.Wallet{
			ID:            1,
			UserID:        10,
			Balance:       decimal.RequireFromString("100.00"),
			FrozenBalance: decimal.RequireFromString("40.00"),
			Currency:      "USD",
		})
		uc := NewWalletUsecase(store, &fakeTxManager{})

		w, err := uc.Withdraw(context.Background(), 10, decimal.RequireFromString("35.25"))
		if err != nil {
			t.Fatalf("Withdraw() error: %v", err)
		}
		if w.Balance.StringFixed(2) != "64.75" {
			t.Errorf("Balance = %s, want 64.75", w.Balance.StringFixed(2))
		}
		if w.FrozenBalance.StringFixed(2) != "40.00" {
			t.Errorf("FrozenBalance = %s, want 40.00", w.FrozenBalance.StringFixed(2))
		}
	})

	t.Run("insufficient funds leaves balance and frozen balance unchanged", func(t *testing.T) {
		store := newFakeWalletStore(&entity.Wallet{
			ID:            1,
			UserID:        10,
			Balance:       decimal.RequireFromString("50.00"),
			FrozenBalance: decimal.RequireFromString("100.00"),
			Currency:      "USD",
		})
		uc := NewWalletUsecase(store, &fakeTxManager{})

		_, err := uc.Withdraw(context.Background(), 10, decimal.RequireFromString("60.00"))
		if !errors.Is(err, entity.ErrInsufficientFunds) {
			t.Fatalf("Withdraw() error = %v, want %v", err, entity.ErrInsufficientFunds)
		}
		if store.updateCalls != 0 {
			t.Errorf("expected 0 updates on insufficient funds, got %d", store.updateCalls)
		}
		got := store.wallets[10]
		if got.Balance.StringFixed(2) != "50.00" || got.FrozenBalance.StringFixed(2) != "100.00" {
			t.Errorf("wallet mutated on failed withdraw: %+v", got)
		}
	})
}

func TestWalletUsecase_GetByUserID(t *testing.T) {
	store := newFakeWalletStore(&entity.Wallet{
		ID:       1,
		UserID:   10,
		Balance:  decimal.RequireFromString("12.34"),
		Currency: "USD",
	})
	uc := NewWalletUsecase(store, &fakeTxManager{})

	if _, err := uc.GetByUserID(context.Background(), 0); !errors.Is(err, entity.ErrInvalidInput) {
		t.Fatalf("GetByUserID(0) error = %v, want ErrInvalidInput", err)
	}
	if _, err := uc.GetByUserID(context.Background(), 999); !errors.Is(err, entity.ErrWalletNotFound) {
		t.Fatalf("GetByUserID(999) error = %v, want ErrWalletNotFound", err)
	}
	w, err := uc.GetByUserID(context.Background(), 10)
	if err != nil {
		t.Fatalf("GetByUserID(10) unexpected error: %v", err)
	}
	if w.Balance.StringFixed(2) != "12.34" {
		t.Errorf("Balance = %s, want 12.34", w.Balance.StringFixed(2))
	}
}
