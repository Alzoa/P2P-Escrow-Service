package redisrepo

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"escrow-service/internal/entity"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

var ErrLockNotHeld = errors.New("lock not held")

type Locker struct {
	client *redis.Client
	script *redis.Script
}

func NewLocker(client *redis.Client) *Locker {
	return &Locker{
		client: client,
		script: redis.NewScript(`
			if redis.call("GET", KEYS[1]) == ARGV[1] then
				return redis.call("DEL", KEYS[1])
			else
				return 0
			end
		`),
	}
}

func (l *Locker) Acquire(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if key == "" {
		return "", entity.ErrInvalidInput
	}
	if ttl <= 0 {
		return "", entity.ErrInvalidInput
	}

	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("not create crypto token: %w", err)
	}
	ownerToken := hex.EncodeToString(b)

	acquired, err := l.client.SetNX(ctx, key, ownerToken, ttl).Result()
	if err != nil {
		return "", fmt.Errorf("failed to acquire lock: %w", err)
	}
	if !acquired {
		return "", entity.ErrResourceLocked
	}
	return ownerToken, nil
}

func (l *Locker) Release(ctx context.Context, key, token string) error {
	if key == "" || token == "" {
		return entity.ErrInvalidInput
	}

	num, err := l.script.Run(ctx, l.client, []string{key}, token).Int64()
	if err != nil {
		return fmt.Errorf("failed to release lock: %w", err)
	}
	if num == 0 {
		return ErrLockNotHeld
	}
	return nil
}
