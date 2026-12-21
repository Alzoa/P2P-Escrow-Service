package redisrepo

import (
	"context"
	"errors"
	"escrow-service/internal/entity"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

type RefreshTokenStore struct {
	client *redis.Client
}

func NewRefreshTokenStore(client *redis.Client) *RefreshTokenStore {
	return &RefreshTokenStore{
		client: client,
	}
}

func (t *RefreshTokenStore) refreshTokenKey(jti string) string {
	return "refresh:" + jti
}

func (t *RefreshTokenStore) Save(ctx context.Context, jti string, userID int64, ttl time.Duration) error {
	if jti == "" || userID <= 0 || ttl <= 0 {
		return entity.ErrInvalidInput
	}

	err := t.client.Set(ctx, t.refreshTokenKey(jti), userID, ttl).Err()
	if err != nil {
		return fmt.Errorf("failed to save refresh token: %w", err)
	}
	return nil
}

func (t *RefreshTokenStore) Consume(ctx context.Context, jti string) (int64, error) {
	if jti == "" {
		return 0, entity.ErrInvalidInput
	}

	userID, err := t.client.GetDel(ctx, t.refreshTokenKey(jti)).Int64()
	if errors.Is(err, redis.Nil) {
		return 0, entity.ErrTokenRevoked
	} else if err != nil {
		return 0, fmt.Errorf("failed to consume refresh token: %w", err)
	}
	return userID, nil
}

func (t *RefreshTokenStore) Delete(ctx context.Context, jti string) error {
	if jti == "" {
		return entity.ErrInvalidInput
	}

	key := t.refreshTokenKey(jti)
	if err := t.client.Del(ctx, key).Err(); err != nil {
		return fmt.Errorf("failed to delete refresh token: %w", err)
	}
	return nil
}
