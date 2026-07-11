package config

import (
	"fmt"
	"os"
	"strconv"

	"github.com/joho/godotenv"
)

type DotEnvCfg struct{ Filename string }

func (loader DotEnvCfg) Load() (AppConfig, error) {
	var cfg AppConfig
	if err := godotenv.Load(loader.Filename); err != nil {
		return cfg, fmt.Errorf("load dotenv file %q: %w", loader.Filename, err)
	}

	cfg.Database.Host = required("PSQL_HOST")
	cfg.Database.Port = required("PSQL_PORT")
	cfg.Database.User = required("PSQL_USER")
	cfg.Database.Password = required("PSQL_PASSWORD")
	cfg.Database.Database = required("PSQL_DATABASE")
	cfg.Database.SSLMode = defaultString(os.Getenv("PSQL_SSLMODE"), "disable")
	for key, value := range map[string]string{
		"PSQL_HOST": cfg.Database.Host, "PSQL_PORT": cfg.Database.Port,
		"PSQL_USER": cfg.Database.User, "PSQL_PASSWORD": cfg.Database.Password,
		"PSQL_DATABASE": cfg.Database.Database,
	} {
		if value == "" {
			return cfg, fmt.Errorf("%s is required", key)
		}
	}

	var err error
	cfg.Database.Connection.MaxAttempts, err = intValue("DB_CONNECTION_MAX_ATTEMPTS", 10)
	if err != nil {
		return cfg, err
	}
	cfg.Database.Connection.NextTrySec, err = intValue("DB_CONNECTION_NEXT_TRY_TIME_SEC", 2)
	if err != nil {
		return cfg, err
	}

	cfg.XStation.WebSocketURL = defaultString(os.Getenv("XSTATION_WEBSOCKET_URL"), "wss://api5demoa.x-station.eu/v1/xstation")
	cfg.XStation.AccountNumber = defaultString(os.Getenv("XTB_ACCOUNT_NUMBER"), os.Getenv("USER_ID"))
	cfg.XStation.TGT, err = ReadTGT()
	if err != nil {
		return cfg, fmt.Errorf("read browser ticket: %w", err)
	}
	cfg.XStation.TradingEnabled, err = strconv.ParseBool(defaultString(os.Getenv("TRADING_ENABLED"), "false"))
	if err != nil {
		return cfg, fmt.Errorf("parse TRADING_ENABLED: %w", err)
	}
	if cfg.XStation.AccountNumber == "" {
		return cfg, fmt.Errorf("XTB_ACCOUNT_NUMBER is required")
	}

	cfg.Trading.Volume, err = floatValue("TRADING_VOLUME", os.Getenv("VOLUME_TO_BUY_SELL"), 0.01)
	if err != nil {
		return cfg, err
	}
	cfg.HTTP.Address = defaultString(os.Getenv("HTTP_ADDRESS"), "127.0.0.1:4000")
	return cfg, nil
}

func required(key string) string { return os.Getenv(key) }

func intValue(key string, fallback int) (int, error) {
	value := os.Getenv(key)
	if value == "" {
		return fallback, nil
	}
	result, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", key, err)
	}
	return result, nil
}

func floatValue(key, legacy string, fallback float64) (float64, error) {
	value := defaultString(os.Getenv(key), legacy)
	if value == "" {
		return fallback, nil
	}
	result, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", key, err)
	}
	return result, nil
}

func defaultString(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
