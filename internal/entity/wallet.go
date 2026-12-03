package entity

import (
	"time"
	"github.com/shopspring/decimal"
)


type Wallet struct {
	ID 				int64			`json:"id"`
	UserID			int64			`json:"user_id"`
	Balance			decimal.Decimal	`json:"balance"`	
	FrozenBalance 	decimal.Decimal `json:"frozen_balance"`
	Currency 		string			`json:"currency"`
	CreatedAt	 	time.Time		`json:"created_at"`
	UpdatedAt	 	time.Time		`json:"updated_at"`
}