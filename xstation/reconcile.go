package xstation

import (
	"context"
	"strings"
	"time"
)

// reconcileNewPosition polls open positions after an order submission to confirm
// a newly opened position and return its broker id, tolerating an ambiguous or
// empty immediate response from the API.
func (c *Client) reconcileNewPosition(ctx context.Context, order MarketOrder, baselineMatches int) (TradeResult, bool) {
	for attempt := 0; attempt < 5; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return TradeResult{}, false
			case <-timer.C:
			}
		}
		positions, err := c.GetPositions(ctx)
		if err != nil {
			continue
		}
		if matchingPositionCount(positions, order) > baselineMatches {
			for _, position := range positions {
				if !matchingPosition(position, order) {
					continue
				}
				return TradeResult{
					Accepted: true, ExternalID: position.ExternalID, Symbol: position.Symbol,
					Side: position.Side, Volume: position.Volume,
				}, true
			}
		}
	}
	return TradeResult{}, false
}

// positionClosed polls open positions to confirm that a position id is gone.
func (c *Client) positionClosed(ctx context.Context, positionID string) bool {
	for attempt := 0; attempt < 5; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return false
			case <-timer.C:
			}
		}
		positions, err := c.GetPositions(ctx)
		if err != nil {
			continue
		}
		open := false
		for _, position := range positions {
			if position.ExternalID == positionID {
				open = true
				break
			}
		}
		if !open {
			return true
		}
	}
	return false
}

func matchingPositionCount(positions []Position, order MarketOrder) int {
	count := 0
	for _, position := range positions {
		if matchingPosition(position, order) {
			count++
		}
	}
	return count
}

func matchingPosition(position Position, order MarketOrder) bool {
	return strings.EqualFold(position.Symbol, order.Symbol) && position.Side == order.Side &&
		mathAbs(position.Volume-order.Volume) < 1e-9
}

func mathAbs(value float64) float64 {
	if value < 0 {
		return -value
	}
	return value
}
