package xstation

import "time"

const DemoURL = "wss://api5demoa.x-station.eu/v1/xstation"

type Config struct {
	URL               string
	AccountNumber     string
	TGT               string
	TradingEnabled    bool
	RequestTimeout    time.Duration
	KeepAliveInterval time.Duration // heartbeat spacing to keep the CoreAPI session alive
}

type Account struct {
	Number   string `json:"number"`
	Currency string `json:"currency"`
}

type Balance struct {
	Balance    float64 `json:"balance"`
	Equity     float64 `json:"equity"`
	FreeMargin float64 `json:"free_margin"`
	Currency   string  `json:"currency"`
	Account    string  `json:"account"`
}

type Position struct {
	Symbol       string  `json:"symbol"`
	InstrumentID int64   `json:"instrument_id"`
	Volume       float64 `json:"volume"`
	OpenPrice    float64 `json:"open_price"`
	StopLoss     float64 `json:"stop_loss,omitempty"`
	TakeProfit   float64 `json:"take_profit,omitempty"`
	Side         Side    `json:"side"`
	ExternalID   string  `json:"external_id,omitempty"`
}

type Instrument struct {
	Symbol       string  `json:"symbol"`
	Description  string  `json:"description"`
	SymbolKey    string  `json:"symbol_key"`
	InstrumentID int64   `json:"instrument_id"`
	QuoteID      int64   `json:"quote_id"`
	AssetClass   string  `json:"asset_class"`
	GroupID      string  `json:"group_id"`
	Precision    int     `json:"precision"`
	Tradeable    bool    `json:"tradeable"`
	SessionType  int     `json:"session_type"`
	MinVolume    float64 `json:"min_volume,omitempty"`
	VolumeStep   float64 `json:"volume_step,omitempty"`
}

type Quote struct {
	Symbol string  `json:"symbol"`
	Bid    float64 `json:"bid"`
	Ask    float64 `json:"ask"`
	Time   int64   `json:"time,omitempty"`
}

// Candle is one CLOSED OHLCV bar. Time is the bar OPEN time in Unix ms (UTC), matching
// the CoreAPI xRateInfos `time`. Field tags use the compact shape trading_brain expects.
type Candle struct {
	Time   int64   `json:"t"`
	Open   float64 `json:"o"`
	High   float64 `json:"h"`
	Low    float64 `json:"l"`
	Close  float64 `json:"c"`
	Volume float64 `json:"v"`
}

// CandleSeries is the /candles response: closed bars, oldest-first, for one (symbol, period).
type CandleSeries struct {
	Symbol     string   `json:"symbol"`
	Period     string   `json:"period"`
	IntervalMs int64    `json:"interval_ms"`
	Candles    []Candle `json:"candles"`
}

type Side string

const (
	Buy  Side = "buy"
	Sell Side = "sell"
)

type MarketOrder struct {
	Symbol     string
	Volume     float64
	Side       Side
	StopLoss   *float64
	TakeProfit *float64
}

type TradeResult struct {
	Accepted   bool    `json:"accepted"`
	ExternalID string  `json:"external_id,omitempty"`
	Symbol     string  `json:"symbol"`
	Side       Side    `json:"side"`
	Volume     float64 `json:"volume"`
}
