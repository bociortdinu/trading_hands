package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/bociortdinu/trading_hands/config"
	"github.com/bociortdinu/trading_hands/http/helper"
	"github.com/bociortdinu/trading_hands/http/middleware"
	"github.com/bociortdinu/trading_hands/logging"
	"github.com/bociortdinu/trading_hands/model"
	"github.com/bociortdinu/trading_hands/xstation"
	"github.com/go-chi/chi/v5"
)

type TradingClient interface {
	GetQuote(context.Context, string) (xstation.Quote, error)
	PlaceMarketOrder(context.Context, xstation.MarketOrder) (xstation.TradeResult, error)
	ClosePosition(context.Context, string) (xstation.TradeResult, error)
}

type Purchase struct {
	Cfg         config.AppConfig
	Client      TradingClient
	Logger      *slog.Logger
	Predictions model.PredictionService
	Orders      model.OrderService
	Users       model.UserService
}

func (p *Purchase) PurchaseHandler(w http.ResponseWriter, r *http.Request) {
	rh := helper.Response{Logger: p.Logger, Writer: w}
	var prediction model.PredictionDetails
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&prediction); err != nil {
		rh.WriteAndLogError(r.Context(), http.StatusBadRequest, "Invalid prediction", err)
		return
	}
	result, noAction, err := p.processPrediction(r.Context(), prediction)
	if err != nil {
		status := http.StatusBadGateway
		if strings.Contains(err.Error(), "trading is disabled") {
			status = http.StatusServiceUnavailable
		}
		rh.WriteAndLogError(r.Context(), status, "Prediction processing failed", err)
		return
	}
	if noAction {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	rh.WriteJSON(r.Context(), http.StatusCreated, result)
}

func (p *Purchase) CloseHandler(w http.ResponseWriter, r *http.Request) {
	rh := helper.Response{Logger: p.Logger, Writer: w}
	positionID := chi.URLParam(r, "id")
	result, err := p.Client.ClosePosition(r.Context(), positionID)
	if err != nil {
		status := http.StatusBadGateway
		switch {
		case strings.Contains(err.Error(), "trading is disabled"):
			status = http.StatusServiceUnavailable
		case strings.Contains(err.Error(), "no open position"):
			status = http.StatusNotFound
		}
		rh.WriteAndLogError(r.Context(), status, "Close failed", err)
		return
	}
	rh.WriteJSON(r.Context(), http.StatusOK, result)
}

func (p *Purchase) processPrediction(ctx context.Context, details model.PredictionDetails) (xstation.TradeResult, bool, error) {
	traceID := middleware.GetTraceID(ctx)
	ctx = logging.AppendAttrsCtx(ctx, logging.TraceIDAttr(traceID), logging.SymbolAttr(details.Symbol))
	if details.ModelSetup.ModelType == model.NoAction {
		return xstation.TradeResult{}, true, nil
	}
	if !p.Cfg.XStation.TradingEnabled {
		return xstation.TradeResult{}, false, errors.New("trading is disabled")
	}
	accountNumber, err := strconv.Atoi(p.Cfg.XStation.AccountNumber)
	if err != nil {
		return xstation.TradeResult{}, false, errors.New("configured account number is invalid")
	}
	user, err := p.Users.SelectUserByUsername(accountNumber)
	if err != nil {
		return xstation.TradeResult{}, false, fmt.Errorf("user lookup: %w", err)
	}
	quote, err := p.Client.GetQuote(ctx, details.Symbol)
	if err != nil {
		return xstation.TradeResult{}, false, fmt.Errorf("get exact quote: %w", err)
	}
	orderRequest, err := details.PrepareMarketOrder(quote, p.Cfg.Trading.Volume)
	if errors.Is(err, model.ErrNoAction) {
		return xstation.TradeResult{}, true, nil
	}
	if err != nil {
		return xstation.TradeResult{}, false, err
	}

	predictionID, err := p.Predictions.Insert(model.Prediction{UserID: user.ID, PredictionDetails: details})
	if err != nil {
		return xstation.TradeResult{}, false, fmt.Errorf("insert prediction: %w", err)
	}
	trade, err := p.Client.PlaceMarketOrder(ctx, orderRequest)
	if err != nil {
		return xstation.TradeResult{}, false, fmt.Errorf("place demo market order: %w", err)
	}
	status := "ACCEPTED"
	if !trade.Accepted {
		status = "REJECTED"
	}
	_, err = p.Orders.Insert(model.Order{
		ExternalID: trade.ExternalID, UserID: user.ID, PredictionID: predictionID,
		Symbol: trade.Symbol, Side: string(trade.Side), Volume: trade.Volume,
		StopLoss: orderRequest.StopLoss, TakeProfit: orderRequest.TakeProfit, RequestStatus: status,
	})
	if err != nil {
		return trade, false, fmt.Errorf("persist order: %w", err)
	}
	return trade, false, nil
}
