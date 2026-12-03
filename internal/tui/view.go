package tui

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	tea "charm.land/bubbletea/v2"

	"alpaca-bot/internal/bot"
	"alpaca-bot/internal/journal"
	"alpaca-bot/internal/rebalance"
	"alpaca-bot/internal/universe"
)

func (m model) View() tea.View {
	w, h := m.width, m.height
	if w < 40 {
		w = 40
	}
	if h < 8 {
		h = 8
	}
	head := m.header(w)
	foot := m.footer(w)
	bodyH := h - 2
	body := fit(m.render(w, bodyH), w, bodyH)
	v := tea.NewView(head + "\n" + body + "\n" + foot)
	v.AltScreen = true
	v.WindowTitle = "alpaca-bot"
	return v
}

func (m model) render(w, h int) string {
	switch m.screen {
	case 1:
		return m.positions(w, h)
	case 2:
		return m.renderTrades(w, h)
	case 3:
		return m.renderLogs(w, h)
	case 4:
		return m.settings(w, h)
	case 5:
		return m.calculator(w, h)
	default:
		return m.dashboard(w, h)
	}
}

func (m model) header(w int) string {
	s := m.snap
	left := " alpaca-bot"
	if s.Mode != "" {
		left += "   " + s.Mode
	}
	if s.Session != "" {
		left += "   " + s.Session
	}
	if s.DryRun {
		left += "   dry-run"
	}
	if s.Paused {
		left += "   paused"
	}
	right := shortClock(s.Updated) + " "
	line := spread(left, right, w)
	style := lipgloss.NewStyle().Reverse(true)
	if s.Mode == "LIVE" && !s.DryRun {
		style = lipgloss.NewStyle().Foreground(lipgloss.Color("15")).Background(lipgloss.Color("1")).Bold(true)
	}
	return style.Render(line)
}

func (m model) footer(w int) string {
	names := []string{"dashboard", "positions", "trades", "logs", "settings", "calc"}
	var tabs []string
	for i, name := range names {
		label := " " + name + " "
		if i == m.screen {
			tabs = append(tabs, lipgloss.NewStyle().Bold(true).Underline(true).Foreground(lipgloss.Color("6")).Render(label))
		} else {
			tabs = append(tabs, dim.Render(label))
		}
	}
	left := strings.Join(tabs, "")
	right := dim.Render(m.hints() + " ")
	return spread(left, right, w)
}

func (m model) hints() string {
	var extra string
	switch m.screen {
	case 1:
		extra = "↑↓ row  f w"
	case 2:
		extra = "↑↓ scroll  [ ] page"
	case 3:
		extra = "↑↓ scroll  +/- level  [ ] page"
	case 4:
		extra = "+/- margin  , . fine  p pause  0 c"
	case 5:
		return "1–6 tab  q  ←→↑↓ field  +/-  , .  r reset"
	}
	if extra == "" {
		return hintNav
	}
	return hintNav + "  " + extra
}

func (m model) dashboard(w, h int) string {
	s := m.snap
	active, idle, shrink, quar := tally(s.Rows)
	if h < 14 || w < 56 {
		return strings.Join([]string{
			metricLine(w, "equity", usd(s.Equity), "cash", usd(s.Cash)),
			metricLine(w, "tradable", usd(s.Tradable), "active", fmt.Sprintf("%d/%d", s.NActive, s.Pool)),
			metricLine(w, "target", usd(s.Target), "margin", pct(s.Margin)),
			metricLine(w, "next", dash(s.Next), "circuit", circuitText(s)),
			m.errLine(w),
		}, "\n")
	}
	n := 4
	if w < 92 {
		n = 2
	}
	stats := [][2]string{
		{"equity", usd(s.Equity)},
		{"cash", usd(s.Cash)},
		{"tradable", usd(s.Tradable)},
		{"active", fmt.Sprintf("%d / %d", s.NActive, s.Pool)},
		{"target", usd(s.Target)},
		{"min slice", usd(s.TMin)},
		{"margin", pct(s.Margin)},
		{"next", dash(s.Next)},
	}
	var blocks []string
	if m.snap.Err != "" {
		blocks = append(blocks, errStyle.Render(padClip(" "+m.snap.Err, w)))
	}
	blocks = append(blocks, cardRow(w, n, stats[:4]))
	blocks = append(blocks, cardRow(w, n, stats[4:]))
	book := fmt.Sprintf("%d active   %d idle   %d shrink   %d quarantine", active, idle, shrink, quar)
	detail := []string{
		columns(w-4,
			labeled("session", dash(s.Session)),
			labeled("circuit", circuitLabel(s)),
		),
		columns(w-4,
			labeled("shrink", joinLimit(s.Pending, 4)),
			labeled("updated", dash(shortClock(s.Updated))),
		),
		padClip(labeled("book", book), w-4),
		padClip(labeled("mode", modeText(s)), w-4),
	}
	blocks = append(blocks, panel(w, strings.Join(detail, "\n")))
	return strings.Join(blocks, "\n")
}

func (m model) positions(w, h int) string {
	rows := m.snap.Rows
	if len(rows) == 0 {
		return dim.Render("  No positions yet.")
	}
	head := padClip(posHead(w), w)
	rule := strings.Repeat("─", w)
	view := h - 2
	if view < 1 {
		view = 1
	}
	cur := m.cursor
	if cur >= len(rows) {
		cur = len(rows) - 1
	}
	if cur < 0 {
		cur = 0
	}
	start, end := window(len(rows), view, cur)
	lines := []string{faint.Render(head), dim.Render(rule)}
	// The rule is a second line; the range hint replaces nothing if it fits on the header.
	if w >= 72 {
		hint := fmt.Sprintf("%d–%d of %d", start+1, end, len(rows))
		lines[0] = spread(faint.Render(posHead(w)), dim.Render(hint), w)
	}
	for i := start; i < end; i++ {
		lines = append(lines, posLine(rows[i], w, i == cur))
	}
	return strings.Join(lines, "\n")
}

func posHead(w int) string {
	if w < 72 {
		return " symbol    set            value      diff"
	}
	return fmt.Sprintf(posWide, "symbol", "set", "qty", "value", "target", "diff")
}

func posLine(row bot.Row, w int, selected bool) string {
	diff := "—"
	if row.Target > 0 {
		diff = fmt.Sprintf("%+.1f%%", row.Diff*100)
	}
	var line string
	if w < 72 {
		line = fmt.Sprintf(" %-8s  %-11s  %12s  %8s", cut(row.Symbol, 8), row.Tag, usd(row.MV), diff)
	} else {
		line = fmt.Sprintf(posWide, cut(row.Symbol, 8), row.Tag, qty(row.Qty), usd(row.MV), usdOrDash(row.Target), diff)
	}
	line = padClip(line, w)
	if selected {
		return sel.Render(line)
	}
	return colorDiff(line, row)
}

const posWide = " %-8s %-11s %10s %12s %12s %8s"

func colorDiff(line string, row bot.Row) string {
	tag := dim.Render(row.Tag)
	switch row.Tag {
	case "active":
		tag = okStyle.Render(row.Tag)
	case "shrink":
		tag = warnStyle.Render(row.Tag)
	case "quarantine":
		tag = errStyle.Render(row.Tag)
	}
	// Recolor only the tag word so the numeric columns stay aligned.
	return strings.Replace(line, row.Tag, tag, 1)
}

func (m model) renderTrades(w, h int) string {
	var recs []journal.Trade
	var sum float64
	for _, line := range m.trades {
		var rec journal.Trade
		if json.Unmarshal([]byte(line), &rec) != nil || rec.Symbol == "" {
			continue
		}
		recs = append(recs, rec)
		sum += rec.Notional
	}
	if len(recs) == 0 {
		return dim.Render("  No fills yet.")
	}
	head := padClip(fmt.Sprintf(" %d fills    %s", len(recs), usd(sum)), w)
	rule := strings.Repeat("─", w)
	bodyH := h - 2
	if bodyH < 1 {
		bodyH = 1
	}
	start, end := sliceWindow(len(recs), bodyH, m.tradeOff)
	lines := []string{head, dim.Render(rule)}
	for _, rec := range recs[start:end] {
		side := strings.ToUpper(rec.Side)
		text := fmt.Sprintf(" %s  %-4s  %-6s  %10s  %12s  %s",
			shortClock(rec.TS), side, cut(rec.Symbol, 6), qty(rec.Qty), usd(rec.Notional), rec.Intent)
		text = padClip(text, w)
		switch rec.Side {
		case "buy":
			text = strings.Replace(text, side, okStyle.Render(side), 1)
		case "sell":
			text = strings.Replace(text, side, errStyle.Render(side), 1)
		}
		lines = append(lines, text)
	}
	return strings.Join(lines, "\n")
}

func (m model) renderLogs(w, h int) string {
	min := "INFO"
	if m.level >= 0 && m.level < len(m.levels) {
		min = m.levels[m.level]
	}
	var kept []string
	for _, line := range m.logs {
		if keepLevel(line, min) {
			kept = append(kept, line)
		}
	}
	head := spread(" logs", dim.Render("level ≥ "+min+" "), w)
	if len(kept) == 0 {
		return head + "\n" + dim.Render("  Nothing at this level.")
	}
	bodyH := h - 2
	if bodyH < 1 {
		bodyH = 1
	}
	start, end := sliceWindow(len(kept), bodyH, m.logOff)
	lines := []string{head, dim.Render(strings.Repeat("─", w))}
	for _, line := range kept[start:end] {
		lines = append(lines, padClip(formatLog(line), w))
	}
	return strings.Join(lines, "\n")
}

func formatLog(line string) string {
	kv := parseKV(line)
	msg := kv["msg"]
	if msg == "" {
		return line
	}
	lvl := kv["level"]
	if lvl == "" {
		lvl = "INFO"
	}
	badge := fmt.Sprintf("%-5s", lvl)
	switch strings.ToUpper(lvl) {
	case "ERROR":
		badge = errStyle.Render(badge)
	case "WARN", "WARNING":
		badge = warnStyle.Render(badge)
	case "DEBUG":
		badge = dim.Render(badge)
	default:
		badge = faint.Render(badge)
	}
	var rest []string
	for _, key := range []string{"symbol", "side", "notional", "err", "reason", "session"} {
		if v := kv[key]; v != "" {
			rest = append(rest, key+"="+v)
		}
	}
	trail := ""
	if len(rest) > 0 {
		trail = "  " + dim.Render(strings.Join(rest, " "))
	}
	return " " + shortClockStr(kv["time"]) + "  " + badge + "  " + msg + trail
}

func (m model) settings(w, h int) string {
	s := m.snap
	cfg := m.loop.Config()
	over := ""
	if s.MarginOverride {
		over = "  override"
	}
	run := "running"
	if s.Paused {
		run = "paused"
	}
	rows := [][3]string{
		{"margin", pct(s.Margin) + over, "+/−  , .  0 clear"},
		{"loop", run, "p"},
		{"circuit", circuitText(s), "c"},
		{"universe", cfg.TickersFile, "every loop"},
		{"state", cfg.StateFile, ""},
		{"log", cfg.LogFile, ""},
		{"orders", cfg.OrdersFile, ""},
		{"mode", modeText(s) + "   " + cfg.Tick.String(), ""},
	}
	var lines []string
	for _, row := range rows {
		left := labeled(row[0], row[1])
		lines = append(lines, spread(left, dim.Render(row[2]), w-4))
	}
	note := dim.Render("Ticker file is re-read every loop. Keys above apply on the next tick.")
	body := strings.Join(lines, "\n") + "\n" + note
	if h < 14 {
		return body
	}
	return panel(w, body)
}

func (m model) errLine(w int) string {
	if m.snap.Err == "" {
		return ""
	}
	return errStyle.Render(padClip(" "+m.snap.Err, w))
}

func cardRow(width, n int, stats [][2]string) string {
	if n > len(stats) {
		n = len(stats)
	}
	if n < 1 {
		return ""
	}
	gap := 1
	inner := width - gap*(n-1)
	base := inner / n
	extra := inner % n
	var cards []string
	for i := 0; i < n; i++ {
		cw := base
		if i < extra {
			cw++
		}
		body := dim.Render(stats[i][0]) + "\n" + lipgloss.NewStyle().Bold(true).Render(stats[i][1])
		cards = append(cards, card.Width(cw).Render(body))
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, joinGaps(cards)...)
}

func joinGaps(cards []string) []string {
	if len(cards) < 2 {
		return cards
	}
	out := []string{cards[0]}
	for _, c := range cards[1:] {
		out = append(out, " ", c)
	}
	return out
}

func panel(width int, body string) string {
	return card.Width(width).Render(body)
}

func columns(width int, left, right string) string {
	if width < 20 {
		return left
	}
	half := width / 2
	return padClip(left, half) + padClip(right, width-half)
}

func labeled(k, v string) string {
	return dim.Render(fmt.Sprintf("%-10s", k)) + lipgloss.NewStyle().Bold(true).Render(v)
}

func metricLine(w int, k1, v1, k2, v2 string) string {
	return columns(w, labeled(k1, v1), labeled(k2, v2))
}

func circuitText(s bot.Snapshot) string {
	if s.CircuitOpen {
		return fmt.Sprintf("open (%d)", s.CircuitFailures)
	}
	return "ok"
}

func circuitLabel(s bot.Snapshot) string {
	text := circuitText(s)
	if s.CircuitOpen {
		return errStyle.Render(text)
	}
	return okStyle.Render(text)
}

func modeText(s bot.Snapshot) string {
	if s.DryRun {
		return s.Mode + "  dry-run"
	}
	return s.Mode
}

func tally(rows []bot.Row) (active, idle, shrink, quar int) {
	for _, row := range rows {
		switch row.Tag {
		case "active":
			active++
		case "shrink":
			shrink++
		case "quarantine":
			quar++
		default:
			idle++
		}
	}
	return
}

func window(n, view, cursor int) (start, end int) {
	if view < 1 {
		view = 1
	}
	if n == 0 {
		return 0, 0
	}
	if cursor < 0 {
		cursor = 0
	}
	if cursor >= n {
		cursor = n - 1
	}
	start = cursor - view/2
	if start < 0 {
		start = 0
	}
	end = start + view
	if end > n {
		end = n
		start = end - view
		if start < 0 {
			start = 0
		}
	}
	return start, end
}

// sliceWindow shows view items, lifted fromTail lines above the newest.
func sliceWindow(n, view, fromTail int) (start, end int) {
	if view < 1 {
		view = 1
	}
	if n == 0 {
		return 0, 0
	}
	maxTail := n - view
	if maxTail < 0 {
		maxTail = 0
	}
	if fromTail < 0 {
		fromTail = 0
	}
	if fromTail > maxTail {
		fromTail = maxTail
	}
	end = n - fromTail
	start = end - view
	if start < 0 {
		start = 0
	}
	return start, end
}

func (m *model) move(delta int) {
	switch m.screen {
	case 1:
		m.cursor += delta
		if m.cursor < 0 {
			m.cursor = 0
		}
		if n := len(m.snap.Rows); m.cursor >= n {
			if n == 0 {
				m.cursor = 0
			} else {
				m.cursor = n - 1
			}
		}
	case 2:
		m.tradeOff = nudgeOff(m.tradeOff, delta, m.tradeCount(), m.listRows())
	case 3:
		m.logOff = nudgeOff(m.logOff, delta, m.logCount(), m.listRows())
	case 5:
		m.nudgeCalcField(delta)
	}
}

const calcFields = 5

func (m *model) nudgeCalcField(delta int) {
	m.calc.field += delta
	if m.calc.field < 0 {
		m.calc.field = 0
	}
	if m.calc.field >= calcFields {
		m.calc.field = calcFields - 1
	}
}

func (m *model) gotoScreen(n int) {
	if n == m.screen {
		return
	}
	m.screen = n
	if n == 5 {
		m.followLiveCalc()
	}
}

// followLiveCalc copies the running book until the user edits the what-if.
func (m *model) followLiveCalc() {
	if m.calc.touched {
		return
	}
	eq := m.snap.Tradable
	if eq <= 0 {
		eq = m.snap.Equity
	}
	margin := m.snap.Margin
	pool := m.snap.Pool
	minN := 1.0
	beta := 1.1
	if m.loop != nil {
		cfg := m.loop.Config()
		if margin <= 0 {
			margin = cfg.Margin
		}
		if syms, err := universe.Load(cfg.TickersFile); err == nil {
			m.calc.symbols = syms
			if pool == 0 {
				pool = len(syms)
			}
		}
		if cfg.MinNotional > 0 {
			minN = cfg.MinNotional
		}
		if cfg.Beta >= 1 {
			beta = cfg.Beta
		}
	}
	if margin <= 0 {
		margin = 0.10
	}
	m.calc.equity = eq
	m.calc.margin = margin
	m.calc.pool = pool
	m.calc.minNotional = minN
	m.calc.beta = beta
}

func (m *model) nudgeCalc(steps int, fine bool) {
	m.calc.touched = true
	delta := calcStep(m.calc.field, fine)
	switch m.calc.field {
	case 0:
		m.calc.equity = clamp64(m.calc.equity+float64(steps)*delta, 0, 1e9)
	case 1:
		m.calc.margin = math.Round(clamp64(m.calc.margin+float64(steps)*delta, 0.01, 0.99)*10000) / 10000
	case 2:
		m.calc.pool = int(clamp64(float64(m.calc.pool)+float64(steps)*delta, 0, 100000))
	case 3:
		m.calc.minNotional = clamp64(m.calc.minNotional+float64(steps)*delta, 1, 1e6)
	default:
		m.calc.beta = math.Round(clamp64(m.calc.beta+float64(steps)*delta, 1, 10)*100) / 100
	}
}

func calcStep(field int, fine bool) float64 {
	if fine {
		switch field {
		case 0:
			return 1
		case 1:
			return 0.001
		case 2:
			return 1
		case 3:
			return 0.01
		default:
			return 0.01
		}
	}
	switch field {
	case 0:
		return 100
	case 1:
		return 0.01
	case 2:
		return 1
	case 3:
		return 1
	default:
		return 0.1
	}
}

func calcFieldHint(field int) string {
	switch field {
	case 0:
		return "+/− 100  , . 1"
	case 1:
		return "+/− 1  , . 0.1"
	case 2:
		return "+/− 1"
	case 3:
		return "+/− 1  , . 0.01"
	case 4:
		return "+/− 0.1  , . 0.01"
	default:
		return ""
	}
}

func calcFieldLabel(i int) string {
	switch i {
	case 0:
		return "invest ($)"
	case 1:
		return "margin (%)"
	case 2:
		return "tickers"
	case 3:
		return "min ord ($)"
	case 4:
		return "buffer (×)"
	default:
		return ""
	}
}

func calcFieldValue(c calcState, i int) string {
	switch i {
	case 0:
		return usd(c.equity)
	case 1:
		return strconv.FormatFloat(c.margin*100, 'f', 1, 64)
	case 2:
		return strconv.Itoa(c.pool)
	case 3:
		return usd(c.minNotional)
	case 4:
		return strconv.FormatFloat(c.beta, 'f', 2, 64)
	default:
		return ""
	}
}

func clamp64(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (m model) calculator(w, h int) string {
	c := m.calc
	tMin := rebalance.TMin(c.minNotional, c.margin, c.beta)
	nMax := rebalance.NMax(c.equity, tMin, c.margin)
	nAct := rebalance.NActive(c.equity, c.pool, c.margin, c.beta, c.minNotional)
	target := rebalance.BaseBalance(c.equity, nAct, c.margin)
	cashShare := c.equity - target*float64(nAct)
	capBy := "equity"
	if c.pool <= nMax {
		capBy = "pool"
	}
	results := [][2]string{
		{"min slice", usd(tMin)},
		{"slots", strconv.Itoa(nMax)},
		{"active", fmt.Sprintf("%d   capped by %s", nAct, capBy)},
		{"target", usd(target)},
		{"cash share", usd(cashShare)},
		{"swing", usd(c.margin * target)},
	}
	lines := []string{
		padClip(" Calculator", w),
		dim.Render(padClip(" inputs above · outputs below · r syncs live account", w)),
	}
	for i := 0; i < calcFields; i++ {
		left := fmt.Sprintf(" %-12s %s", calcFieldLabel(i), calcFieldValue(c, i))
		right := ""
		if i == c.field {
			right = calcFieldHint(i)
		}
		line := spread(left, dim.Render(right)+" ", w)
		if i == c.field {
			line = sel.Render(padClip(ansi.Strip(line), w))
		}
		lines = append(lines, line)
	}
	lines = append(lines, dim.Render(strings.Repeat("─", w)))
	for _, row := range results {
		lines = append(lines, padClip(fmt.Sprintf(" %-12s %s", row[0], row[1]), w))
	}
	syms := m.tickerFile()
	shown := nAct
	if shown > len(syms) {
		shown = len(syms)
	}
	names := "(none)"
	if shown > 0 {
		names = strings.Join(syms[:shown], " ")
	}
	fileNote := "no ticker file"
	if len(syms) > 0 && nAct > len(syms) {
		fileNote = fmt.Sprintf("file has %d names", len(syms))
	} else if len(syms) > nAct {
		fileNote = "next " + syms[nAct]
	} else if len(syms) > 0 {
		fileNote = "whole file fits"
	}
	lines = append(lines,
		dim.Render(strings.Repeat("─", w)),
		padClip(" "+names, w),
		dim.Render(padClip(" "+fileNote, w)),
	)
	if m.snap.Pool > 0 || m.snap.Tradable > 0 || m.snap.Equity > 0 {
		live := fmt.Sprintf(" running   tradable %s   margin %s   active %d/%d   target %s",
			usd(m.snap.Tradable), pct(m.snap.Margin), m.snap.NActive, m.snap.Pool, usd(m.snap.Target))
		lines = append(lines, dim.Render(padClip(live, w)))
	}
	if h > 0 && len(lines) > h {
		lines = lines[:h]
	}
	return strings.Join(lines, "\n")
}

func (m model) tickerFile() []string {
	if len(m.calc.symbols) > 0 {
		return m.calc.symbols
	}
	if m.loop == nil {
		return nil
	}
	syms, err := universe.Load(m.loop.Config().TickersFile)
	if err != nil {
		return nil
	}
	return syms
}

func (m model) listRows() int {
	n := m.height - 4
	if n < 1 {
		return 1
	}
	return n
}

func (m model) tradeCount() int {
	n := 0
	for _, line := range m.trades {
		var rec journal.Trade
		if json.Unmarshal([]byte(line), &rec) == nil && rec.Symbol != "" {
			n++
		}
	}
	return n
}

func (m model) logCount() int {
	min := "INFO"
	if m.level >= 0 && m.level < len(m.levels) {
		min = m.levels[m.level]
	}
	n := 0
	for _, line := range m.logs {
		if keepLevel(line, min) {
			n++
		}
	}
	return n
}

func nudgeOff(off, delta, n, view int) int {
	maxTail := n - view
	if maxTail < 0 {
		maxTail = 0
	}
	off -= delta
	if off < 0 {
		return 0
	}
	if off > maxTail {
		return maxTail
	}
	return off
}

func fit(s string, width, height int) string {
	if height < 1 {
		height = 1
	}
	lines := strings.Split(s, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for i, ln := range lines {
		lines[i] = padClip(ln, width)
	}
	for len(lines) < height {
		lines = append(lines, strings.Repeat(" ", width))
	}
	return strings.Join(lines, "\n")
}

func spread(left, right string, width int) string {
	gap := width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		return padClip(left, width)
	}
	return left + strings.Repeat(" ", gap) + right
}

func padClip(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(s) > width {
		return ansi.Truncate(s, width, "")
	}
	return s + strings.Repeat(" ", width-lipgloss.Width(s))
}

func usd(v float64) string {
	sign := ""
	if v < 0 {
		sign = "-"
		v = -v
	}
	s := strconv.FormatFloat(v, 'f', 2, 64)
	whole, frac, _ := strings.Cut(s, ".")
	n, _ := strconv.ParseInt(whole, 10, 64)
	return sign + "$" + withCommas(n) + "." + frac
}

func usdOrDash(v float64) string {
	if v <= 0 {
		return "—"
	}
	return usd(v)
}

func withCommas(n int64) string {
	s := strconv.FormatInt(n, 10)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	lead := len(s) % 3
	if lead == 0 {
		lead = 3
	}
	b.WriteString(s[:lead])
	for i := lead; i < len(s); i += 3 {
		b.WriteByte(',')
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

func pct(v float64) string { return fmt.Sprintf("%.1f%%", v*100) }

func qty(v float64) string {
	s := strconv.FormatFloat(v, 'f', 4, 64)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	if s == "" || s == "-0" {
		return "0"
	}
	return s
}

func dash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func joinLimit(ss []string, n int) string {
	if len(ss) == 0 {
		return "none"
	}
	if len(ss) <= n {
		return strings.Join(ss, " ")
	}
	return strings.Join(ss[:n], " ") + fmt.Sprintf(" +%d", len(ss)-n)
}

func shortClock(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.Format("15:04:05")
}

func shortClockStr(s string) string {
	if s == "" {
		return "        "
	}
	if i := strings.IndexByte(s, 'T'); i >= 0 {
		s = s[i+1:]
	}
	if len(s) >= 8 {
		return s[:8]
	}
	return fmt.Sprintf("%-8s", s)
}

func parseKV(line string) map[string]string {
	out := map[string]string{}
	i := 0
	for i < len(line) {
		for i < len(line) && line[i] == ' ' {
			i++
		}
		if i >= len(line) {
			break
		}
		eq := strings.IndexByte(line[i:], '=')
		if eq <= 0 {
			break
		}
		key := line[i : i+eq]
		i += eq + 1
		if i < len(line) && line[i] == '"' {
			var b strings.Builder
			i++
			for i < len(line) {
				if line[i] == '\\' && i+1 < len(line) {
					b.WriteByte(line[i+1])
					i += 2
					continue
				}
				if line[i] == '"' {
					i++
					break
				}
				b.WriteByte(line[i])
				i++
			}
			out[key] = b.String()
			continue
		}
		j := i
		for j < len(line) && line[j] != ' ' {
			j++
		}
		out[key] = line[i:j]
		i = j
	}
	return out
}

var (
	dim       = lipgloss.NewStyle().Faint(true)
	faint     = lipgloss.NewStyle().Faint(true).Foreground(lipgloss.Color("7"))
	sel       = lipgloss.NewStyle().Reverse(true)
	okStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	warnStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	errStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	card      = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("8")).Padding(0, 1)
)
