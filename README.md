# P2P Escrow Service

Backend-сервис безопасных P2P-сделок (эскроу) на Go с гарантией консистентности денежных операций, защитой от double-spend, идемпотентностью, одноразовой ротацией refresh-токенов, структурированным логированием и Graceful Shutdown.

## Ключевые возможности

- **Безопасная финансовая арифметика:** все расчёты ведутся через `shopspring/decimal` (`NUMERIC(18, 2)` в PostgreSQL) с защитой от переполнения и DoS через гигантские экспоненты.
- **Защита от гонок и дедлоков:**
  - ACID-транзакции PostgreSQL + пессимистичная блокировка строк (`SELECT ... FOR UPDATE`);
  - детерминированный **Lock Ordering** (кошельки всегда блокируются по возрастанию `user_id`);
  - распределённые блокировки сделок в Redis (`SET NX PX` + Lua-скрипт безопасного освобождения по токену).
- **Идемпотентность финансовых запросов:** заголовок `Idempotency-Key` со скоупом `idem:{userID}:{key}` и проверкой SHA-256 хэша (`method + path + body`), replay завершённых ответов с `X-Idempotency-Replay: true` и защитой от повторного использования ключа с другим телом/URL (`422 IDEMPOTENCY_MISMATCH`).
- **Аутентификация и безопасность:** JWT (`HS256`), `bcrypt`, одноразовая ротация refresh-токенов через атомарный `GETDEL` в Redis, идемпотентный `Logout`, защита админ-арбитража через `X-Admin-Key` и `subtle.ConstantTimeCompare`.
- **Production-ready эксплуатация:** структурированные логи `log/slog` (`Text` в `local`, `JSON` в `dev`/`prod`), трассировка по `X-Request-ID`, таймауты `http.Server` и корректный Graceful Shutdown (`SIGINT` / `SIGTERM`).

## Стек технологий

- **Go 1.26** (`net/http`, `log/slog`, `crypto/subtle`)
- **HTTP-роутер:** `github.com/go-chi/chi/v5`
- **PostgreSQL 17:** `github.com/jackc/pgx/v5` (`pgxpool`), SQL-миграции (`golang-migrate`)
- **Redis 7:** `github.com/redis/go-redis/v9`
- **Деньги:** `github.com/shopspring/decimal`
- **Auth & Config:** `github.com/golang-jwt/jwt/v5`, `golang.org/x/crypto/bcrypt`, `cleanenv` + `godotenv`
- **Инфраструктура:** Docker Compose

## Архитектура (Clean Architecture)

```text
├── cmd/app/main.go                      # Composition Root, сигналы ОС и Graceful Shutdown
├── internal/
│   ├── config/                          # Загрузка конфигурации из .env / env
│   ├── entity/                          # Доменные модели и sentinel-ошибки
│   ├── usecase/                         # Бизнес-логика (Auth, Wallet, Deal) и consumer-интерфейсы
│   ├── repository/
│   │   ├── pgrepo/                      # PostgreSQL-репозитории и TxManager (pgx/v5)
│   │   └── redisrepo/                   # Distributed Locker, IdempotencyStore, RefreshTokenStore
│   ├── delivery/http/                   # HTTP-сервер, chi-роутер, middleware, DTO и хендлеры
│   └── integration/                     # Интеграционные и конкурентные тесты (//go:build integration)
├── migrations/                          # SQL-миграции схемы escrow
└── pkg/
    ├── authenticator/                   # Генерация и парсинг JWT (HS256 + jti)
    ├── hasher/                          # Хеширование паролей (bcrypt)
    ├── logger/                          # Конструктор log/slog по APP_ENV
    ├── postgres/                        # Инициализация пула pgxpool
    └── redis/                           # Инициализация клиента go-redis
```

Зависимости направлены строго внутрь: `delivery/http` и `repository` зависят от `usecase`/`entity`, а бизнес-логика взаимодействует с инфраструктурой только через узкие consumer-side интерфейсы.

## Конечный автомат сделки (Deal State Machine)

```text
                 buyer: fund
   [created] ───────────────────▶ [funded] ─────── buyer: complete ──────▶ [completed]
       │                            │  │                                        ▲
 buyer: cancel                seller:  │ buyer/seller:                          │
       │                      cancel   │ dispute                                │ admin: resolve
       ▼                            │  ▼                                        │ (release_to_seller=true)
   [canceled] ◀─────────────────────┘ [disputed] ───────────────────────────────┘
       ▲                                  │
       └──────────────────────────────────┘
        admin: resolve (release_to_seller=false)
```

| Переход | Кто выполняет | Эффект на кошельки |
| --- | --- | --- |
| `→ created` | `buyer` | Без изменения балансов |
| `created → funded` | `buyer` | `buyer.balance -= amount`, `buyer.frozen_balance += amount` |
| `funded → completed` | `buyer` | `buyer.frozen_balance -= amount`, `seller.balance += amount` |
| `created → canceled` | `buyer` | Без изменения балансов |
| `funded → canceled` | `seller` | `buyer.frozen_balance -= amount`, `buyer.balance += amount` |
| `funded → disputed` | `buyer` или `seller` | Средства остаются замороженными до решения арбитра |
| `disputed → completed` | `admin` (`release_to_seller: true`) | `buyer.frozen_balance -= amount`, `seller.balance += amount` |
| `disputed → canceled` | `admin` (`release_to_seller: false`) | `buyer.frozen_balance -= amount`, `buyer.balance += amount` |

## REST API

Все ответы приходят в формате JSON (кроме `204 No Content`). Заголовок `X-Request-ID` возвращается на каждый запрос (если передан валидный клиентский заголовок — он сохраняется).

### Служебные и публичные маршруты

| Метод и путь | Заголовки | Тело запроса (JSON) | Успешный ответ |
| --- | --- | --- | --- |
| `GET /health` | — | — | `200 OK` / `503 Service Unavailable` |
| `POST /api/v1/auth/register` | — | `{"username", "email", "password"}` | `201 Created` (`user`, `access_token`, `refresh_token`) |
| `POST /api/v1/auth/login` | — | `{"email", "password"}` | `200 OK` (`user`, `access_token`, `refresh_token`) |
| `POST /api/v1/auth/refresh` | — | `{"refresh_token"}` | `200 OK` (новая пара токенов, старый `jti` погашен) |
| `POST /api/v1/auth/logout` | — | `{"refresh_token"}` | `204 No Content` |

### Защищённые маршруты (`Authorization: Bearer <access_token>`)

| Метод и путь | Доп. заголовки | Тело запроса (JSON) | Успешный ответ |
| --- | --- | --- | --- |
| `GET /api/v1/wallets/me` | — | — | `200 OK` (`walletResponse`) |
| `POST /api/v1/wallets/deposit` | `Idempotency-Key` | `{"amount": "150.00"}` | `200 OK` (`walletResponse`) |
| `POST /api/v1/wallets/withdraw` | `Idempotency-Key` | `{"amount": "50.00"}` | `200 OK` (`walletResponse`) |
| `POST /api/v1/deals` | `Idempotency-Key` | `{"seller_id": 2, "amount": "100.00", "description": "..."}` | `201 Created` (`dealResponse`) |
| `GET /api/v1/deals` | — | — | `200 OK` (`{"deals": [...]}`) |
| `GET /api/v1/deals/{id}` | — | — | `200 OK` (`dealResponse`) |
| `POST /api/v1/deals/{id}/fund` | `Idempotency-Key` | — | `200 OK` (`dealResponse`) |
| `POST /api/v1/deals/{id}/complete` | `Idempotency-Key` | — | `200 OK` (`dealResponse`) |
| `POST /api/v1/deals/{id}/cancel` | `Idempotency-Key` | — | `200 OK` (`dealResponse`) |
| `POST /api/v1/deals/{id}/dispute` | `Idempotency-Key` | — | `200 OK` (`dealResponse`) |

### Админ-арбитраж (`X-Admin-Key: <ADMIN_API_KEY>`)

| Метод и путь | Тело запроса (JSON) | Успешный ответ |
| --- | --- | --- |
| `POST /api/v1/admin/deals/{id}/resolve` | `{"release_to_seller": true}` | `200 OK` (`dealResponse`) |

### Единый формат ошибок

```json
{
  "error": {
    "code": "INSUFFICIENT_FUNDS",
    "message": "insufficient funds"
  }
}
```

Основные HTTP-коды: `400` (`INVALID_JSON`, `INVALID_INPUT`, `INVALID_IDEMPOTENCY_KEY`, `SELF_DEAL`), `401` (`UNAUTHORIZED`, `TOKEN_EXPIRED`, `INVALID_CREDENTIALS`), `403` (`ACCESS_DENIED`), `404` (`NOT_FOUND`), `405` (`METHOD_NOT_ALLOWED`), `408` (`REQUEST_TIMEOUT`), `409` (`USER_ALREADY_EXISTS`, `INVALID_DEAL_STATUS`, `RESOURCE_LOCKED`, `IDEMPOTENCY_IN_PROGRESS`), `413` (`BODY_TOO_LARGE`), `422` (`INSUFFICIENT_FUNDS`, `IDEMPOTENCY_MISMATCH`), `500` (`INTERNAL_ERROR`).

## Локальный запуск

1. **Скопируйте `.env.example` в `.env` и заполните секреты:**

   ```bash
   cp .env.example .env
   ```

   Сгенерировать случайные ключи для `JWT_KEY` и `ADMIN_API_KEY`:

   ```bash
   openssl rand -hex 32
   ```

2. **Поднимите PostgreSQL и Redis в Docker:**

   ```bash
   make compose-up
   ```

3. **Примените миграции БД:**

   ```bash
   make migrate-up
   ```

4. **Запустите сервис:**

   ```bash
   make run
   ```

   Для запуска в продакшн-формате логов (JSON, уровень `INFO`):

   ```bash
   APP_ENV=prod make run
   ```

## Тестирование и проверки

- **Статический анализ (`go vet`):**

  ```bash
  make vet
  ```

- **Unit-тесты с детектором гонок (`-race`, не требуют Docker):**

  ```bash
  make test
  ```

- **Интеграционные и конкурентные тесты против реальных PostgreSQL и Redis:**

  ```bash
  make test-integration
  ```

- **Сборка бинарника (`bin/escrow-service`):**

  ```bash
  make build
  ```
