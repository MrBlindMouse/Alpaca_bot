package bot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"

	"alpaca-bot/internal/broker"
	"alpaca-bot/internal/journal"
	"alpaca-bot/internal/market"
	"alpaca-bot/internal/rebalance"
	"alpaca-bot/internal/state"
)

func (l *Loop) liquidate(ctx context.Context, symbols []string, pos map[string]broker.Position, intent string) error {
	for _, sym := range symbols {
		if !held(pos, sym) {
			l.clearFlat(sym)
			continue
		}
		// Cancel a resting order first. flatten does that, then closes.
		if err := l.flatten(ctx, sym, intent, pos[sym].MarketValue, pos); err != nil {
			return err
		}
	}
	return nil
}

func (l *Loop) place(ctx context.Context, sess market.Session, sym, side, kind string, notional, px, qty, mv float64, pos map[string]broker.Position) error {
	if notional < l.cfg.MinNotional {
		return nil
	}
	if l.cfg.DryRun {
		l.note(sym, side, kind, "dry_run", notional, 0, 0, "", true)
		l.hook(ctx, kind, sym, side, notional, true)
		l.log.Info(kind, "symbol", sym, "side", side, "notional", money(notional), "dry_run", true)
		return nil
	}
	if sess == market.Extended {
		return l.placeLimit(ctx, sym, side, kind, notional, px, qty)
	}
	if side == "sell" && mv > 0 && notional >= mv-0.01 {
		return l.flatten(ctx, sym, kind, mv, pos)
	}
	return l.placeMarket(ctx, sym, side, kind, notional, px)
}

func (l *Loop) flatten(ctx context.Context, sym, intent string, notional float64, pos map[string]broker.Position) error {
	if l.cfg.DryRun {
		l.note(sym, "sell", intent, "dry_run", notional, 0, 0, "", true)
		l.hook(ctx, intent, sym, "sell", notional, true)
		l.log.Info(intent, "symbol", sym, "dry_run", true)
		return nil
	}
	if err := l.cancelSymbol(ctx, sym); err != nil {
		return err
	}
	o, err := l.br.ClosePosition(ctx, sym)
	if err != nil {
		l.note(sym, "sell", intent, "rejected", notional, 0, 0, err.Error(), false)
		return err
	}
	l.track(o, intent, "sell", 0, 0, 0)
	final, err := l.poll(ctx, o.ID, fillWait)
	if err != nil {
		return err
	}
	if strings.EqualFold(final.Status, "filled") {
		delete(pos, sym)
		l.clearFlat(sym)
	}
	l.hook(ctx, intent, sym, "sell", notional, false)
	l.log.Info(intent, "symbol", sym, "status", final.Status)
	return nil
}

func (l *Loop) placeMarket(ctx context.Context, sym, side, kind string, notional, px float64) error {
	o, err := l.br.SubmitMarket(ctx, broker.OrderRequest{
		Symbol: sym, Side: sideOf(side), Notional: notional,
	})
	if err != nil {
		l.note(sym, side, kind, "rejected", notional, 0, 0, err.Error(), false)
		return err
	}
	l.track(o, kind, side, px, 0, 0)
	if _, err := l.poll(ctx, o.ID, fillWait); err != nil {
		return err
	}
	l.hook(ctx, kind, sym, side, notional, false)
	l.log.Info(kind, "symbol", sym, "side", side, "notional", money(notional))
	return nil
}

func (l *Loop) placeLimit(ctx context.Context, sym, side, kind string, notional, px, qty float64) error {
	limit := rebalance.LimitPrice(side, px)
	q := 0.0
	if px > 0 {
		q = notional / px
	}
	if side == "sell" && qty > 0 && q > qty {
		q = qty
	}
	if q <= 0 || limit <= 0 || q*limit < l.cfg.MinNotional {
		l.log.Info("skip dust", "symbol", sym, "kind", kind)
		return nil
	}
	o, err := l.br.SubmitLimit(ctx, broker.OrderRequest{
		Symbol: sym, Side: sideOf(side), Qty: q, LimitPrice: limit,
	})
	if err != nil {
		l.note(sym, side, kind, "rejected", notional, limit, q, err.Error(), false)
		return err
	}
	l.track(o, kind, side, px, q, limit)
	final, err := l.poll(ctx, o.ID, 0)
	if err != nil {
		return err
	}
	if l.orderIndex(o.ID) >= 0 && !doneStatus(final.Status) {
		l.note(sym, side, kind, "open", notional, limit, q, "", false)
	}
	l.hook(ctx, kind, sym, side, notional, false)
	l.log.Info(kind, "symbol", sym, "side", side, "limit", money(limit), "qty", q)
	return nil
}

func (l *Loop) track(o broker.Order, intent, side string, decision, qty, limit float64) {
	placed := o.SubmittedAt
	if placed.IsZero() {
		placed = time.Now()
	}
	l.st.LimitOrders = append(l.st.LimitOrders, state.LimitOrder{
		ID: o.ID, Symbol: o.Symbol, Side: side, Intent: intent,
		LimitPrice: limit, Qty: qty, Placed: placed, DecisionPrice: decision,
	})
}

func (l *Loop) refreshOrders(ctx context.Context) error {
	var keep []state.LimitOrder
	for _, o := range l.st.LimitOrders {
		if !o.Placed.IsZero() && time.Since(o.Placed) > limitLife {
			if err := l.br.Cancel(ctx, o.ID); err != nil && !goneOrder(err) {
				return err
			}
			got, gerr := l.br.GetOrder(ctx, o.ID)
			if gerr == nil {
				l.applyFill(&o, got)
				if !doneStatus(got.Status) {
					keep = append(keep, o)
					continue
				}
				if !strings.EqualFold(got.Status, "filled") {
					l.note(o.Symbol, o.Side, o.Intent, strings.ToLower(got.Status), 0, o.LimitPrice, o.Qty, "stale", false)
				}
				continue
			}
			l.note(o.Symbol, o.Side, o.Intent, "canceled", 0, o.LimitPrice, o.Qty, "stale", false)
			continue
		}
		got, err := l.br.GetOrder(ctx, o.ID)
		if err != nil {
			if isHTTP(err, 404) {
				continue
			}
			return err
		}
		l.applyFill(&o, got)
		if doneStatus(got.Status) {
			if !strings.EqualFold(got.Status, "filled") {
				l.note(o.Symbol, o.Side, o.Intent, strings.ToLower(got.Status), 0, o.LimitPrice, o.Qty, "", false)
			}
			continue
		}
		keep = append(keep, o)
	}
	l.st.LimitOrders = keep
	return nil
}

func (l *Loop) poll(ctx context.Context, id string, wait time.Duration) (broker.Order, error) {
	deadline := time.Now().Add(wait)
	var last broker.Order
	for {
		got, err := l.br.GetOrder(ctx, id)
		if err != nil {
			if isHTTP(err, 404) {
				l.removeOrder(id)
				return last, nil
			}
			return last, err
		}
		last = got
		idx := l.orderIndex(id)
		if idx >= 0 {
			o := l.st.LimitOrders[idx]
			l.applyFill(&o, got)
			if doneStatus(got.Status) {
				l.st.LimitOrders = append(l.st.LimitOrders[:idx], l.st.LimitOrders[idx+1:]...)
				if !strings.EqualFold(got.Status, "filled") {
					l.note(o.Symbol, o.Side, o.Intent, strings.ToLower(got.Status), 0, o.LimitPrice, o.Qty, "", false)
				}
				return got, nil
			}
			l.st.LimitOrders[idx] = o
		}
		if wait <= 0 || !time.Now().Before(deadline) {
			return got, nil
		}
		select {
		case <-ctx.Done():
			return got, ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
}

func (l *Loop) applyFill(o *state.LimitOrder, got broker.Order) {
	if got.FilledQty <= o.FilledQty+dust {
		return
	}
	delta := got.FilledQty - o.FilledQty
	px := got.FilledAvg
	if px <= 0 {
		px = o.DecisionPrice
	}
	if err := l.jr.Trade(journal.Trade{
		TS: time.Now(), Symbol: o.Symbol, Side: o.Side, Qty: delta, Price: px,
		Notional: delta * px, Intent: o.Intent, OrderID: o.ID,
	}); err != nil {
		l.log.Error("trade journal", "err", err, "symbol", o.Symbol)
	}
	o.FilledQty = got.FilledQty
	if l.cfg.SlippageMax > 0 && o.DecisionPrice > 0 && px > 0 {
		slip := math.Abs(px-o.DecisionPrice) / o.DecisionPrice
		if slip > l.cfg.SlippageMax {
			l.addQuarantine(o.Symbol, "slippage")
			l.log.Warn("slippage quarantine", "symbol", o.Symbol, "slip", money(slip*100))
		}
	}
}

func (l *Loop) cancelSymbol(ctx context.Context, sym string) error {
	var keep []state.LimitOrder
	for i := 0; i < len(l.st.LimitOrders); i++ {
		o := l.st.LimitOrders[i]
		if o.Symbol != sym {
			keep = append(keep, o)
			continue
		}
		if err := l.br.Cancel(ctx, o.ID); err != nil && !goneOrder(err) {
			keep = append(keep, l.st.LimitOrders[i:]...)
			l.st.LimitOrders = keep
			return err
		}
		l.note(o.Symbol, o.Side, o.Intent, "canceled", 0, o.LimitPrice, o.Qty, "replaced", false)
	}
	l.st.LimitOrders = keep
	return nil
}

func (l *Loop) clearFlat(sym string) {
	l.st.PendingShrink = removeStr(l.st.PendingShrink, sym)
	var q []state.Quarantine
	for _, item := range l.st.Quarantine {
		if item.Symbol != sym {
			q = append(q, item)
		}
	}
	l.st.Quarantine = q
}

func (l *Loop) addQuarantine(sym, reason string) {
	for _, q := range l.st.Quarantine {
		if q.Symbol == sym {
			return
		}
	}
	l.st.Quarantine = append(l.st.Quarantine, state.Quarantine{Symbol: sym, Reason: reason})
}

func (l *Loop) openSymbols() map[string]bool {
	m := map[string]bool{}
	for _, o := range l.st.LimitOrders {
		m[o.Symbol] = true
	}
	return m
}

func (l *Loop) qset() map[string]string {
	m := map[string]string{}
	for _, q := range l.st.Quarantine {
		m[q.Symbol] = q.Reason
	}
	return m
}

func (l *Loop) orderIndex(id string) int {
	for i, o := range l.st.LimitOrders {
		if o.ID == id {
			return i
		}
	}
	return -1
}

func (l *Loop) removeOrder(id string) {
	idx := l.orderIndex(id)
	if idx < 0 {
		return
	}
	l.st.LimitOrders = append(l.st.LimitOrders[:idx], l.st.LimitOrders[idx+1:]...)
}

func (l *Loop) note(sym, side, intent, status string, notional, limit, qty float64, reason string, dry bool) {
	if err := l.jr.Order(journal.Order{
		TS: time.Now(), Symbol: sym, Side: side, Intent: intent, Status: status,
		Notional: notional, LimitPrice: limit, Qty: qty, Reason: reason, DryRun: dry,
	}); err != nil {
		l.log.Error("order journal", "err", err, "symbol", sym)
	}
}

func (l *Loop) hook(ctx context.Context, intent, symbol, side string, notional float64, dry bool) {
	if l.cfg.WebhookURL == "" {
		return
	}
	payload, err := json.Marshal(map[string]any{
		"ts": time.Now().UTC(), "intent": intent, "symbol": symbol,
		"side": side, "notional": notional, "dry_run": dry,
	})
	if err != nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, l.cfg.WebhookURL, bytes.NewReader(payload))
	if err != nil {
		l.log.Warn("webhook", "err", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		l.log.Warn("webhook", "err", err)
		return
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 {
		l.log.Warn("webhook", "status", resp.StatusCode)
	}
}

func sideOf(s string) broker.Side {
	if s == "sell" {
		return broker.Sell
	}
	return broker.Buy
}

func doneStatus(s string) bool {
	switch strings.ToLower(s) {
	case "filled", "canceled", "cancelled", "expired", "rejected", "done_for_day", "replaced":
		return true
	default:
		return false
	}
}

func isHTTP(err error, code int) bool {
	var he *broker.HTTPError
	return errors.As(err, &he) && he.Status == code
}

// goneOrder is a cancel the broker refused because the order is already done.
func goneOrder(err error) bool {
	return isHTTP(err, 404) || isHTTP(err, 422)
}

func removeStr(list []string, sym string) []string {
	var out []string
	for _, s := range list {
		if s != sym {
			out = append(out, s)
		}
	}
	return out
}
