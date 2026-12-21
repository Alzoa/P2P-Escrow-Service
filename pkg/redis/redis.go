package redis

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/redis/go-redis/v9"
)


func NewRedis(ctx context.Context, host, port, password string, db, maxPoolSize int, dialTimeout, readTimeout, writeTimeout time.Duration) (*redis.Client, error) {
	if host == "" {
		return nil, fmt.Errorf("empty redis host")
	}
	if port == "" {
		return nil, fmt.Errorf("empty redis port")
	}
	if password == "" {
		return nil, fmt.Errorf("empty redis password")
	}
	if db < 0 {
		return nil, fmt.Errorf("invalid redis db: %d", db)
	}
	if maxPoolSize <= 0 {
		return nil, fmt.Errorf("invalid redis max pool size: %d", maxPoolSize)
	}
	if dialTimeout <= 0 {
		return nil, fmt.Errorf("invalid redis dial timeout: %s", dialTimeout)
	}
	if readTimeout <= 0 {
		return nil, fmt.Errorf("invalid redis read timeout: %s", readTimeout)
	}
	if writeTimeout <= 0 {
		return nil, fmt.Errorf("invalid redis write timeout: %s", writeTimeout)
	}

	client := redis.NewClient(&redis.Options{
		Addr:         net.JoinHostPort(host, port),
		Password:     password,
		DB:           db,
		PoolSize:     maxPoolSize,
		DialTimeout:  dialTimeout,
		ReadTimeout:  readTimeout,
		WriteTimeout: writeTimeout,
	})

	if err := client.Ping(ctx).Err(); err != nil {
		client.Close()
		return nil, fmt.Errorf("failed to connect to redis: %w", err)
	}
	return client, nil
}
