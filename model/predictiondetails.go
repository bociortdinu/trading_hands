package model

import (
	"errors"
	"fmt"
	"github.com/bociortdinu/trading_hands/xstation"
	"math"
)

type PredictionDetails struct {
	Symbol         string  `json:"symbol"`
	PredictionDate string  `json:"prediction_date"`
	Allocation     float64 `json:"allocation"`
	PredsProba     float64 `json:"preds_proba"`
	StopLoss       float64 `json:"stop_loss"`
	TakeProfit     float64 `json:"take_profit"`
	ModelSetup     struct {
		ForecastHorizon int    `json:"forecast_horizon"`
		TargetChange    int    `json:"target_change"`
		ModelType       string `json:"model_type"`
	} `json:"model_setup"`
	RunTimestamp      string `json:"runtimestamp"`
	SlTpLogic         string `json:"sl_tp_logic"`
	Interval          string `json:"interval"`
	IdModelProperties string `json:"id_model_properties"`
}

const (
	Buy      = "Buy"
	Sell     = "Sell"
	NoAction = "NoAction"
)

var ErrNoAction = errors.New("prepare TradeTransInfo: no action")

func (pd PredictionDetails) PrepareMarketOrder(quote xstation.Quote, volume float64) (xstation.MarketOrder, error) {
	if volume <= 0 {
		return xstation.MarketOrder{}, errors.New("prepare market order: volume must be positive")
	}
	switch pd.ModelSetup.ModelType {
	case Buy:
		if pd.TakeProfit < 0 {
			return xstation.MarketOrder{}, errors.New("prepare market order: buy take-profit must be non-negative")
		}
		return pd.prepareBuyOrder(quote, volume)
	case Sell:
		if pd.TakeProfit >= 0 {
			return xstation.MarketOrder{}, errors.New("prepare market order: sell take-profit must be negative")
		}
		return pd.prepareSellOrder(quote, volume)
	case NoAction:
		return xstation.MarketOrder{}, ErrNoAction
	}
	return xstation.MarketOrder{}, fmt.Errorf("prepare market order: unknown model type %q", pd.ModelSetup.ModelType)
}

func (pd PredictionDetails) prepareBuyOrder(quote xstation.Quote, volume float64) (xstation.MarketOrder, error) {
	if pd.PredsProba < 0.5 {
		return xstation.MarketOrder{}, fmt.Errorf("prepare market order: prediction probability too low: %v", pd.PredsProba)
	}
	tp := roundPrice(quote.Ask + quote.Ask*math.Abs(pd.TakeProfit/100))
	sl := roundPrice(quote.Ask - quote.Ask*pd.StopLoss/100)
	return xstation.MarketOrder{Symbol: quote.Symbol, Volume: volume, Side: xstation.Buy, StopLoss: &sl, TakeProfit: &tp}, nil
}

func (pd PredictionDetails) prepareSellOrder(quote xstation.Quote, volume float64) (xstation.MarketOrder, error) {
	if pd.PredsProba < 0.5 {
		return xstation.MarketOrder{}, fmt.Errorf("prepare market order: prediction probability too low: %v", pd.PredsProba)
	}
	tp := roundPrice(quote.Bid - quote.Bid*math.Abs(pd.TakeProfit)/100)
	sl := roundPrice(quote.Bid + quote.Bid*pd.StopLoss/100)
	return xstation.MarketOrder{Symbol: quote.Symbol, Volume: volume, Side: xstation.Sell, StopLoss: &sl, TakeProfit: &tp}, nil
}

func roundPrice(value float64) float64 { return math.Round(value*100) / 100 }
