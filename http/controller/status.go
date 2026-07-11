package controller

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/bociortdinu/trading_hands/http/helper"
	"github.com/bociortdinu/trading_hands/xstation"
	"github.com/go-chi/chi/v5"
)

type ReadClient interface {
	Account() xstation.Account
	GetBalance(context.Context) (xstation.Balance, error)
	GetPositions(context.Context) ([]xstation.Position, error)
	GetQuote(context.Context, string) (xstation.Quote, error)
	SearchInstruments(context.Context, string) ([]xstation.Instrument, error)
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
	Client ReadClient
	Logger *slog.Logger
}

func (c AccountController) Status(w http.ResponseWriter, r *http.Request) {
	helper.Response{Logger: c.Logger, Writer: w}.WriteJSON(r.Context(), http.StatusOK, map[string]any{
		"connected": true, "account": c.Client.Account().Number, "environment": "demo",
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
