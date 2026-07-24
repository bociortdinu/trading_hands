package controller

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bociortdinu/trading_hands/xstation"
)

type statusReadClient struct {
	alive bool
}

func (c statusReadClient) Account() xstation.Account { return xstation.Account{Number: "demo-1"} }
func (c statusReadClient) Alive() bool               { return c.alive }
func (statusReadClient) GetBalance(context.Context) (xstation.Balance, error) {
	return xstation.Balance{}, errors.New("unused")
}
func (statusReadClient) GetPositions(context.Context) ([]xstation.Position, error) {
	return nil, errors.New("unused")
}
func (statusReadClient) GetQuote(context.Context, string) (xstation.Quote, error) {
	return xstation.Quote{}, errors.New("unused")
}
func (statusReadClient) GetCandles(context.Context, string, string, int) (xstation.CandleSeries, error) {
	return xstation.CandleSeries{}, errors.New("unused")
}
func (statusReadClient) SearchInstruments(context.Context, string) ([]xstation.Instrument, error) {
	return nil, errors.New("unused")
}

func TestStatusExposesTradingSafetyFlag(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "disabled", true: "enabled"}[enabled], func(t *testing.T) {
			recorder := httptest.NewRecorder()
			controller := AccountController{
				Client: statusReadClient{alive: true}, TradingEnabled: enabled,
			}
			controller.Status(recorder, httptest.NewRequest(http.MethodGet, "/status", nil))

			if recorder.Code != http.StatusOK {
				t.Fatalf("status code = %d, want 200", recorder.Code)
			}
			var payload map[string]any
			if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
				t.Fatal(err)
			}
			if got, ok := payload["trading_enabled"].(bool); !ok || got != enabled {
				t.Fatalf("trading_enabled = %#v, want %v", payload["trading_enabled"], enabled)
			}
		})
	}
}

func TestStatusDisconnectedIsServiceUnavailable(t *testing.T) {
	recorder := httptest.NewRecorder()
	AccountController{Client: statusReadClient{alive: false}}.Status(
		recorder, httptest.NewRequest(http.MethodGet, "/status", nil),
	)
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status code = %d, want 503", recorder.Code)
	}
}
