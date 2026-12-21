package main

import (
	"context"
	"escrow-service/internal/config"
	"escrow-service/internal/repository/pgrepo"
	"escrow-service/internal/repository/redisrepo"
	"escrow-service/internal/usecase"
	"escrow-service/pkg/authenticator"
	"escrow-service/pkg/hasher"
	"escrow-service/pkg/postgres"
	"escrow-service/pkg/redis"
	"fmt"
	"log"
	"time"
)

func main() {
	ctx := context.Background()
	cfg := config.MustLoad()

	poolConn, err := postgres.NewPostgres(ctx, cfg.Postgres.URL, cfg.Postgres.MaxPoolSize)
	if err != nil {
		log.Fatalf("failed to init postgres: %v", err)
	}
	defer poolConn.Close()
	fmt.Println("Successful create poolPostgres")

	redisClient, err := redis.NewRedis(ctx, cfg.Redis.Host, cfg.Redis.Port, cfg.Redis.Password, cfg.Redis.DB, cfg.Redis.MaxPoolSize, cfg.Redis.DialTimeout, cfg.Redis.ReadTimeout, cfg.Redis.WriteTimeout)
	if err != nil {
		log.Fatalf("failed to init redis: %v", err)
	}
	defer func() {
		if err := redisClient.Close(); err != nil {
			log.Printf("failed to close redis client: %v", err)
		}
	}()
	fmt.Println("Successful create redis client")

	userRepo := pgrepo.NewUserRepo(poolConn)
	walletRepo := pgrepo.NewWalletRepo(poolConn)
	dealRepo := pgrepo.NewDealRepo(poolConn)
	txManager := pgrepo.NewTxManager(poolConn)
	costHash := hasher.NewHasher(0)
	redisLocker := redisrepo.NewLocker(redisClient)
	idempotencyStore := redisrepo.NewIdempotencyStore(redisClient)
	refreshTokenStore := redisrepo.NewRefreshTokenStore(redisClient)
	tokenManager, err := authenticator.NewTokenManager(cfg.JWT.JWTKey, cfg.JWT.AccessTTL, cfg.JWT.RefreshTTL)
	if err != nil {
		log.Fatalf("not create tokenManager: %v", err)
	}

	_ = usecase.NewAuthUsecase(userRepo, walletRepo, txManager, costHash, tokenManager, refreshTokenStore)

	_ = usecase.NewDealUsecase(dealRepo, walletRepo, txManager, redisLocker, 5*time.Second)

	_ = idempotencyStore
}
