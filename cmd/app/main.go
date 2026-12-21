package main

import (
	"context"
	"escrow-service/internal/config"
	httpdelivery "escrow-service/internal/delivery/http"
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

	authUsecase := usecase.NewAuthUsecase(userRepo, walletRepo, txManager, costHash, tokenManager, refreshTokenStore)
	walletUsecase := usecase.NewWalletUsecase(walletRepo, txManager)

	_ = usecase.NewDealUsecase(dealRepo, walletRepo, txManager, redisLocker, 5*time.Second)

	healthHandler := httpdelivery.NewHealthHandler(
		poolConn,
		httpdelivery.HealthCheckerFunc(func(ctx context.Context) error {
			return redisClient.Ping(ctx).Err()
		}),
	)
	authHandler := httpdelivery.NewAuthHandler(authUsecase)
	walletHandler := httpdelivery.NewWalletHandler(walletUsecase)

	router := httpdelivery.NewRouter(httpdelivery.RouterDeps{
		Health:           healthHandler,
		Auth:             authHandler,
		Wallet:           walletHandler,
		TokenParser:      tokenManager,
		IdempotencyStore: idempotencyStore,
		IdempotencyCfg: httpdelivery.IdempotencyConfig{
			ProcessingTTL: 30 * time.Second,
			CompletedTTL:  24 * time.Hour,
		},
	})

	server := httpdelivery.NewServer(httpdelivery.ServerConfig{
		Addr:         cfg.HTTP.Port,
		ReadTimeout:  cfg.HTTP.Timeout,
		WriteTimeout: cfg.HTTP.Timeout,
		IdleTimeout:  cfg.HTTP.IdleTimeout,
	}, router)

	log.Printf("starting HTTP server on %s", server.Addr())
	if err := server.Run(); err != nil {
		log.Fatalf("http server stopped with error: %v", err)
	}
}
