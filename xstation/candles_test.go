package xstation

import "testing"

// rate builds an xRateInfos element the way encoding/json decodes it (numbers -> float64).
func rate(t int64, o, h, l, c, v float64, complete bool) map[string]any {
	return map[string]any{
		"assetClass": float64(1), "symbol": "GOLD", "quoteId": float64(5),
		"time": float64(t), "open": o, "high": h, "low": l, "close": c,
		"volume": v, "complete": complete,
	}
}

func chartResponse(rates ...map[string]any) response {
	infos := make([]any, len(rates))
	for i, r := range rates {
		infos[i] = r
	}
	return response{Response: []map[string]any{
		{"xcharthistory": map[string]any{"xRateInfos": infos}},
	}}
}

func TestCandlesFromResponseKeepsClosedSortedAscending(t *testing.T) {
	// Out of order, and one still-forming (complete:false) bar that must be dropped.
	res := chartResponse(
		rate(900000, 2400, 2401, 2399, 2400.5, 10, true),
		rate(1800000, 2402, 2403, 2401, 2402.5, 12, false), // forming -> dropped
		rate(0, 2398, 2399, 2397, 2398.5, 8, true),
	)
	candles := candlesFromResponse(res)
	if len(candles) != 2 {
		t.Fatalf("expected 2 closed candles, got %d", len(candles))
	}
	if candles[0].Time != 0 || candles[1].Time != 900000 {
		t.Fatalf("candles not sorted ascending: %d, %d", candles[0].Time, candles[1].Time)
	}
	if candles[1].Open != 2400 || candles[1].High != 2401 || candles[1].Close != 2400.5 {
		t.Fatalf("absolute OHLC mismatch: %+v", candles[1])
	}
}

func TestCandlesFromResponseMissingHistoryIsEmpty(t *testing.T) {
	if got := candlesFromResponse(response{Response: []map[string]any{{"other": 1}}}); len(got) != 0 {
		t.Fatalf("expected no candles, got %d", len(got))
	}
}

func TestCandlesFromResponseKeepsBarsWithoutCompleteFlag(t *testing.T) {
	r := rate(900000, 2400, 2401, 2399, 2400.5, 10, true)
	delete(r, "complete") // absent flag -> treat as closed (kept)
	if got := candlesFromResponse(chartResponse(r)); len(got) != 1 {
		t.Fatalf("expected 1 candle when complete flag absent, got %d", len(got))
	}
}

func TestPeriodIntervalMs(t *testing.T) {
	want := map[string]int64{"M15": 900000, "H1": 3600000, "H4": 14400000, "D1": 86400000}
	for period, ms := range want {
		if periodIntervalMs[period] != ms {
			t.Fatalf("period %s: want %d ms, got %d", period, ms, periodIntervalMs[period])
		}
	}
	if _, ok := periodIntervalMs["M5"]; ok {
		t.Fatal("M5 should not be a supported period")
	}
}
