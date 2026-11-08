package config

import (
	"log"
	"os"
	"time"

	"github.com/ilyakaznacheev/cleanenv"
)

type Config struct {
	App      AppConfig
	HTTP     HTTPConfig
	Postgres PostgresConfig
}

type AppConfig struct {
	Env string `env:"APP_ENV" env-default:"local"`
}

type HTTPConfig struct {
	Port        string        `env:"HTTP_PORT" env-default:":8080"`
	Timeout     time.Duration `env:"HTTP_TIMEOUT" env-default:"4s"`
	IdleTimeout time.Duration `env:"HTTP_IDLE_TIMEOUT" env-default:"60s"`
}

type PostgresConfig struct {
	URL         string `env:"DB_URL" env-required:"true"`
	MaxPoolSize int    `env:"PG_MAX_POOL_SIZE" env-default:"10"`
}

func MustLoad() *Config {
	var cfg Config
	if _, err := os.Stat(".env"); err == nil {
		if err := cleanenv.ReadConfig(".env", &cfg); err != nil {
			log.Fatalf("cannot read .env file: %s", err)
		}
	} else {
		if err := cleanenv.ReadEnv(&cfg); err != nil {
			log.Fatalf("cannot read environment variables: %s", err)
		}
	}
	return &cfg
}
