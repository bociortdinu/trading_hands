package model

import (
	"database/sql"
	"fmt"
	"time"
)

type Order struct {
	ID            int
	ExternalID    string
	UserID        int
	PredictionID  int
	Symbol        string
	Side          string
	Volume        float64
	StopLoss      *float64
	TakeProfit    *float64
	RequestStatus string
	Message       *string
	CreatedAt     time.Time
}

type OrderService struct {
	DB *sql.DB
}

func (os OrderService) Insert(o Order) (int, error) {
	row := os.DB.QueryRow(`
			INSERT INTO orders
				(user_id,
				 prediction_id,
				 symbol,
				 side,
				 external_order_id,
				 stop_loss,
				 take_profit,
				 volume,
				 tts_request_status,
				 tts_message,
				 closed,
				 created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, false, $11)
			RETURNING id`, o.UserID, o.PredictionID, o.Symbol, o.Side, o.ExternalID,
		o.StopLoss, o.TakeProfit, o.Volume, o.RequestStatus, o.Message, time.Now())

	err := row.Scan(&o.ID)
	if err != nil {
		return o.ID, fmt.Errorf("insert order: %w", err)
	}
	return o.ID, nil
}
