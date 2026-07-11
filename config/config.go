package config

import "github.com/bociortdinu/trading_hands/infrastructure/database"

type AppConfig struct {
	Database struct {
		database.PostgresConfig
		Connection struct {
			MaxAttempts int
			NextTrySec  int
		}
	}

	XStation struct {
		WebSocketURL   string
		AccountNumber  string
		TGT            string
		TradingEnabled bool
	}

	Trading struct {
		Volume float64
	}

	HTTP struct {
		Address string
	}
}

type Loader interface {
	Load() (AppConfig, error)
}

func MustLoad(loader Loader) AppConfig {
	cfg, err := loader.Load()
	if err != nil {
		panic(err)
	}
	return cfg
}
