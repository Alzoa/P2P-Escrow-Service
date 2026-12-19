package redisrepo

import (
	"context"
	"encoding/json"
	"errors"
	"escrow-service/internal/entity"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

type IdempotencyStore struct {
	client *redis.Client
}

func NewIdempotencyStore(client *redis.Client) *IdempotencyStore {
	return &IdempotencyStore{
		client: client,
	}
}

func (i *IdempotencyStore) Acquire(ctx context.Context, key, requestHash string, processingTTL time.Duration) (*entity.IdempotencyRecord, bool, error) {
	if key == "" || requestHash == "" {
		return nil, false, entity.ErrInvalidInput
	}
	if processingTTL <= 0 {
		return nil, false, entity.ErrInvalidInput
	}

	idemRecord := entity.IdempotencyRecord{}
	idemRecord.Status = entity.IdempotencyStatusProcessing
	idemRecord.RequestHash = requestHash
	idemRecord.CreatedAt = time.Now().UTC()

	encoded, err := json.Marshal(idemRecord)
	if err != nil {
		return nil, false, fmt.Errorf("marshal idempotency record: %w", err)
	}

	acquired, err := i.client.SetNX(ctx, key, encoded, processingTTL).Result()
	if err != nil {
		return nil, false, fmt.Errorf("set nx: %w", err)
	}
	if acquired {
		return nil, true, nil
	}

	decoded, err := i.client.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, false, entity.ErrIdempotencyInProgress
	} else if err != nil {
		return nil, false, fmt.Errorf("failed to read the current value: %w", err)
	}

	var existing entity.IdempotencyRecord
	if err := json.Unmarshal(decoded, &existing); err != nil {
		return nil, false, fmt.Errorf("failed to unmarshal existing idempotency record: %w", err)
	}
	if existing.RequestHash != requestHash {
		return nil, false, entity.ErrIdempotencyMismatch
	}
	if existing.Status == entity.IdempotencyStatusProcessing {
		return nil, false, entity.ErrIdempotencyInProgress
	}
	if existing.Status != entity.IdempotencyStatusCompleted {
		return nil, false, fmt.Errorf("unknown idempotency status: %s", existing.Status)
	}
	return &existing, false, nil
}

func (i *IdempotencyStore) Complete(ctx context.Context, key string, record *entity.IdempotencyRecord, completedTTL time.Duration) error {
	if key == "" || record == nil || record.RequestHash == "" {
		return entity.ErrInvalidInput
	}
	if completedTTL <= 0 {
		return entity.ErrInvalidInput
	}

	record.Status = entity.IdempotencyStatusCompleted
	if record.CreatedAt.IsZero() {
		record.CreatedAt = time.Now().UTC()
	}

	encoded, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("marshal idempotency record: %w", err)
	}

	if err := i.client.Set(ctx, key, encoded, completedTTL).Err(); err != nil {
		return fmt.Errorf("failed to set idempotency record: %w", err)
	}

	return nil
}

func (i *IdempotencyStore) Delete(ctx context.Context, key string) error {
	if key == "" {
		return entity.ErrInvalidInput
	}

	if err := i.client.Del(ctx, key).Err(); err != nil {
		return fmt.Errorf("failed to delete idempotency record: %w", err)
	}
	return nil
}
