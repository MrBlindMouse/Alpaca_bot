package bot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alpaca-bot/internal/broker"
	"alpaca-bot/internal/config"
	"alpaca-bot/internal/market"
	"alpaca-bot/internal/state"
)

type attempt struct {
	Kind     string
	Symbol   string
	Side     broker.Side
	Notional float64
}

type mem struct {
	equity    float64
	cash      float64
	clock     market.Clock
	prices    map[string]float64
	fillPx    map[string]float64
	pos       map[string]broker.Position
	orders    map[string]broker.Order
	attempts  []attempt
	failReads int
	failClose map[string]error
	cancelErr error
	next      int
}

func openMem(eq float64) *mem {
	return &mem{
		equity:    eq,
		cash:      eq,
		clock:     market.Clock{IsOpen: true, Now: time.Now()},
		prices:    map[string]float64{},
		fillPx:    map[string]float64{},
		pos:       map[string]broker.Position{},
		orders:    map[string]broker.Order{},
		failClose: map[string]error{},
	}
}

func (f *mem) setPrices(px float64, syms ...string) {
	for _, s := range syms {
		f.prices[s] = px
	}
}

func (f *mem) id() string {
	f.next++
	return fmt.Sprintf("id-%d", f.next)
}

func (f *mem) fillPrice(sym string) float64 {
	if p, ok := f.fillPx[sym]; ok && p > 0 {
		return p
	}
	return f.prices[sym]
}

func (f *mem) Clock(context.Context) (market.Clock, error) { return f.clock, nil }

func (f *mem) Account(context.Context) (broker.Account, error) {
	if f.failReads > 0 {
		f.failReads--
		return broker.Account{}, errors.New("down")
	}
	return broker.Account{Equity: f.equity, Cash: f.cash}, nil
}

func (f *mem) Positions(context.Context) ([]broker.Position, error) {
	out := make([]broker.Position, 0, len(f.pos))
	for _, p := range f.pos {
		out = append(out, p)
	}
	return out, nil
}

func (f *mem) Snapshots(_ context.Context, symbols []string) (map[string]float64, error) {
	out := make(map[string]float64, len(symbols))
	for _, s := range symbols {
		out[s] = f.prices[s]
	}
	return out, nil
}

func (f *mem) Asset(context.Context, string) (bool, string, error) { return true, "", nil }

func (f *mem) SubmitMarket(_ context.Context, req broker.OrderRequest) (broker.Order, error) {
	f.attempts = append(f.attempts, attempt{Kind: "market", Symbol: req.Symbol, Side: req.Side, Notional: req.Notional})
	px := f.fillPrice(req.Symbol)
	qty := 0.0
	if px > 0 {
		qty = req.Notional / px
	}
	p := f.pos[req.Symbol]
	p.Symbol = req.Symbol
	if req.Side == broker.Sell && p.Qty > 0 {
		frac := qty / p.Qty
		if frac > 1 {
			frac = 1
		}
		p.Qty -= qty
		p.MarketValue -= p.MarketValue * frac
		if p.Qty < 1e-8 {
			delete(f.pos, req.Symbol)
		} else {
			f.pos[req.Symbol] = p
		}
	} else {
		p.Qty += qty
		p.MarketValue += req.Notional
		f.pos[req.Symbol] = p
	}
	o := broker.Order{
		ID: f.id(), Symbol: req.Symbol, Side: req.Side, Status: "filled",
		FilledQty: qty, FilledAvg: px, Notional: req.Notional, SubmittedAt: time.Now(),
	}
	f.orders[o.ID] = o
	return o, nil
}

func (f *mem) SubmitLimit(_ context.Context, req broker.OrderRequest) (broker.Order, error) {
	f.attempts = append(f.attempts, attempt{Kind: "limit", Symbol: req.Symbol, Side: req.Side, Notional: req.Qty * req.LimitPrice})
	o := broker.Order{
		ID: f.id(), Symbol: req.Symbol, Side: req.Side, Status: "new",
		LimitPrice: req.LimitPrice, SubmittedAt: time.Now(),
	}
	f.orders[o.ID] = o
	return o, nil
}

func (f *mem) ClosePosition(_ context.Context, symbol string) (broker.Order, error) {
	f.attempts = append(f.attempts, attempt{Kind: "close", Symbol: symbol, Side: broker.Sell, Notional: f.pos[symbol].MarketValue})
	if err := f.failClose[symbol]; err != nil {
		return broker.Order{}, err
	}
	p := f.pos[symbol]
	delete(f.pos, symbol)
	o := broker.Order{
		ID: f.id(), Symbol: symbol, Side: broker.Sell, Status: "filled",
		FilledQty: p.Qty, FilledAvg: f.fillPrice(symbol), Notional: p.MarketValue, SubmittedAt: time.Now(),
	}
	f.orders[o.ID] = o
	return o, nil
}

func (f *mem) GetOrder(_ context.Context, id string) (broker.Order, error) {
	o, ok := f.orders[id]
	if !ok {
		return broker.Order{}, errors.New("missing order")
	}
	return o, nil
}

func (f *mem) Cancel(_ context.Context, id string) error {
	if f.cancelErr != nil {
		return f.cancelErr
	}
	o, ok := f.orders[id]
	if !ok {
		return &broker.HTTPError{Status: 404, Message: "missing"}
	}
	o.Status = "canceled"
	f.orders[id] = o
	return nil
}

func newLoop(t *testing.T, f *mem, symbols string) *Loop {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "tickers.txt")
	if err := os.WriteFile(path, []byte(symbols), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		Version: "PAPER", Margin: 0.10, TickersFile: path, MinNotional: 1, Beta: 1.1,
		StateFile: filepath.Join(dir, "state.json"), TradesFile: filepath.Join(dir, "trades.jsonl"),
		OrdersFile: filepath.Join(dir, "orders.jsonl"), BalancesFile: filepath.Join(dir, "balances.jsonl"),
		CircuitMax: 5, Tick: time.Minute,
	}
	l, err := New(cfg, f, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func writeTickers(t *testing.T, l *Loop, body string) {
	t.Helper()
	if err := os.WriteFile(l.cfg.TickersFile, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func extClock(t *testing.T) market.Clock {
	t.Helper()
	loc, err := market.Location()
	if err != nil {
		t.Fatal(err)
	}
	return market.Clock{
		Now:          time.Date(2026, 12, 2, 17, 0, 0, 0, loc),
		TradingDay:   true,
		SessionOpen:  time.Date(2026, 12, 2, 9, 30, 0, 0, loc),
		SessionClose: time.Date(2026, 12, 2, 16, 0, 0, 0, loc),
	}
}

func TestDepositUnlocksNextSymbol(t *testing.T) {
	f := openMem(30)
	f.setPrices(10, "AAPL", "MSFT", "GOOGL")
	l := newLoop(t, f, "AAPL\nMSFT\nGOOGL\n")
	ctx := context.Background()
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.attempts) != 2 || f.attempts[0].Symbol != "AAPL" || f.attempts[1].Symbol != "MSFT" {
		t.Fatalf("initial %+v", f.attempts)
	}
	f.attempts = nil
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.attempts) != 0 {
		t.Fatalf("quiet tick traded %+v", f.attempts)
	}
	f.equity = 50
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.attempts) != 1 || f.attempts[0].Symbol != "GOOGL" || f.attempts[0].Kind != "market" {
		t.Fatalf("deposit %+v", f.attempts)
	}
	if l.st.NActive != 3 || len(l.st.Tickers) != 3 || !l.st.Tickers[2].Active {
		t.Fatalf("state n=%d %+v", l.st.NActive, l.st.Tickers)
	}
}

func TestShrinkRTHOnlyInFileOrder(t *testing.T) {
	f := openMem(50)
	f.setPrices(10, "AAPL", "MSFT", "GOOGL", "AMZN")
	l := newLoop(t, f, "AAPL\nMSFT\nGOOGL\nAMZN\n")
	ctx := context.Background()
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	f.attempts = nil
	f.equity = 30
	f.clock = extClock(t)
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.attempts) != 0 {
		t.Fatalf("extended sold %+v", f.attempts)
	}
	if len(l.st.PendingShrink) != 2 || l.st.PendingShrink[0] != "GOOGL" || l.st.PendingShrink[1] != "AMZN" {
		t.Fatalf("pending %v", l.st.PendingShrink)
	}
	f.clock = market.Clock{IsOpen: true, Now: time.Now()}
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.attempts) != 2 || f.attempts[0].Symbol != "GOOGL" || f.attempts[1].Symbol != "AMZN" || f.attempts[0].Kind != "close" {
		t.Fatalf("closes %+v", f.attempts)
	}
}

func TestShrinkStopsAfterFailedClose(t *testing.T) {
	f := openMem(50)
	f.setPrices(10, "AAPL", "MSFT", "GOOGL", "AMZN")
	l := newLoop(t, f, "AAPL\nMSFT\nGOOGL\nAMZN\n")
	ctx := context.Background()
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	f.attempts = nil
	f.equity = 30
	f.failClose["GOOGL"] = errors.New("rejected")
	err := l.Tick(ctx)
	if err == nil {
		t.Fatal("expected close error")
	}
	if len(f.attempts) != 1 || f.attempts[0].Symbol != "GOOGL" {
		t.Fatalf("attempts %+v", f.attempts)
	}
	if len(l.st.PendingShrink) != 2 {
		t.Fatalf("pending %v", l.st.PendingShrink)
	}
}

func TestShrinkCancelledWhenEquityRecovers(t *testing.T) {
	f := openMem(50)
	f.setPrices(10, "AAPL", "MSFT", "GOOGL", "AMZN")
	l := newLoop(t, f, "AAPL\nMSFT\nGOOGL\nAMZN\n")
	ctx := context.Background()
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	f.equity = 30
	f.clock = extClock(t)
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	f.attempts = nil
	f.equity = 50
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if len(l.st.PendingShrink) != 0 {
		t.Fatalf("pending %v", l.st.PendingShrink)
	}
	for _, a := range f.attempts {
		if a.Kind == "close" {
			t.Fatalf("closed after recovery %+v", f.attempts)
		}
	}
}

func TestTickerFileEveryLoop(t *testing.T) {
	f := openMem(1000)
	f.setPrices(10, "A", "B", "C")
	l := newLoop(t, f, "A\nB\n")
	ctx := context.Background()
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	writeTickers(t, l, "A\nB\nC\n")
	f.attempts = nil
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if len(l.st.Tickers) != 3 || l.st.Tickers[2].Symbol != "C" || !l.st.Tickers[2].Active {
		t.Fatalf("pool %+v", l.st.Tickers)
	}
	if len(f.attempts) != 1 || f.attempts[0].Symbol != "C" {
		t.Fatalf("attempts %+v", f.attempts)
	}
}

func TestRemovedNameIsSoldNotQuarantined(t *testing.T) {
	f := openMem(30)
	f.setPrices(10, "AAPL", "MSFT")
	l := newLoop(t, f, "AAPL\nMSFT\n")
	ctx := context.Background()
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	writeTickers(t, l, "AAPL\n")
	f.attempts = nil
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.attempts) != 1 || f.attempts[0].Kind != "close" || f.attempts[0].Symbol != "MSFT" {
		t.Fatalf("attempts %+v", f.attempts)
	}
	if len(l.st.Quarantine) != 0 {
		t.Fatalf("quarantine %+v", l.st.Quarantine)
	}
}

func TestUnknownHoldingIsSold(t *testing.T) {
	f := openMem(1000)
	f.setPrices(10, "AAPL")
	f.pos["ZZZ"] = broker.Position{Symbol: "ZZZ", Qty: 1, MarketValue: 100}
	l := newLoop(t, f, "AAPL\n")
	if err := l.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if l.Snapshot().Tradable != 900 {
		t.Fatalf("tradable %v", l.Snapshot().Tradable)
	}
	var sold bool
	for _, a := range f.attempts {
		if a.Symbol == "ZZZ" && a.Kind == "close" {
			sold = true
		}
	}
	if !sold || len(l.st.Quarantine) != 0 || len(l.st.PendingShrink) != 0 {
		t.Fatalf("sold=%v quarantine=%+v pending=%v attempts=%+v", sold, l.st.Quarantine, l.st.PendingShrink, f.attempts)
	}

	f = openMem(1000)
	f.clock = extClock(t)
	f.setPrices(10, "AAPL")
	f.pos["ZZZ"] = broker.Position{Symbol: "ZZZ", Qty: 1, MarketValue: 100}
	l = newLoop(t, f, "AAPL\n")
	if err := l.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, a := range f.attempts {
		if a.Symbol == "ZZZ" {
			t.Fatalf("extended sold %+v", f.attempts)
		}
	}
	if len(l.st.PendingShrink) != 1 || l.st.PendingShrink[0] != "ZZZ" {
		t.Fatalf("pending %v", l.st.PendingShrink)
	}
}

func TestWriteOffFlattensOrphan(t *testing.T) {
	f := openMem(1000)
	f.setPrices(10, "AAPL")
	f.pos["ZZZ"] = broker.Position{Symbol: "ZZZ", Qty: 1, MarketValue: 100}
	l := newLoop(t, f, "AAPL\n")
	l.WriteOff("ZZZ")
	if err := l.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.attempts) == 0 || f.attempts[0].Kind != "close" || f.attempts[0].Symbol != "ZZZ" {
		t.Fatalf("attempts %+v", f.attempts)
	}
	if len(l.st.Quarantine) != 0 {
		t.Fatalf("quarantine %+v", l.st.Quarantine)
	}
	if _, ok := f.pos["ZZZ"]; ok {
		t.Fatal("still held")
	}
}

func TestExtendedInitialIsLimit(t *testing.T) {
	f := openMem(20)
	f.clock = extClock(t)
	f.setPrices(10, "AAPL")
	l := newLoop(t, f, "AAPL\n")
	if err := l.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.attempts) != 1 || f.attempts[0].Kind != "limit" || f.attempts[0].Side != broker.Buy {
		t.Fatalf("attempts %+v", f.attempts)
	}
}

func TestForceBypassesHysteresisOnOpen(t *testing.T) {
	f := openMem(100)
	f.setPrices(10, "AAPL")
	f.pos["AAPL"] = broker.Position{Symbol: "AAPL", Qty: 5, MarketValue: 50}
	l := newLoop(t, f, "AAPL\n")
	ctx := context.Background()
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.attempts) != 0 {
		t.Fatalf("tracked into a trade %+v", f.attempts)
	}
	l.Force("AAPL")
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.attempts) != 1 || f.attempts[0].Kind != "market" || f.attempts[0].Side != broker.Buy {
		t.Fatalf("force %+v", f.attempts)
	}
}

func TestForceBookTradesActiveNames(t *testing.T) {
	f := openMem(1000)
	f.setPrices(10, "AAPL", "MSFT")
	// target = 1000 / (2 * 1.05) ≈ 476.19
	f.pos["AAPL"] = broker.Position{Symbol: "AAPL", Qty: 47.6, MarketValue: 476}
	f.pos["MSFT"] = broker.Position{Symbol: "MSFT", Qty: 10, MarketValue: 100}
	l := newLoop(t, f, "AAPL\nMSFT\n")
	l.ForceBook()
	if err := l.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.attempts) != 1 || f.attempts[0].Symbol != "MSFT" || f.attempts[0].Side != broker.Buy {
		t.Fatalf("attempts %+v", f.attempts)
	}
	if f.attempts[0].Notional < 1 {
		t.Fatalf("notional %v", f.attempts[0].Notional)
	}

	f.clock = market.Clock{Now: time.Now(), TradingDay: false}
	l.ForceBook()
	err := l.Tick(context.Background())
	if err == nil || len(f.attempts) != 1 {
		t.Fatalf("closed err=%v attempts=%d", err, len(f.attempts))
	}
}

func TestForceWaitsForOpen(t *testing.T) {
	f := openMem(100)
	f.clock = extClock(t)
	f.setPrices(10, "AAPL")
	f.pos["AAPL"] = broker.Position{Symbol: "AAPL", Qty: 5, MarketValue: 50}
	l := newLoop(t, f, "AAPL\n")
	l.Force("AAPL")
	if err := l.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.attempts) != 0 {
		t.Fatalf("extended force %+v", f.attempts)
	}
	f.clock = market.Clock{IsOpen: true, Now: time.Now()}
	if err := l.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.attempts) != 1 || f.attempts[0].Kind != "market" {
		t.Fatalf("open force %+v", f.attempts)
	}
}

func TestDryRunWritesJournalOnly(t *testing.T) {
	f := openMem(20)
	f.setPrices(10, "AAPL")
	l := newLoop(t, f, "AAPL\n")
	l.cfg.DryRun = true
	if err := l.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.attempts) != 0 {
		t.Fatalf("submitted %+v", f.attempts)
	}
	b, err := os.ReadFile(l.cfg.OrdersFile)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if !containsAll(text, "dry_run", "rebalance_initial") {
		t.Fatalf("journal %s", text)
	}
}

func TestSlippageQuarantine(t *testing.T) {
	f := openMem(20)
	f.setPrices(10, "AAPL")
	f.fillPx["AAPL"] = 12
	l := newLoop(t, f, "AAPL\n")
	l.cfg.SlippageMax = 0.01
	if err := l.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(l.st.Quarantine) != 1 || l.st.Quarantine[0].Reason != "slippage" {
		t.Fatalf("quarantine %+v", l.st.Quarantine)
	}
}

func TestCircuitHealsWithoutTrading(t *testing.T) {
	f := openMem(20)
	f.setPrices(10, "AAPL")
	f.failReads = 5
	l := newLoop(t, f, "AAPL\n")
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if err := l.Tick(ctx); err == nil {
			t.Fatal("expected failure")
		}
	}
	if !l.st.CircuitOpen {
		t.Fatal("circuit should be open")
	}
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if l.st.CircuitOpen {
		t.Fatal("circuit should have healed")
	}
	if len(f.attempts) != 0 {
		t.Fatalf("traded while healing %+v", f.attempts)
	}
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.attempts) == 0 {
		t.Fatal("expected an order after recovery")
	}
}

func TestSellsBeforeBuys(t *testing.T) {
	f := openMem(30)
	f.setPrices(10, "AAPL", "MSFT")
	l := newLoop(t, f, "AAPL\nMSFT\n")
	target := 30 / (2 * 1.05)
	f.pos["AAPL"] = broker.Position{Symbol: "AAPL", Qty: 1, MarketValue: target * 0.85}
	f.pos["MSFT"] = broker.Position{Symbol: "MSFT", Qty: 1, MarketValue: target * 1.15}
	l.st.Tickers = []state.Ticker{
		{Symbol: "AAPL", Active: true, PeakDiff: -0.30},
		{Symbol: "MSFT", Active: true, PeakDiff: 0.30},
	}
	if err := l.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.attempts) < 2 || f.attempts[0].Symbol != "MSFT" || f.attempts[0].Side != broker.Sell || f.attempts[1].Symbol != "AAPL" || f.attempts[1].Side != broker.Buy {
		t.Fatalf("order %+v", f.attempts)
	}
}

func TestWriteOffActiveDoesNotRebuySameTick(t *testing.T) {
	f := openMem(20)
	f.setPrices(10, "AAPL")
	l := newLoop(t, f, "AAPL\n")
	ctx := context.Background()
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	f.attempts = nil
	l.WriteOff("AAPL")
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.attempts) != 1 || f.attempts[0].Kind != "close" || f.attempts[0].Symbol != "AAPL" {
		t.Fatalf("attempts %+v", f.attempts)
	}
	if _, ok := f.pos["AAPL"]; ok {
		t.Fatal("still held")
	}
}

func TestShrinkCancelsRestingOrder(t *testing.T) {
	f := openMem(50)
	f.setPrices(10, "AAPL", "MSFT", "GOOGL", "AMZN")
	l := newLoop(t, f, "AAPL\nMSFT\nGOOGL\nAMZN\n")
	ctx := context.Background()
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	f.attempts = nil
	f.orders["lim"] = broker.Order{ID: "lim", Symbol: "GOOGL", Side: broker.Buy, Status: "new", SubmittedAt: time.Now()}
	l.st.LimitOrders = []state.LimitOrder{{
		ID: "lim", Symbol: "GOOGL", Side: "buy", Intent: "rebalance_buy", Placed: time.Now(),
	}}
	f.equity = 30
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if f.orders["lim"].Status != "canceled" {
		t.Fatalf("limit status %s", f.orders["lim"].Status)
	}
	closed := map[string]bool{}
	for _, a := range f.attempts {
		if a.Kind == "close" {
			closed[a.Symbol] = true
		}
	}
	if !closed["GOOGL"] || !closed["AMZN"] {
		t.Fatalf("closes %+v", f.attempts)
	}
}

func TestRemovedNamePendingShowsShrink(t *testing.T) {
	f := openMem(30)
	f.setPrices(10, "AAPL", "MSFT")
	l := newLoop(t, f, "AAPL\nMSFT\n")
	ctx := context.Background()
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	writeTickers(t, l, "AAPL\n")
	f.clock = extClock(t)
	if err := l.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	var tag string
	for _, row := range l.Snapshot().Rows {
		if row.Symbol == "MSFT" {
			tag = row.Tag
		}
	}
	if tag != "shrink" {
		t.Fatalf("tag %q rows %+v", tag, l.Snapshot().Rows)
	}
}

func TestFilledOrderCancelIsNotFatal(t *testing.T) {
	f := openMem(20)
	f.setPrices(10, "AAPL")
	l := newLoop(t, f, "AAPL\n")
	f.cancelErr = &broker.HTTPError{Status: 422, Message: "filled"}
	f.orders["old"] = broker.Order{
		ID: "old", Symbol: "AAPL", Status: "filled", FilledQty: 1, FilledAvg: 10,
		SubmittedAt: time.Now().Add(-time.Hour),
	}
	l.st.LimitOrders = []state.LimitOrder{{
		ID: "old", Symbol: "AAPL", Side: "buy", Intent: "rebalance_initial",
		Placed: time.Now().Add(-time.Hour), DecisionPrice: 10,
	}}
	if err := l.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(l.st.LimitOrders) != 0 {
		t.Fatalf("still tracked %+v", l.st.LimitOrders)
	}
}

func TestWriteOffRetriesAfterCloseFailure(t *testing.T) {
	f := openMem(1000)
	f.setPrices(10, "AAPL")
	f.pos["ZZZ"] = broker.Position{Symbol: "ZZZ", Qty: 1, MarketValue: 100}
	l := newLoop(t, f, "AAPL\n")
	f.failClose["ZZZ"] = errors.New("rejected")
	l.WriteOff("ZZZ")
	if err := l.Tick(context.Background()); err == nil {
		t.Fatal("expected close error")
	}
	f.failClose["ZZZ"] = nil
	f.attempts = nil
	if err := l.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	closed := false
	for _, a := range f.attempts {
		if a.Kind == "close" && a.Symbol == "ZZZ" {
			closed = true
		}
	}
	if !closed {
		t.Fatalf("not retried %+v", f.attempts)
	}
}

func containsAll(s string, parts ...string) bool {
	for _, p := range parts {
		if !strings.Contains(s, p) {
			return false
		}
	}
	return true
}
