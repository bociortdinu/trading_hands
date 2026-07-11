package xstation

import "testing"

func TestMatchingPositionRequiresSymbolSideAndVolume(t *testing.T) {
	order := MarketOrder{Symbol: "ETHEREUM", Side: Buy, Volume: 1}
	if !matchingPosition(Position{Symbol: "ethereum", Side: Buy, Volume: 1}, order) {
		t.Fatal("expected matching position")
	}
	if matchingPosition(Position{Symbol: "ETHEREUM", Side: Sell, Volume: 1}, order) ||
		matchingPosition(Position{Symbol: "ETHEREUM", Side: Buy, Volume: 2}, order) {
		t.Fatal("unexpected position match")
	}
	positions := []Position{{Symbol: "ETHEREUM", Side: Buy, Volume: 1}, {Symbol: "ETHEREUM", Side: Sell, Volume: 1}}
	if got := matchingPositionCount(positions, order); got != 1 {
		t.Fatalf("unexpected match count: %d", got)
	}
}
