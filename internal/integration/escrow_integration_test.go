//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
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
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ilyakaznacheev/cleanenv"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	goredis "github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
)

var uniqueSeq atomic.Int64

type testEnv struct {
	t           *testing.T
	server      *httptest.Server
	client      *http.Client
	pool        *pgxpool.Pool
	redisClient *goredis.Client
	adminKey    string

	mu        sync.Mutex
	userIDs   []int64
	dealIDs   []int64
	redisKeys []string
}

func loadIntegrationConfig(t *testing.T) *config.Config {
	t.Helper()

	for _, path := range []string{".env", "../../.env"} {
		if _, err := os.Stat(path); err == nil {
			_ = godotenv.Load(path)
			break
		}
	}

	if os.Getenv("DB_URL") == "" {
		t.Skip("DB_URL is not set; skipping integration tests")
	}

	var cfg config.Config
	if err := cleanenv.ReadEnv(&cfg); err != nil {
		t.Fatalf("failed to load integration config: %v", err)
	}
	return &cfg
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()

	cfg := loadIntegrationConfig(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := postgres.NewPostgres(ctx, cfg.Postgres.URL, cfg.Postgres.MaxPoolSize)
	if err != nil {
		t.Fatalf("postgres init failed: %v", err)
	}

	rdb, err := redis.NewRedis(
		ctx,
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
		pool.Close()
		t.Fatalf("redis init failed: %v", err)
	}

	tokenManager, err := authenticator.NewTokenManager(cfg.JWT.JWTKey, cfg.JWT.AccessTTL, cfg.JWT.RefreshTTL)
	if err != nil {
		_ = rdb.Close()
		pool.Close()
		t.Fatalf("token manager init failed: %v", err)
	}

	discardLog := slog.New(slog.NewTextHandler(io.Discard, nil))

	userRepo := pgrepo.NewUserRepo(pool)
	walletRepo := pgrepo.NewWalletRepo(pool)
	dealRepo := pgrepo.NewDealRepo(pool)
	txManager := pgrepo.NewTxManager(pool)
	fastHasher := hasher.NewHasher(bcrypt.MinCost)
	locker := redisrepo.NewLocker(rdb)
	idemStore := redisrepo.NewIdempotencyStore(rdb)
	refreshStore := redisrepo.NewRefreshTokenStore(rdb)

	authUC := usecase.NewAuthUsecase(userRepo, walletRepo, txManager, fastHasher, tokenManager, refreshStore)
	walletUC := usecase.NewWalletUsecase(walletRepo, txManager)
	dealUC := usecase.NewDealUsecase(dealRepo, walletRepo, txManager, locker, 5*time.Second, discardLog)

	router := httpdelivery.NewRouter(httpdelivery.RouterDeps{
		Logger: discardLog,
		Health: httpdelivery.NewHealthHandler(
			pool,
			httpdelivery.HealthCheckerFunc(func(ctx context.Context) error {
				return rdb.Ping(ctx).Err()
			}),
		),
		Auth:             httpdelivery.NewAuthHandler(authUC),
		Wallet:           httpdelivery.NewWalletHandler(walletUC),
		Deal:             httpdelivery.NewDealHandler(dealUC),
		TokenParser:      tokenManager,
		IdempotencyStore: idemStore,
		IdempotencyCfg: httpdelivery.IdempotencyConfig{
			ProcessingTTL: 30 * time.Second,
			CompletedTTL:  24 * time.Hour,
		},
		AdminAPIKey: cfg.Admin.APIKey,
	})

	srv := httptest.NewServer(router)

	env := &testEnv{
		t:           t,
		server:      srv,
		client:      &http.Client{Timeout: 10 * time.Second},
		pool:        pool,
		redisClient: rdb,
		adminKey:    cfg.Admin.APIKey,
	}

	t.Cleanup(func() {
		srv.Close()

		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanCancel()

		env.mu.Lock()
		deals := append([]int64(nil), env.dealIDs...)
		users := append([]int64(nil), env.userIDs...)
		keys := append([]string(nil), env.redisKeys...)
		env.mu.Unlock()

		if len(deals) > 0 {
			if _, err := pool.Exec(cleanCtx, `DELETE FROM escrow.deals WHERE id = ANY($1)`, deals); err != nil {
				t.Errorf("cleanup deals failed: %v", err)
			}
		}
		if len(users) > 0 {
			if _, err := pool.Exec(cleanCtx, `DELETE FROM escrow.users WHERE id = ANY($1)`, users); err != nil {
				t.Errorf("cleanup users failed: %v", err)
			}
		}
		if len(keys) > 0 {
			if err := rdb.Del(cleanCtx, keys...).Err(); err != nil {
				t.Errorf("cleanup redis keys failed: %v", err)
			}
		}

		_ = rdb.Close()
		pool.Close()
	})

	return env
}

func (e *testEnv) trackUser(id int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.userIDs = append(e.userIDs, id)
}

func (e *testEnv) trackDeal(id int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.dealIDs = append(e.dealIDs, id)
}

func (e *testEnv) newIdemKey(userID int64, prefix string) string {
	key := fmt.Sprintf("it-%s-%d-%d", prefix, time.Now().UnixNano(), uniqueSeq.Add(1))
	e.mu.Lock()
	e.redisKeys = append(e.redisKeys, fmt.Sprintf("idem:%d:%s", userID, key))
	e.mu.Unlock()
	return key
}

func (e *testEnv) doJSONErr(method, path string, body any, headers map[string]string) (*http.Response, []byte, error) {
	var bodyReader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, nil, fmt.Errorf("marshal request body: %w", err)
		}
		bodyReader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequest(method, e.server.URL+path, bodyReader)
	if err != nil {
		return nil, nil, fmt.Errorf("new request %s %s: %w", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("do request %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("read response body: %w", err)
	}
	return resp, respBody, nil
}

func (e *testEnv) doJSON(method, path string, body any, headers map[string]string) (*http.Response, []byte) {
	e.t.Helper()

	resp, respBody, err := e.doJSONErr(method, path, body, headers)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp, respBody
}

type authRespDTO struct {
	User struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
		Email    string `json:"email"`
	} `json:"user"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
}

type walletRespDTO struct {
	ID            int64  `json:"id"`
	UserID        int64  `json:"user_id"`
	Balance       string `json:"balance"`
	FrozenBalance string `json:"frozen_balance"`
	Currency      string `json:"currency"`
}

type dealRespDTO struct {
	ID       int64  `json:"id"`
	BuyerID  int64  `json:"buyer_id"`
	SellerID int64  `json:"seller_id"`
	Amount   string `json:"amount"`
	Status   string `json:"status"`
}

type errorRespDTO struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (e *testEnv) registerUser(prefix string) (int64, string) {
	e.t.Helper()

	id := uniqueSeq.Add(1)
	ts := time.Now().UnixNano()
	username := fmt.Sprintf("it_%s_%d_%d", prefix, ts%1_000_000, id)
	email := fmt.Sprintf("%s@example.com", username)

	resp, body := e.doJSON(http.MethodPost, "/api/v1/auth/register", map[string]string{
		"username": username,
		"email":    email,
		"password": "testpassword123",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		e.t.Fatalf("register %s failed: status=%d body=%s", prefix, resp.StatusCode, string(body))
	}

	var out authRespDTO
	if err := json.Unmarshal(body, &out); err != nil {
		e.t.Fatalf("unmarshal register response: %v", err)
	}
	e.trackUser(out.User.ID)

	// Logout test refresh token on cleanup or delete via refresh API? Simpler: revoke refresh token in cleanup.
	refreshTok := out.RefreshToken
	e.t.Cleanup(func() {
		_, _ = e.doJSON(http.MethodPost, "/api/v1/auth/logout", map[string]string{
			"refresh_token": refreshTok,
		}, nil)
	})

	return out.User.ID, out.AccessToken
}

func (e *testEnv) getWallet(accessToken string) walletRespDTO {
	e.t.Helper()

	resp, body := e.doJSON(http.MethodGet, "/api/v1/wallets/me", nil, map[string]string{
		"Authorization": "Bearer " + accessToken,
	})
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("GET /wallets/me failed: status=%d body=%s", resp.StatusCode, string(body))
	}
	var w walletRespDTO
	if err := json.Unmarshal(body, &w); err != nil {
		e.t.Fatalf("unmarshal wallet: %v", err)
	}
	return w
}

func TestIntegration_EscrowHappyPathAndDispute(t *testing.T) {
	env := newTestEnv(t)

	buyerID, buyerToken := env.registerUser("buyer")
	sellerID, sellerToken := env.registerUser("seller")

	// 1. Deposit 500.00 into buyer wallet
	resp, body := env.doJSON(http.MethodPost, "/api/v1/wallets/deposit", map[string]string{
		"amount": "500.00",
	}, map[string]string{
		"Authorization":   "Bearer " + buyerToken,
		"Idempotency-Key": env.newIdemKey(buyerID, "dep"),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("deposit failed: status=%d body=%s", resp.StatusCode, string(body))
	}

	// 2. Happy path: create deal #1 (120.50) -> fund -> complete
	resp, body = env.doJSON(http.MethodPost, "/api/v1/deals", map[string]any{
		"seller_id":   sellerID,
		"amount":      "120.50",
		"description": "Integration happy path deal",
	}, map[string]string{
		"Authorization":   "Bearer " + buyerToken,
		"Idempotency-Key": env.newIdemKey(buyerID, "create1"),
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create deal #1 failed: status=%d body=%s", resp.StatusCode, string(body))
	}
	var deal1 dealRespDTO
	if err := json.Unmarshal(body, &deal1); err != nil {
		t.Fatalf("unmarshal deal #1: %v", err)
	}
	env.trackDeal(deal1.ID)

	resp, body = env.doJSON(http.MethodPost, fmt.Sprintf("/api/v1/deals/%d/fund", deal1.ID), nil, map[string]string{
		"Authorization":   "Bearer " + buyerToken,
		"Idempotency-Key": env.newIdemKey(buyerID, "fund1"),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("fund deal #1 failed: status=%d body=%s", resp.StatusCode, string(body))
	}

	resp, body = env.doJSON(http.MethodPost, fmt.Sprintf("/api/v1/deals/%d/complete", deal1.ID), nil, map[string]string{
		"Authorization":   "Bearer " + buyerToken,
		"Idempotency-Key": env.newIdemKey(buyerID, "complete1"),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("complete deal #1 failed: status=%d body=%s", resp.StatusCode, string(body))
	}

	buyerWallet := env.getWallet(buyerToken)
	sellerWallet := env.getWallet(sellerToken)
	if buyerWallet.Balance != "379.50" || buyerWallet.FrozenBalance != "0.00" {
		t.Fatalf("buyer wallet after complete = %+v, want balance=379.50 frozen=0.00", buyerWallet)
	}
	if sellerWallet.Balance != "120.50" || sellerWallet.FrozenBalance != "0.00" {
		t.Fatalf("seller wallet after complete = %+v, want balance=120.50 frozen=0.00", sellerWallet)
	}

	// 3. Dispute flow: create deal #2 (75.00) -> fund -> dispute -> admin resolve (release_to_seller: false)
	resp, body = env.doJSON(http.MethodPost, "/api/v1/deals", map[string]any{
		"seller_id":   sellerID,
		"amount":      "75.00",
		"description": "Integration dispute refund deal",
	}, map[string]string{
		"Authorization":   "Bearer " + buyerToken,
		"Idempotency-Key": env.newIdemKey(buyerID, "create2"),
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create deal #2 failed: status=%d body=%s", resp.StatusCode, string(body))
	}
	var deal2 dealRespDTO
	if err := json.Unmarshal(body, &deal2); err != nil {
		t.Fatalf("unmarshal deal #2: %v", err)
	}
	env.trackDeal(deal2.ID)

	resp, body = env.doJSON(http.MethodPost, fmt.Sprintf("/api/v1/deals/%d/fund", deal2.ID), nil, map[string]string{
		"Authorization":   "Bearer " + buyerToken,
		"Idempotency-Key": env.newIdemKey(buyerID, "fund2"),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("fund deal #2 failed: status=%d body=%s", resp.StatusCode, string(body))
	}

	resp, body = env.doJSON(http.MethodPost, fmt.Sprintf("/api/v1/deals/%d/dispute", deal2.ID), nil, map[string]string{
		"Authorization":   "Bearer " + buyerToken,
		"Idempotency-Key": env.newIdemKey(buyerID, "dispute2"),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dispute deal #2 failed: status=%d body=%s", resp.StatusCode, string(body))
	}

	resp, body = env.doJSON(http.MethodPost, fmt.Sprintf("/api/v1/admin/deals/%d/resolve", deal2.ID), map[string]bool{
		"release_to_seller": false,
	}, map[string]string{
		"X-Admin-Key": env.adminKey,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resolve deal #2 failed: status=%d body=%s", resp.StatusCode, string(body))
	}
	var resolved dealRespDTO
	if err := json.Unmarshal(body, &resolved); err != nil {
		t.Fatalf("unmarshal resolved deal: %v", err)
	}
	if resolved.Status != "canceled" {
		t.Fatalf("resolved status = %q, want canceled", resolved.Status)
	}

	buyerWallet = env.getWallet(buyerToken)
	sellerWallet = env.getWallet(sellerToken)
	if buyerWallet.Balance != "379.50" || buyerWallet.FrozenBalance != "0.00" {
		t.Fatalf("buyer wallet after refund = %+v, want balance=379.50 frozen=0.00", buyerWallet)
	}
	if sellerWallet.Balance != "120.50" {
		t.Fatalf("seller wallet changed unexpectedly: %+v", sellerWallet)
	}
}

func TestIntegration_ConcurrentIdempotentDeposit(t *testing.T) {
	env := newTestEnv(t)

	userID, accessToken := env.registerUser("idem")
	sharedKey := env.newIdemKey(userID, "concurrent-dep")

	const goroutines = 10
	start := make(chan struct{})
	var wg sync.WaitGroup

	type result struct {
		status int
		replay string
		code   string
		body   string
		err    error
	}
	results := make([]result, goroutines)

	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start

			resp, body, err := env.doJSONErr(http.MethodPost, "/api/v1/wallets/deposit", map[string]string{
				"amount": "100.00",
			}, map[string]string{
				"Authorization":   "Bearer " + accessToken,
				"Idempotency-Key": sharedKey,
			})
			if err != nil {
				results[idx] = result{err: err}
				return
			}

			var errDTO errorRespDTO
			_ = json.Unmarshal(body, &errDTO)
			results[idx] = result{
				status: resp.StatusCode,
				replay: resp.Header.Get("X-Idempotency-Replay"),
				code:   errDTO.Error.Code,
				body:   string(body),
			}
		}(i)
	}

	close(start)
	wg.Wait()

	var freshOKCount, replayOKCount, inProgressCount int
	for i, res := range results {
		if res.err != nil {
			t.Fatalf("goroutine %d request error: %v", i, res.err)
		}
		switch res.status {
		case http.StatusOK:
			switch res.replay {
			case "":
				freshOKCount++
			case "true":
				replayOKCount++
			default:
				t.Errorf("goroutine %d: unexpected X-Idempotency-Replay=%q", i, res.replay)
			}
		case http.StatusConflict:
			if res.code != "IDEMPOTENCY_IN_PROGRESS" {
				t.Errorf("goroutine %d: unexpected 409 code %q (body=%s)", i, res.code, res.body)
			}
			inProgressCount++
		default:
			t.Errorf("goroutine %d: unexpected status %d (body=%s)", i, res.status, res.body)
		}
	}

	if freshOKCount != 1 {
		t.Fatalf("expected exactly 1 fresh 200 OK (without replay header), got fresh=%d replay=%d inProgress=%d", freshOKCount, replayOKCount, inProgressCount)
	}

	w := env.getWallet(accessToken)
	if w.Balance != "100.00" {
		t.Fatalf("final wallet balance = %q, want 100.00 (fresh=%d, replay=%d, inProgress=%d)", w.Balance, freshOKCount, replayOKCount, inProgressCount)
	}
}

func TestIntegration_ConcurrentWithdrawDoubleSpendProtection(t *testing.T) {
	env := newTestEnv(t)

	userID, accessToken := env.registerUser("racewd")

	// Seed balance with 100.00
	resp, body := env.doJSON(http.MethodPost, "/api/v1/wallets/deposit", map[string]string{
		"amount": "100.00",
	}, map[string]string{
		"Authorization":   "Bearer " + accessToken,
		"Idempotency-Key": env.newIdemKey(userID, "seed"),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("seed deposit failed: status=%d body=%s", resp.StatusCode, string(body))
	}

	const goroutines = 5
	keys := make([]string, goroutines)
	for i := 0; i < goroutines; i++ {
		keys[i] = env.newIdemKey(userID, fmt.Sprintf("wd-%d", i))
	}

	type result struct {
		status int
		code   string
		err    error
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]result, goroutines)

	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start

			resp, body, err := env.doJSONErr(http.MethodPost, "/api/v1/wallets/withdraw", map[string]string{
				"amount": "60.00",
			}, map[string]string{
				"Authorization":   "Bearer " + accessToken,
				"Idempotency-Key": keys[idx],
			})
			if err != nil {
				results[idx] = result{err: err}
				return
			}

			var code string
			if resp.StatusCode != http.StatusOK {
				var errDTO errorRespDTO
				_ = json.Unmarshal(body, &errDTO)
				code = errDTO.Error.Code
			}
			results[idx] = result{
				status: resp.StatusCode,
				code:   code,
			}
		}(i)
	}

	close(start)
	wg.Wait()

	var okCount, insufficientCount int
	for i, res := range results {
		if res.err != nil {
			t.Fatalf("goroutine %d request error: %v", i, res.err)
		}
		switch res.status {
		case http.StatusOK:
			okCount++
		case http.StatusUnprocessableEntity:
			if res.code != "INSUFFICIENT_FUNDS" {
				t.Errorf("goroutine %d: 422 code = %q, want INSUFFICIENT_FUNDS", i, res.code)
			}
			insufficientCount++
		default:
			t.Errorf("goroutine %d: unexpected status %d (code=%q)", i, res.status, res.code)
		}
	}

	if okCount != 1 || insufficientCount != goroutines-1 {
		t.Fatalf("expected 1 OK and %d INSUFFICIENT_FUNDS, got ok=%d insufficient=%d", goroutines-1, okCount, insufficientCount)
	}

	w := env.getWallet(accessToken)
	if w.Balance != "40.00" {
		t.Fatalf("final balance = %q, want 40.00", w.Balance)
	}
}
