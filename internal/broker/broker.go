// Package broker is the trading port the loop depends on.
package broker

import (
	"context"
	"fmt"
	"time"

	"alpaca-bot/internal/market"
)

type Side string

const (
	Buy  Side = "buy"
	Sell Side = "sell"
)

type HTTPError struct {
	Status  int
	Message string
}

func (e *HTTPError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("broker http %d", e.Status)
	}
	return fmt.Sprintf("broker http %d: %s", e.Status, e.Message)
}

type Account struct {
	Equity float64
	Cash   float64
}

type Position struct {
	Symbol      string
	Qty         float64
	MarketValue float64
}

type OrderRequest struct {
	Symbol     string
	Side       Side
	Notional   float64
	Qty        float64
	LimitPrice float64
}

type Order struct {
	ID          string
	Symbol      string
	Side        Side
	Status      string
	FilledQty   float64
	FilledAvg   float64
	Notional    float64
	LimitPrice  float64
	SubmittedAt time.Time
}

type Broker interface {
	Clock(ctx context.Context) (market.Clock, error)
	Account(ctx context.Context) (Account, error)
	Positions(ctx context.Context) ([]Position, error)
	Snapshots(ctx context.Context, symbols []string) (map[string]float64, error)
	Asset(ctx context.Context, symbol string) (ok bool, reason string, err error)
	SubmitMarket(ctx context.Context, req OrderRequest) (Order, error)
	SubmitLimit(ctx context.Context, req OrderRequest) (Order, error)
	ClosePosition(ctx context.Context, symbol string) (Order, error)
	GetOrder(ctx context.Context, id string) (Order, error)
	Cancel(ctx context.Context, id string) error
}
