package entity

import (
	"time"

	"github.com/shopspring/decimal"
)

type DealStatus string

const (
	DealStatusCreated   DealStatus = "created"
	DealStatusCompleted DealStatus = "completed"
	DealStatusFunded    DealStatus = "funded"
	DealStatusCanceled  DealStatus = "canceled"
	DealStatusDisputed  DealStatus = "disputed"
)

type Deal struct {
	ID          int64           `json:"id"`
	BuyerID     int64           `json:"buyer_id"`
	SellerID    int64           `json:"seller_id"`
	Amount      decimal.Decimal `json:"amount"`
	Currency    string          `json:"currency"`
	Status      DealStatus      `json:"status"`
	Description string          `json:"description"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}
