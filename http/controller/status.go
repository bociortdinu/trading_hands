package controller

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/bociortdinu/trading_hands/http/helper"
	"github.com/bociortdinu/trading_hands/xstation"
	"github.com/go-chi/chi/v5"
)

type ReadClient interface {
	Account() xstation.Account
	Alive() bool
	GetBalance(context.Context) (xstation.Balance, error)
	GetPositions(context.Context) ([]xstation.Position, error)
	GetQuote(context.Context, string) (xstation.Quote, error)
	GetCandles(context.Context, string, string, int) (xstation.CandleSeries, error)
	SearchInstruments(context.Context, string) ([]xstation.Instrument, error)
}

// defaultCandleCount is used when ?count is absent or invalid (>= MIN_BARS on the brain).
const defaultCandleCount = 250

// Candles returns closed OHLCV bars for GET /candles/{symbol}/{period}?count=N.
func (c AccountController) Candles(w http.ResponseWriter, r *http.Request) {
	rh := helper.Response{Logger: c.Logger, Writer: w}
	count := defaultCandleCount
	if q := r.URL.Query().Get("count"); q != "" {
		if n, err := strconv.Atoi(q); err == nil && n > 0 {
			count = n
		}
	}
	value, err := c.Client.GetCandles(r.Context(), chi.URLParam(r, "symbol"), chi.URLParam(r, "period"), count)
	if err != nil {
		rh.WriteAndLogError(r.Context(), http.StatusServiceUnavailable, "Candles unavailable (market may be closed)", err)
		return
	}
	rh.WriteJSON(r.Context(), http.StatusOK, value)
}

func (c AccountController) Instruments(w http.ResponseWriter, r *http.Request) {
	rh := helper.Response{Logger: c.Logger, Writer: w}
	value, err := c.Client.SearchInstruments(r.Context(), chi.URLParam(r, "query"))
	if err != nil {
		rh.WriteAndLogError(r.Context(), http.StatusBadGateway, "Instrument search failed", err)
		return
	}
	rh.WriteJSON(r.Context(), http.StatusOK, value)
}

type AccountController struct {
	Client         ReadClient
	Logger         *slog.Logger
	TradingEnabled bool
	// TradingVolume is the lot size EVERY order uses. It is published because the caller cannot
	// influence it — PurchaseHandler ignores the request's `allocation` and uses this — so a
	// client that wants a position-size ceiling has to be able to read the real value.
	TradingVolume  float64
}

func (c AccountController) Status(w http.ResponseWriter, r *http.Request) {
	// `connected` reflects the ACTUAL CoreAPI session liveness (not a constant), so /status
	// is a real healthcheck: it flips to false when the WebSocket session drops.
	alive := c.Client.Alive()
	status := http.StatusOK
	if !alive {
		status = http.StatusServiceUnavailable
	}
	helper.Response{Logger: c.Logger, Writer: w}.WriteJSON(r.Context(), status, map[string]any{
		"connected": alive, "account": c.Client.Account().Number, "environment": "demo",
		"trading_enabled": c.TradingEnabled, "trading_volume": c.TradingVolume,
	})
}

func (c AccountController) Balance(w http.ResponseWriter, r *http.Request) {
	rh := helper.Response{Logger: c.Logger, Writer: w}
	value, err := c.Client.GetBalance(r.Context())
	if err != nil {
		rh.WriteAndLogError(r.Context(), http.StatusBadGateway, "Balance request failed", err)
		return
	}
	rh.WriteJSON(r.Context(), http.StatusOK, value)
}

func (c AccountController) Positions(w http.ResponseWriter, r *http.Request) {
	rh := helper.Response{Logger: c.Logger, Writer: w}
	value, err := c.Client.GetPositions(r.Context())
	if err != nil {
		rh.WriteAndLogError(r.Context(), http.StatusBadGateway, "Positions request failed", err)
		return
	}
	rh.WriteJSON(r.Context(), http.StatusOK, value)
}

func (c AccountController) Quote(w http.ResponseWriter, r *http.Request) {
	rh := helper.Response{Logger: c.Logger, Writer: w}
	value, err := c.Client.GetQuote(r.Context(), chi.URLParam(r, "symbol"))
	if err != nil {
		rh.WriteAndLogError(r.Context(), http.StatusServiceUnavailable, "Quote unavailable (market may be closed)", err)
		return
	}
	rh.WriteJSON(r.Context(), http.StatusOK, value)
}
