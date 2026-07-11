package xstation

import (
	"context"
	"testing"
)

func TestNewClientRejectsNonDemoEndpoint(t *testing.T) {
	_, err := NewClient(Config{URL: "wss://example.com/ws", AccountNumber: "123", TGT: "TGT-test"})
	if err == nil {
		t.Fatal("expected non-demo endpoint to be rejected")
	}
}

func TestParseLoginRequiresConfiguredAccount(t *testing.T) {
	client, err := NewClient(Config{AccountNumber: "123", TGT: "TGT-test"})
	if err != nil {
		t.Fatal(err)
	}
	valid := response{Response: []map[string]any{{"xloginresult": map[string]any{
		"accountList": []any{map[string]any{
			"wtAccountId": map[string]any{"accountNo": "123"}, "currency": "RON",
		}},
	}}}}
	if err := client.parseLogin(valid); err != nil {
		t.Fatal(err)
	}
	if client.Account().Currency != "RON" {
		t.Fatalf("unexpected account: %#v", client.Account())
	}
}

func TestTradingIsDisabledByDefault(t *testing.T) {
	client, err := NewClient(Config{AccountNumber: "123", TGT: "TGT-test"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.PlaceMarketOrder(context.Background(), MarketOrder{Symbol: "TEST", Volume: 1, Side: Buy})
	if err == nil {
		t.Fatal("expected trading to be disabled")
	}
}

func TestParseInstrumentPrefersUniqueInstrumentID(t *testing.T) {
	instrument, ok := parseInstrument(map[string]any{
		"name": "BITCOIN", "description": "Bitcoin", "instrumentId": float64(6593),
		"quoteId": float64(5), "idAssetClass": float64(10), "groupId": "Crypto_CRT",
		"precision": float64(1), "tradeable": true, "sessionType": float64(1),
		"marketVolume": map[string]any{"lotMin": 0.001, "lotStep": 0.001},
	})
	if !ok {
		t.Fatal("expected instrument metadata to parse")
	}
	if instrument.InstrumentID != 6593 || instrument.QuoteID != 5 {
		t.Fatalf("unexpected IDs: %#v", instrument)
	}
	if instrument.SymbolKey != "10_BITCOIN_Crypto_CRT" || !instrument.Tradeable || instrument.SessionType != 1 {
		t.Fatalf("unexpected metadata: %#v", instrument)
	}
	if instrument.MinVolume != 0.001 || instrument.VolumeStep != 0.001 {
		t.Fatalf("unexpected volume constraints: %#v", instrument)
	}
}

func TestUniqueStringsPreservesFallbackOrder(t *testing.T) {
	got := uniqueStrings("primary", "plain", "primary", "")
	if len(got) != 2 || got[0] != "primary" || got[1] != "plain" {
		t.Fatalf("unexpected unique values: %#v", got)
	}
}
