package main

import (
	"context"
	"escrow-service/internal/config"
	"escrow-service/internal/repository/pgrepo"
	"escrow-service/internal/usecase"
	"escrow-service/pkg/authenticator"
	"escrow-service/pkg/hasher"
	"escrow-service/pkg/postgres"
	"fmt"
	"log"
)

func main() {
	ctx := context.Background()
	cfg := config.MustLoad()
	poolConn, err := postgres.NewPostgres(ctx, cfg.Postgres.URL, cfg.Postgres.MaxPoolSize)
	if err != nil {
		log.Fatalf("failed to init postgres: %v", err)
	}
	defer poolConn.Close()
	fmt.Println("Successful create pool")

	userRepo := pgrepo.NewUserRepo(poolConn)
	walletRepo := pgrepo.NewWalletRepo(poolConn)
	txManager := pgrepo.NewTxManager(poolConn)
	costHash := hasher.NewHasher(0)
	tokenManager, err := authenticator.NewTokenManager(cfg.JWT.JWTKey, cfg.JWT.AccessTTL, cfg.JWT.RefreshTTL)
	if err != nil {
		log.Fatalf("not create tokenManager: %v", err)
	}
	
	_ = usecase.NewAuthUsecase(userRepo, walletRepo, txManager, costHash, tokenManager)

	dealRepo := pgrepo.NewDealRepo(poolConn)
	_ = usecase.NewDealUsecase(dealRepo, walletRepo, txManager)
	if err != nil {
		log.Fatalf("not create dealUsecase: %v", err)
	}
	
}