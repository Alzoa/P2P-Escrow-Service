package config

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/ilyakaznacheev/cleanenv"
	"github.com/joho/godotenv"
)

type Config struct {
	App      AppConfig
	HTTP     HTTPConfig
	Postgres PostgresConfig
	JWT      JWTConfig
	Redis    RedisConfig
	Admin    AdminConfig
}

type AppConfig struct {
	Env string `env:"APP_ENV" env-default:"local"`
}

type HTTPConfig struct {
	Port            string        `env:"HTTP_PORT" env-default:":8080"`
	Timeout         time.Duration `env:"HTTP_TIMEOUT" env-default:"10s"`
	IdleTimeout     time.Duration `env:"HTTP_IDLE_TIMEOUT" env-default:"60s"`
	ShutdownTimeout time.Duration `env:"HTTP_SHUTDOWN_TIMEOUT" env-default:"15s"`
}

type PostgresConfig struct {
	URL         string `env:"DB_URL" env-required:"true"`
	MaxPoolSize int32  `env:"PG_MAX_POOL_SIZE" env-default:"10"`
}

type JWTConfig struct {
	JWTKey     string        `env:"JWT_KEY" env-required:"true"`
	AccessTTL  time.Duration `env:"ACCESS_TTL" env-default:"15m"`
	RefreshTTL time.Duration `env:"REFRESH_TTL" env-default:"720h"`
}

type RedisConfig struct {
	Host         string        `env:"REDIS_HOST" env-required:"true"`
	Port         string        `env:"REDIS_PORT" env-default:"6379"`
	Password     string        `env:"REDIS_PASSWORD" env-required:"true"`
	DB           int           `env:"REDIS_DB" env-default:"0"`
	MaxPoolSize  int           `env:"REDIS_POOL_SIZE" env-default:"10"`
	DialTimeout  time.Duration `env:"REDIS_DIAL_TIMEOUT" env-default:"5s"`
	ReadTimeout  time.Duration `env:"REDIS_READ_TIMEOUT" env-default:"3s"`
	WriteTimeout time.Duration `env:"REDIS_WRITE_TIMEOUT" env-default:"3s"`
}

type AdminConfig struct {
	APIKey string `env:"ADMIN_API_KEY" env-required:"true"`
}

func Load() (*Config, error) {
	var cfg Config
	if _, err := os.Stat(".env"); err == nil {
		if err := godotenv.Load(".env"); err != nil {
			return nil, fmt.Errorf("read .env file: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("stat .env file: %w", err)
	}

	if err := cleanenv.ReadEnv(&cfg); err != nil {
		return nil, fmt.Errorf("read environment variables: %w", err)
	}

	return &cfg, nil
}
