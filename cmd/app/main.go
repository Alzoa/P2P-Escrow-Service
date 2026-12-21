package main

import (
	"context"
	"errors"
	"escrow-service/internal/config"
	httpdelivery "escrow-service/internal/delivery/http"
	"escrow-service/internal/repository/pgrepo"
	"escrow-service/internal/repository/redisrepo"
	"escrow-service/internal/usecase"
	"escrow-service/pkg/authenticator"
	"escrow-service/pkg/hasher"
	"escrow-service/pkg/logger"
	"escrow-service/pkg/postgres"
	"escrow-service/pkg/redis"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"
)

const (
	initTimeout            = 10 * time.Second
	defaultShutdownTimeout = 15 * time.Second
	dealLockTTL            = 5 * time.Second
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx)
	stop()
	if err != nil {
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		fallbackLog := logger.New(os.Getenv("APP_ENV"))
		fallbackLog.Error("failed to load configuration", slog.Any("err", err))
		return err
	}

	log := logger.New(cfg.App.Env)
	slog.SetDefault(log)

	log.Info("configuration loaded", slog.String("env", cfg.App.Env))

	initCtx, cancelInit := context.WithTimeout(ctx, initTimeout)
	defer cancelInit()

	poolConn, err := postgres.NewPostgres(initCtx, cfg.Postgres.URL, cfg.Postgres.MaxPoolSize)
	if err != nil {
		log.Error("failed to init postgres", slog.Any("err", err))
		return err
	}
	defer func() {
		poolConn.Close()
		log.Info("postgres pool closed")
	}()
	log.Info("postgres pool initialized", slog.Int("max_pool_size", int(cfg.Postgres.MaxPoolSize)))

	redisClient, err := redis.NewRedis(
		initCtx,
		cfg.Redis.Host,
		cfg.Redis.Port,
		cfg.Redis.Password,
		cfg.Redis.DB,
		cfg.Redis.MaxPoolSize,
		cfg.Redis.DialTimeout,
		cfg.Redis.ReadTimeout,
		cfg.Redis.WriteTimeout,
	)
	if err != nil {
		log.Error("failed to init redis", slog.Any("err", err))
		return err
	}
	defer func() {
		if err := redisClient.Close(); err != nil {
			log.Error("failed to close redis client", slog.Any("err", err))
			return
		}
		log.Info("redis client closed")
	}()
	log.Info("redis client initialized", slog.Int("db", cfg.Redis.DB), slog.Int("pool_size", cfg.Redis.MaxPoolSize))

	cancelInit()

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
		log.Error("failed to init token manager", slog.Any("err", err))
		return err
	}

	authUsecase := usecase.NewAuthUsecase(userRepo, walletRepo, txManager, costHash, tokenManager, refreshTokenStore)
	walletUsecase := usecase.NewWalletUsecase(walletRepo, txManager)
	dealUsecase := usecase.NewDealUsecase(dealRepo, walletRepo, txManager, redisLocker, dealLockTTL, log)

	healthHandler := httpdelivery.NewHealthHandler(
		poolConn,
		httpdelivery.HealthCheckerFunc(func(ctx context.Context) error {
			return redisClient.Ping(ctx).Err()
		}),
	)
	authHandler := httpdelivery.NewAuthHandler(authUsecase)
	walletHandler := httpdelivery.NewWalletHandler(walletUsecase)
	dealHandler := httpdelivery.NewDealHandler(dealUsecase)

	router := httpdelivery.NewRouter(httpdelivery.RouterDeps{
		Logger:           log,
		Health:           healthHandler,
		Auth:             authHandler,
		Wallet:           walletHandler,
		Deal:             dealHandler,
		TokenParser:      tokenManager,
		IdempotencyStore: idempotencyStore,
		IdempotencyCfg: httpdelivery.IdempotencyConfig{
			ProcessingTTL: 30 * time.Second,
			CompletedTTL:  24 * time.Hour,
		},
		AdminAPIKey: cfg.Admin.APIKey,
	})

	server := httpdelivery.NewServer(httpdelivery.ServerConfig{
		Addr:         cfg.HTTP.Port,
		ReadTimeout:  cfg.HTTP.Timeout,
		WriteTimeout: cfg.HTTP.Timeout,
		IdleTimeout:  cfg.HTTP.IdleTimeout,
		Logger:       log,
	}, router)

	serverErr := make(chan error, 1)
	go func() {
		log.Info("starting HTTP server", slog.String("addr", server.Addr()))
		serverErr <- server.Run()
	}()

	select {
	case err := <-serverErr:
		if err != nil {
			log.Error("http server stopped with error", slog.Any("err", err))
			return err
		}
		return nil

	case <-ctx.Done():
		shutdownTimeout := cfg.HTTP.ShutdownTimeout
		if shutdownTimeout <= 0 {
			shutdownTimeout = defaultShutdownTimeout
		}

		log.Info(
			"shutdown signal received, stopping HTTP server",
			slog.Duration("shutdown_timeout", shutdownTimeout),
		)

		shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancelShutdown()

		shutdownErr := server.Shutdown(shutdownCtx)
		if shutdownErr != nil {
			log.Error("http server graceful shutdown failed", slog.Any("err", shutdownErr))
		} else {
			log.Info("http server stopped gracefully")
		}

		runErr := <-serverErr
		if runErr != nil {
			log.Error("http server exited with error", slog.Any("err", runErr))
		}

		return errors.Join(shutdownErr, runErr)
	}
}
