package bot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"alpaca-bot/internal/broker"
	"alpaca-bot/internal/config"
	"alpaca-bot/internal/journal"
	"alpaca-bot/internal/market"
	"alpaca-bot/internal/rebalance"
	"alpaca-bot/internal/state"
	"alpaca-bot/internal/universe"
)

const (
	dust       = 1e-6
	assetFresh = 24 * time.Hour
	limitLife  = 300 * time.Second
	fillWait   = 15 * time.Second
)

// Row is one line on the positions screen.
type Row struct {
	Symbol string
	Tag    string
	Qty    float64
	MV     float64
	Target float64
	Diff   float64
}

// Snapshot is a copy of what the TUI renders.
type Snapshot struct {
	Updated         time.Time
	Mode            string
	DryRun          bool
	Paused          bool
	Session         string
	Equity          float64
	Cash            float64
	Tradable        float64
	Target          float64
	TMin            float64
	Margin          float64
	MarginOverride  bool
	NActive         int
	Pool            int
	Next            string
	CircuitOpen     bool
	CircuitFailures int
	Pending         []string
	Rows            []Row
	Err             string
}

type command struct {
	dMargin     float64
	clearMargin bool
	reset       bool
	force       string
	writeoff    string
}

type Loop struct {
	cfg config.Config
	br  broker.Broker
	log *slog.Logger
	jr  *journal.Writer
	st  state.State

	mu        sync.Mutex
	cmds      []command
	paused    bool
	forceBook bool
	snap      Snapshot
	view      viewData
}

type viewData struct {
	Session                string
	Equity, Cash, Tradable float64
	Target, TMin           float64
	NActive, Pool          int
	Next                   string
	Rows                   []Row
	Pending                []string
	Err                    string
}

func New(cfg config.Config, br broker.Broker, log *slog.Logger) (*Loop, error) {
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelInfo}))
	}
	st, err := state.Load(cfg.StateFile)
	if err != nil {
		return nil, err
	}
	if st.Assets == nil {
		st.Assets = map[string]state.AssetCheck{}
	}
	jr, err := journal.Open(cfg.TradesFile, cfg.OrdersFile, cfg.BalancesFile)
	if err != nil {
		return nil, err
	}
	return &Loop{
		cfg: cfg,
		br:  br,
		log: log,
		jr:  jr,
		st:  st,
		snap: Snapshot{
			Mode:   cfg.Version,
			DryRun: cfg.DryRun,
			Margin: cfg.Margin,
		},
	}, nil
}

func (l *Loop) Close() error { return l.jr.Close() }

func (l *Loop) Config() config.Config { return l.cfg }

func (l *Loop) Run(ctx context.Context, once bool) error {
	for {
		if ctx.Err() != nil {
			return nil
		}
		err := l.Tick(ctx)
		if errors.Is(err, context.Canceled) {
			return nil
		}
		if err != nil {
			l.log.Error("tick", "err", err)
		}
		if once {
			return err
		}
		if !wait(ctx, l.cfg.Tick) {
			return nil
		}
	}
}

func wait(ctx context.Context, d time.Duration) bool {
	if d < 0 {
		d = 0
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (l *Loop) SetPaused(v bool) {
	l.mu.Lock()
	l.paused = v
	l.snap.Paused = v
	l.mu.Unlock()
}

func (l *Loop) Paused() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.paused
}

func (l *Loop) Snapshot() Snapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.snap
	s.Rows = append([]Row(nil), l.snap.Rows...)
	s.Pending = append([]string(nil), l.snap.Pending...)
	return s
}

func (l *Loop) NudgeMargin(delta float64) { l.push(command{dMargin: delta}) }
func (l *Loop) ClearMargin()              { l.push(command{clearMargin: true}) }
func (l *Loop) ResetCircuit()             { l.push(command{reset: true}) }

func (l *Loop) Force(symbol string) {
	if symbol = norm(symbol); symbol != "" {
		l.push(command{force: symbol})
	}
}

// ForceBook marks the next tick to buy or sell every active name to its
// target, ignoring hysteresis. Orders under the broker minimum are skipped.
func (l *Loop) ForceBook() {
	l.mu.Lock()
	l.forceBook = true
	l.mu.Unlock()
}

func (l *Loop) takeForceBook() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	on := l.forceBook
	l.forceBook = false
	return on
}

func (l *Loop) WriteOff(symbol string) {
	if symbol = norm(symbol); symbol != "" {
		l.push(command{writeoff: symbol})
	}
}

func (l *Loop) push(c command) {
	l.mu.Lock()
	l.cmds = append(l.cmds, c)
	l.mu.Unlock()
}

func norm(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

// Tick is one pass: re-read the ticker file, size the active prefix, then
// trade. Any holding outside the active set is sold, in file order, only
// while the session is open. Slippage quarantine still skips a name the bot
// is keeping.
func (l *Loop) Tick(ctx context.Context) error {
	forces, writeoffs := l.applyCommands()
	wasOpen := l.st.CircuitOpen

	names, err := universe.Load(l.cfg.TickersFile)
	if err != nil {
		l.view.Err = err.Error()
		l.publish()
		return err
	}
	pool, err := l.eligible(ctx, names)
	if err != nil {
		return l.fail(err)
	}
	clk, err := l.br.Clock(ctx)
	if err != nil {
		return l.fail(err)
	}
	sess := market.Classify(clk)
	acct, err := l.br.Account(ctx)
	if err != nil {
		return l.fail(err)
	}
	if err := l.refreshOrders(ctx); err != nil {
		return l.fail(err)
	}
	posList, err := l.br.Positions(ctx)
	if err != nil {
		return l.fail(err)
	}
	pos := indexPos(posList)
	l.dropFlat(pos)
	was := wasActive(l.st.Tickers)
	l.syncOrphans(pos)

	margin := l.margin()
	tMin := rebalance.TMin(l.cfg.MinNotional, margin, l.cfg.Beta)
	inPool := map[string]bool{}
	for _, s := range pool {
		inPool[s] = true
	}
	qmv := 0.0
	parked := map[string]bool{}
	for _, q := range l.st.Quarantine {
		if !held(pos, q.Symbol) {
			continue
		}
		qmv += pos[q.Symbol].MarketValue
		parked[q.Symbol] = true
	}
	for sym, p := range pos {
		if held(pos, sym) && !inPool[sym] && !parked[sym] {
			qmv += p.MarketValue
		}
	}
	tradable := math.Max(0, acct.Equity-qmv)
	n := rebalance.NActive(tradable, len(pool), margin, l.cfg.Beta, l.cfg.MinNotional)
	activeList := pool[:n]
	active := map[string]bool{}
	for _, s := range activeList {
		active[s] = true
	}
	pending := uniq(l.st.PendingShrink, rebalance.Dropped(pool, was, n))
	pending = append(pending, unmanaged(pos, active)...)
	pending = uniq(pending, nil)
	pending = reject(pending, active)
	pending = rebalance.OrderByPool(pool, pending)
	l.st.PendingShrink = pending
	l.dropQuarantine(pending)

	allow := !l.Paused() && !wasOpen
	if wasOpen {
		l.st.CircuitOpen = false
		l.st.CircuitFailures = 0
	}
	if sess != market.Open || !allow {
		l.enqueue(forces, writeoffs)
		forces, writeoffs = nil, nil
	}
	if allow && sess == market.Open {
		if err := l.liquidate(ctx, pending, pos, "shrink_liquidate"); err != nil {
			l.requeueHeld(writeoffs, pos)
			return l.fail(err)
		}
		if err := l.liquidate(ctx, rebalance.OrderByPool(pool, mapKeys(writeoffs)), pos, "writeoff"); err != nil {
			l.requeueHeld(writeoffs, pos)
			return l.fail(err)
		}
		pending = l.st.PendingShrink
	}

	target := rebalance.BaseBalance(tradable, n, margin)
	decided := map[string]rebalance.Decision{}
	if l.takeForceBook() {
		if sess != market.Open || !allow {
			if err := l.finish(pool, n, active, decided, acct, tradable, target, tMin, sess, pending, pos); err != nil {
				return err
			}
			if sess != market.Open {
				return fmt.Errorf("force-balance needs an open session (now %s)", sess)
			}
			return errors.New("force-balance skipped while paused or the circuit is healing")
		}
		for _, s := range activeList {
			forces[s] = true
		}
		l.log.Info("force-balance", "symbols", len(activeList), "target", money(target))
	}
	if sess == market.Closed || sess == market.Holiday || !allow {
		return l.finish(pool, n, active, decided, acct, tradable, target, tMin, sess, pending, pos)
	}

	var quotes map[string]float64
	if len(activeList) > 0 {
		quotes, err = l.br.Snapshots(ctx, activeList)
		if err != nil {
			return l.fail(err)
		}
	}
	open := l.openSymbols()
	qset := l.qset()
	retryForce := map[string]bool{}
	keepForce := func(sym string) {
		if forces[sym] {
			retryForce[sym] = true
		}
	}
	peaks := map[string]float64{}
	for _, t := range l.st.Tickers {
		peaks[t.Symbol] = t.PeakDiff
	}
	var sells, buys []tickOrder
	for _, sym := range activeList {
		if open[sym] {
			keepForce(sym)
			continue
		}
		if qset[sym] != "" && !forces[sym] {
			continue
		}
		// Flattened write-offs stay flat for the rest of this tick.
		if writeoffs[sym] && !held(pos, sym) {
			continue
		}
		px := quotes[sym]
		if px <= 0 {
			l.log.Warn("no price", "symbol", sym)
			keepForce(sym)
			continue
		}
		p := pos[sym]
		if p.Qty < -dust {
			l.log.Warn("short ignored", "symbol", sym)
			continue
		}
		dec := rebalance.Decide(rebalance.Input{
			Qty: p.Qty, MV: p.MarketValue, Target: target, Margin: margin,
			MinNotional: l.cfg.MinNotional, Peak: peaks[sym], Force: forces[sym],
		})
		decided[sym] = dec
		if dec.Kind == "" {
			if forces[sym] {
				l.log.Info("force below broker minimum", "symbol", sym)
			}
			continue
		}
		item := tickOrder{sym: sym, dec: dec, px: px, qty: p.Qty, mv: p.MarketValue}
		if dec.Side == "sell" {
			sells = append(sells, item)
		} else {
			buys = append(buys, item)
		}
	}
	// Sells first so a buy later in the file has the cash.
	if err := l.submit(ctx, sess, sells, buys, pos, keepForce, retryForce); err != nil {
		return l.fail(err)
	}
	if err := l.submit(ctx, sess, buys, nil, pos, keepForce, retryForce); err != nil {
		return l.fail(err)
	}
	l.enqueue(retryForce, nil)
	return l.finish(pool, n, active, decided, acct, tradable, target, tMin, sess, l.st.PendingShrink, pos)
}

type tickOrder struct {
	sym string
	dec rebalance.Decision
	px  float64
	qty float64
	mv  float64
}

func (l *Loop) submit(ctx context.Context, sess market.Session, orders, rest []tickOrder, pos map[string]broker.Position, keep func(string), retry map[string]bool) error {
	for i, o := range orders {
		if err := l.place(ctx, sess, o.sym, o.dec.Side, o.dec.Kind, o.dec.Notional, o.px, o.qty, o.mv, pos); err != nil {
			keep(o.sym)
			for _, left := range orders[i+1:] {
				keep(left.sym)
			}
			for _, left := range rest {
				keep(left.sym)
			}
			l.enqueue(retry, nil)
			return err
		}
	}
	return nil
}

func (l *Loop) finish(pool []string, n int, active map[string]bool, decided map[string]rebalance.Decision, acct broker.Account, tradable, target, tMin float64, sess market.Session, pending []string, pos map[string]broker.Position) error {
	l.storeBook(pool, active, decided)
	l.st.NActive = n
	l.st.LastEquity = tradable
	l.st.PendingShrink = pending
	l.st.CircuitOpen = false
	l.st.CircuitFailures = 0
	l.hourly(acct.Equity, acct.Cash, tradable, n)
	next := ""
	if n < len(pool) {
		next = pool[n]
	}
	l.view = viewData{
		Session: string(sess), Equity: acct.Equity, Cash: acct.Cash, Tradable: tradable,
		Target: target, TMin: tMin, NActive: n, Pool: len(pool), Next: next,
		Rows:    l.rows(pool, active, pos, target, pending),
		Pending: append([]string(nil), pending...),
	}
	l.log.Info(fmt.Sprintf("active=%d/%d t_min=$%s target_slice=$%s equity=$%s session=%s pending=%d",
		n, len(pool), money(tMin), money(target), money(tradable), sess, len(pending)))
	l.publish()
	return state.Save(l.cfg.StateFile, l.st)
}

func (l *Loop) eligible(ctx context.Context, names []string) ([]string, error) {
	// ponytail: one asset GET per symbol, cached 24h, sequential; parallelize if the file gets large.
	if l.st.Assets == nil {
		l.st.Assets = map[string]state.AssetCheck{}
	}
	now := time.Now()
	var pool []string
	for _, s := range names {
		ent, ok := l.st.Assets[s]
		fresh := ok && !ent.Checked.IsZero() && now.Sub(ent.Checked) < assetFresh
		if !fresh {
			good, reason, err := l.br.Asset(ctx, s)
			if err != nil {
				return nil, err
			}
			ent = state.AssetCheck{OK: good, Reason: reason, Checked: now}
			l.st.Assets[s] = ent
			if !good {
				l.log.Warn("drop symbol", "symbol", s, "reason", reason)
			}
		}
		if ent.OK {
			pool = append(pool, s)
		}
	}
	keep := map[string]bool{}
	for _, s := range names {
		keep[s] = true
	}
	for s := range l.st.Assets {
		if !keep[s] {
			delete(l.st.Assets, s)
		}
	}
	return pool, nil
}

func (l *Loop) applyCommands() (map[string]bool, map[string]bool) {
	l.mu.Lock()
	q := l.cmds
	l.cmds = nil
	l.mu.Unlock()
	forces := map[string]bool{}
	offs := map[string]bool{}
	for _, c := range q {
		if c.reset {
			l.st.CircuitOpen = false
			l.st.CircuitFailures = 0
		}
		if c.clearMargin {
			l.st.MarginOverride = false
			l.st.Margin = 0
		}
		if c.dMargin != 0 {
			m := l.margin() + c.dMargin
			if m < 0.01 {
				m = 0.01
			}
			if m > 0.50 {
				m = 0.50
			}
			l.st.Margin = m
			l.st.MarginOverride = true
		}
		if c.force != "" {
			forces[c.force] = true
		}
		if c.writeoff != "" {
			offs[c.writeoff] = true
		}
	}
	return forces, offs
}

func (l *Loop) requeueHeld(writeoffs map[string]bool, pos map[string]broker.Position) {
	still := map[string]bool{}
	for s := range writeoffs {
		if held(pos, s) {
			still[s] = true
		}
	}
	l.enqueue(nil, still)
}

func (l *Loop) enqueue(forces, writeoffs map[string]bool) {
	if len(forces) == 0 && len(writeoffs) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for s := range forces {
		l.cmds = append(l.cmds, command{force: s})
	}
	for s := range writeoffs {
		l.cmds = append(l.cmds, command{writeoff: s})
	}
}

func (l *Loop) margin() float64 {
	if l.st.MarginOverride && l.st.Margin > 0 {
		return l.st.Margin
	}
	return l.cfg.Margin
}

func (l *Loop) storeBook(pool []string, active map[string]bool, decided map[string]rebalance.Decision) {
	old := map[string]state.Ticker{}
	for _, t := range l.st.Tickers {
		old[t.Symbol] = t
	}
	rows := make([]state.Ticker, 0, len(pool))
	for _, s := range pool {
		row := state.Ticker{Symbol: s, Active: active[s]}
		if active[s] {
			if d, ok := decided[s]; ok {
				row.Difference = d.Diff
				row.PeakDiff = d.Peak
			} else if prev, ok := old[s]; ok {
				row.Difference = prev.Difference
				row.PeakDiff = prev.PeakDiff
			}
		}
		rows = append(rows, row)
	}
	l.st.Tickers = rows
}

func (l *Loop) hourly(equity, cash, tradable float64, n int) {
	if !l.st.LastBalance.IsZero() && time.Since(l.st.LastBalance) < time.Hour {
		return
	}
	if err := l.jr.Balance(journal.Balance{TS: time.Now(), Equity: equity, Cash: cash, Tradable: tradable, NActive: n}); err != nil {
		l.log.Error("balance", "err", err)
		return
	}
	l.st.LastBalance = time.Now()
}

func (l *Loop) publish() {
	v := l.view
	snap := Snapshot{
		Updated: time.Now(), Mode: l.cfg.Version, DryRun: l.cfg.DryRun,
		Session: v.Session, Equity: v.Equity, Cash: v.Cash, Tradable: v.Tradable,
		Target: v.Target, TMin: v.TMin, Margin: l.margin(), MarginOverride: l.st.MarginOverride,
		NActive: v.NActive, Pool: v.Pool, Next: v.Next,
		CircuitOpen: l.st.CircuitOpen, CircuitFailures: l.st.CircuitFailures,
		Pending: append([]string(nil), v.Pending...),
		Rows:    append([]Row(nil), v.Rows...),
		Err:     v.Err,
	}
	l.mu.Lock()
	snap.Paused = l.paused
	l.snap = snap
	l.mu.Unlock()
}

func (l *Loop) fail(err error) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	if l.cfg.CircuitMax > 0 {
		l.st.CircuitFailures++
		if l.st.CircuitFailures >= l.cfg.CircuitMax {
			if !l.st.CircuitOpen {
				l.log.Error("circuit open", "failures", l.st.CircuitFailures, "err", err)
			}
			l.st.CircuitOpen = true
		}
	}
	l.view.Err = err.Error()
	l.publish()
	if serr := state.Save(l.cfg.StateFile, l.st); serr != nil {
		l.log.Error("save state", "err", serr)
	}
	return err
}

func (l *Loop) syncOrphans(pos map[string]broker.Position) {
	var next []state.Quarantine
	for _, q := range l.st.Quarantine {
		if !held(pos, q.Symbol) || q.Reason == "orphan" {
			continue
		}
		next = append(next, q)
	}
	l.st.Quarantine = next
}

// unmanaged is every holding that is not in the active set. Those shares are
// sold. Slippage quarantine is a separate list and is cleared when the name
// is no longer active, because it is then just another outside holding.
func unmanaged(pos map[string]broker.Position, active map[string]bool) []string {
	var out []string
	for sym := range pos {
		if held(pos, sym) && !active[sym] {
			out = append(out, sym)
		}
	}
	sort.Strings(out)
	return out
}

func (l *Loop) dropQuarantine(symbols []string) {
	if len(symbols) == 0 || len(l.st.Quarantine) == 0 {
		return
	}
	drop := map[string]bool{}
	for _, s := range symbols {
		drop[s] = true
	}
	var q []state.Quarantine
	for _, item := range l.st.Quarantine {
		if !drop[item.Symbol] {
			q = append(q, item)
		}
	}
	l.st.Quarantine = q
}

func (l *Loop) dropFlat(pos map[string]broker.Position) {
	var pending []string
	for _, s := range l.st.PendingShrink {
		if held(pos, s) {
			pending = append(pending, s)
		}
	}
	l.st.PendingShrink = pending
	var q []state.Quarantine
	for _, item := range l.st.Quarantine {
		if held(pos, item.Symbol) {
			q = append(q, item)
		}
	}
	l.st.Quarantine = q
}

func (l *Loop) rows(pool []string, active map[string]bool, pos map[string]broker.Position, target float64, pending []string) []Row {
	pend := map[string]bool{}
	for _, s := range pending {
		pend[s] = true
	}
	q := l.qset()
	diffOf := map[string]float64{}
	for _, t := range l.st.Tickers {
		diffOf[t.Symbol] = t.Difference
	}
	var rows []Row
	seen := map[string]bool{}
	for _, s := range pool {
		tgt := 0.0
		if active[s] {
			tgt = target
		}
		rows = append(rows, rowFor(s, active[s], pend[s], q[s] != "", pos[s], tgt, diffOf[s]))
		seen[s] = true
	}
	var extra []string
	for s := range pos {
		if !seen[s] {
			extra = append(extra, s)
			seen[s] = true
		}
	}
	for _, s := range pending {
		if !seen[s] {
			extra = append(extra, s)
			seen[s] = true
		}
	}
	sort.Strings(extra)
	for _, s := range extra {
		rows = append(rows, rowFor(s, false, pend[s], q[s] != "", pos[s], 0, 0))
	}
	return rows
}

func rowFor(sym string, active, pend, quar bool, p broker.Position, target, diff float64) Row {
	tag := "idle"
	switch {
	case quar:
		tag = "quarantine"
	case pend:
		tag = "shrink"
	case active:
		tag = "active"
	}
	return Row{Symbol: sym, Tag: tag, Qty: p.Qty, MV: p.MarketValue, Target: target, Diff: diff}
}

func wasActive(tickers []state.Ticker) map[string]bool {
	m := map[string]bool{}
	for _, t := range tickers {
		if t.Active {
			m[t.Symbol] = true
		}
	}
	return m
}

func indexPos(list []broker.Position) map[string]broker.Position {
	m := make(map[string]broker.Position, len(list))
	for _, p := range list {
		m[p.Symbol] = p
	}
	return m
}

func held(pos map[string]broker.Position, sym string) bool {
	p, ok := pos[sym]
	return ok && math.Abs(p.Qty) > dust
}

func uniq(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, list := range [][]string{a, b} {
		for _, s := range list {
			if s == "" || seen[s] {
				continue
			}
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func reject(list []string, drop map[string]bool) []string {
	var out []string
	for _, s := range list {
		if !drop[s] {
			out = append(out, s)
		}
	}
	return out
}

func mapKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for s := range m {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func money(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }
