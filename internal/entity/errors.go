package entity

import "errors"

var (
	ErrUserNotFound          = errors.New("user not found")
	ErrUserAlreadyExists     = errors.New("user already exists")
	ErrWalletNotFound        = errors.New("wallet not found")
	ErrInvalidInput          = errors.New("invalid input")
	ErrInvalidLogin          = errors.New("invalid login")
	ErrInvalidTokenType      = errors.New("invalid token type")
	ErrDealNotFound          = errors.New("deal not found")
	ErrInsufficientFunds     = errors.New("insufficient balance")
	ErrInvalidDealStatus     = errors.New("invalid deal status")
	ErrSelfDeal              = errors.New("self deal attempt")
	ErrAccessDenied          = errors.New("access denied")
	ErrResourceLocked        = errors.New("resource locked")
	ErrIdempotencyInProgress = errors.New("idempotency in progress")
	ErrIdempotencyMismatch   = errors.New("idempotency mismatch")
	ErrTokenRevoked          = errors.New("token revoked")
)
