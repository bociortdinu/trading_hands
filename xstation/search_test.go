package xstation

import "testing"

func TestRankAndCapInstrumentsExactMatchSurvivesCap(t *testing.T) {
	instruments := make([]Instrument, 0, 30)
	// The exact commodity plus 29 gold-mining stocks that match on symbol/description.
	instruments = append(instruments, Instrument{Symbol: "GOLD", Description: "Gold spot"})
	for i := 0; i < 29; i++ {
		instruments = append(instruments, Instrument{
			Symbol:      "GLD" + string(rune('A'+i)) + ".US",
			Description: "Some Gold Mining Corp",
		})
	}

	got := rankAndCapInstruments(instruments, "gold", 20)

	if len(got) != 20 {
		t.Fatalf("expected cap of 20, got %d", len(got))
	}
	if got[0].Symbol != "GOLD" {
		t.Fatalf("expected exact match GOLD first, got %q", got[0].Symbol)
	}
}

func TestRankAndCapInstrumentsPrefixBeforeSubstring(t *testing.T) {
	instruments := []Instrument{
		{Symbol: "XGOLDX", Description: "substring"},
		{Symbol: "GOLDMINE", Description: "prefix"},
		{Symbol: "GOLD", Description: "exact"},
	}
	got := rankAndCapInstruments(instruments, "GOLD", 20)
	want := []string{"GOLD", "GOLDMINE", "XGOLDX"}
	for i, w := range want {
		if got[i].Symbol != w {
			t.Fatalf("rank %d: expected %q, got %q", i, w, got[i].Symbol)
		}
	}
}

func TestRankAndCapInstrumentsDeterministic(t *testing.T) {
	instruments := []Instrument{
		{Symbol: "AU.US", Description: "Gold"},
		{Symbol: "IAG.US", Description: "Gold"},
		{Symbol: "GOLD", Description: "Gold"},
		{Symbol: "AB.US", Description: "Gold"},
	}
	first := rankAndCapInstruments(instruments, "gold", 20)
	for i := 0; i < 5; i++ {
		again := rankAndCapInstruments(instruments, "gold", 20)
		for j := range first {
			if first[j].Symbol != again[j].Symbol {
				t.Fatalf("non-deterministic ordering at %d: %q vs %q", j, first[j].Symbol, again[j].Symbol)
			}
		}
	}
	// exact first, then alphabetical by symbol among equal rank
	if first[0].Symbol != "GOLD" {
		t.Fatalf("expected GOLD first, got %q", first[0].Symbol)
	}
	if first[1].Symbol != "AB.US" || first[2].Symbol != "AU.US" || first[3].Symbol != "IAG.US" {
		t.Fatalf("expected alphabetical among ties, got %q,%q,%q", first[1].Symbol, first[2].Symbol, first[3].Symbol)
	}
}
