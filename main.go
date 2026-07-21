package main

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/bociortdinu/trading_hands/config"
	"github.com/bociortdinu/trading_hands/http/controller"
	"github.com/bociortdinu/trading_hands/http/middleware"
	"github.com/bociortdinu/trading_hands/infrastructure/database"
	"github.com/bociortdinu/trading_hands/infrastructure/database/migration"
	"github.com/bociortdinu/trading_hands/logging"
	"github.com/bociortdinu/trading_hands/model"
	"github.com/bociortdinu/trading_hands/xstation"
	"github.com/go-chi/chi/v5"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

func main() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := loadConfig()
	logger := initLogger()

	listenForShutdownSignal(logger, cancel)

	db, err := initDatabase(ctx, cfg, logger)
	if err != nil {
		logger.Error("Failed to initialize database", logging.ErrorAttr(err))
		os.Exit(1)
	}
	defer func() {
		if dbErr := db.Close(); dbErr != nil {
			logger.Error("Failed to close database", logging.ErrorAttr(dbErr))
		}
	}()

	err = runMigrations(db, logger)
	if err != nil {
		logger.Error("Failed to run database migrations", logging.ErrorAttr(err))
		os.Exit(1)
	}

	userService := model.UserService{
		Logger: logger,
		DB:     db,
	}
	if err = initTestUser(cfg, logger, userService); err != nil {
		logger.Error("Failed to initialize user", logging.ErrorAttr(err))
		os.Exit(1)
	}

	xstationClient, err := xstation.NewClient(xstation.Config{
		URL: cfg.XStation.WebSocketURL, AccountNumber: cfg.XStation.AccountNumber,
		TGT: cfg.XStation.TGT, TradingEnabled: cfg.XStation.TradingEnabled,
	})
	if err != nil {
		logger.Error("Invalid xStation configuration", logging.ErrorAttr(err))
		os.Exit(1)
	}
	if err = xstationClient.Connect(ctx); err != nil {
		logger.Error("Failed to connect to xStation demo CoreAPI", logging.ErrorAttr(err))
		os.Exit(1)
	}
	defer xstationClient.Close()
	logger.Info("Connected to xStation demo CoreAPI", slog.Bool("tradingEnabled", cfg.XStation.TradingEnabled))

	purchaseC := controller.Purchase{
		Cfg:         cfg,
		Client:      xstationClient,
		Logger:      logger,
		Predictions: model.PredictionService{DB: db},
		Orders:      model.OrderService{DB: db},
		Users:       userService,
	}
	accountC := controller.AccountController{
		Client: xstationClient, Logger: logger, TradingEnabled: cfg.XStation.TradingEnabled,
		TradingVolume: cfg.Trading.Volume,
	}
	router := setupHTTPRouter(logger, purchaseC, accountC)
	srv := runHTTPServer(cfg.HTTP.Address, router, logger, cancel)

	<-ctx.Done()
	err = gracefulShutdown(logger, srv)
	if err != nil {
		logger.Error("Failed to shutdown server", logging.ErrorAttr(err))
		os.Exit(1)
	}
}

func loadConfig() config.AppConfig {
	loader := config.DotEnvCfg{Filename: "config/.env"}
	cfg := config.MustLoad(loader)
	return cfg
}

func initLogger() *slog.Logger {
	handlerOptions := &slog.HandlerOptions{
		AddSource: true,
	}
	logger := slog.New(logging.LogHandler{
		Handler: slog.NewJSONHandler(os.Stdout, handlerOptions),
	})
	return logger
}

func listenForShutdownSignal(logger *slog.Logger, cancel context.CancelFunc) {
	go func() {
		quit := make(chan os.Signal, 1)
		signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
		sig := <-quit
		logger.Error("Received shutdown signal", slog.String("signal", sig.String()))
		cancel()
	}()
}

func initDatabase(ctx context.Context, cfg config.AppConfig, logger *slog.Logger) (*sql.DB, error) {
	db := database.MustOpen(database.OpenPool(ctx, cfg.Database.PostgresConfig))
	err := database.Connect(db, cfg.Database.Connection.MaxAttempts, time.Duration(cfg.Database.Connection.NextTrySec))
	if err != nil {
		return nil, fmt.Errorf("database connection: %w", err)
	}

	logger.Info("Connected to database", logging.URLAttr(fmt.Sprintf("%s:%s", cfg.Database.Host, cfg.Database.Port)))
	return db, nil
}

func runMigrations(db *sql.DB, logger *slog.Logger) error {
	filenames, err := migration.Up(db)
	if err != nil {
		return err
	}
	logger.Info("Loaded migrations", slog.Any("migrations", filenames))
	return nil
}

func initTestUser(cfg config.AppConfig, logger *slog.Logger, userService model.UserService) error {
	userID, err := strconv.Atoi(cfg.XStation.AccountNumber)
	if err != nil {
		return fmt.Errorf("invalid XTB user ID: %w", err)
	}
	if err = userService.Insert(userID); err != nil {
		return fmt.Errorf("insert user: %w", err)
	}
	logger.Info("Initialized demo account")
	return nil
}

func setupHTTPRouter(logger *slog.Logger, purchaseC controller.Purchase, accountC controller.AccountController) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.TraceIDMiddleware(logger))
	r.Get("/status", accountC.Status)
	r.Get("/balance", accountC.Balance)
	r.Get("/positions", accountC.Positions)
	r.Get("/quote/{symbol}", accountC.Quote)
	r.Get("/candles/{symbol}/{period}", accountC.Candles)
	r.Get("/instruments/{query}", accountC.Instruments)
	r.Post("/purchase", purchaseC.PurchaseHandler)
	r.Post("/close/{id}", purchaseC.CloseHandler)
	return r
}

func runHTTPServer(address string, r http.Handler, logger *slog.Logger, cancel context.CancelFunc) *http.Server {
	srv := &http.Server{
		Addr:              address,
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	logger.Info("Starting HTTP server", slog.String("address", address))
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("HTTP server error", logging.ErrorAttr(err))
			cancel()
		}
	}()
	return srv
}

func gracefulShutdown(logger *slog.Logger, srv *http.Server) error {
	logger.Info("Shutting down server...")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	return nil
}
