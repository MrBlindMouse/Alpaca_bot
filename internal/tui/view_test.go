package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"alpaca-bot/internal/bot"
)

func TestFrameFitsAndScrolls(t *testing.T) {
	rows := make([]bot.Row, 50)
	for i := range rows {
		rows[i] = bot.Row{Symbol: sym(i), Tag: "active", Qty: 1.5, MV: 1200, Target: 1000, Diff: 0.2}
	}
	rows[49].Tag = "quarantine"
	m := model{
		width: 100, height: 24, screen: 1, cursor: 49,
		levels: []string{"DEBUG", "INFO", "WARN", "ERROR"}, level: 1,
		snap: bot.Snapshot{
			Mode: "PAPER", Session: "open", Equity: 16973.36, Updated: time.Date(2026, 12, 3, 5, 26, 1, 0, time.Local),
			Rows: rows, NActive: 15, Pool: 15,
		},
	}
	content := m.View().Content
	if lipgloss.Height(content) != 24 {
		t.Fatalf("height %d\n%s", lipgloss.Height(content), strip(content))
	}
	for _, line := range strings.Split(content, "\n") {
		if lipgloss.Width(line) != 100 {
			t.Fatalf("width %d: %q", lipgloss.Width(line), strip(line))
		}
	}
	plain := strip(content)
	if !strings.Contains(plain, "S49") {
		t.Fatal("selected row scrolled off")
	}
	if strings.Contains(plain, "S00") {
		t.Fatal("top row should be scrolled away")
	}
	if !strings.Contains(plain, "positions") || !strings.Contains(plain, "f w") {
		t.Fatalf("chrome missing\n%s", plain)
	}
}

func TestDashboardAndTradesAreNotRaw(t *testing.T) {
	m := model{
		width: 100, height: 28, screen: 0,
		levels: []string{"INFO"}, level: 0,
		snap: bot.Snapshot{
			Mode: "PAPER", Session: "open", Equity: 16973.36, Cash: 1200, Tradable: 16973.36,
			NActive: 15, Pool: 15, Target: 1077.67, TMin: 11, Margin: 0.10, Next: "HD",
			Updated: time.Date(2026, 12, 3, 5, 26, 1, 0, time.Local),
		},
	}
	plain := strip(m.View().Content)
	if !strings.Contains(plain, "$16,973.36") || !strings.Contains(plain, "HD") || !strings.Contains(plain, "quarantine") {
		t.Fatalf("dashboard\n%s", plain)
	}
	if strings.Contains(plain, "circuit closed") {
		t.Fatal("healthy circuit should not say closed")
	}

	m.screen = 2
	m.trades = []string{`{"ts":"2026-12-03T05:26:01Z","symbol":"LLY","side":"buy","qty":1.2,"price":100,"notional":1077.67,"intent":"rebalance_initial"}`}
	plain = strip(m.View().Content)
	if strings.Contains(plain, `"symbol"`) || !strings.Contains(plain, "LLY") || !strings.Contains(plain, "rebalance_initial") {
		t.Fatalf("trades\n%s", plain)
	}
}

func TestArrowKeysMoveScreensAndLists(t *testing.T) {
	rows := make([]bot.Row, 3)
	for i := range rows {
		rows[i] = bot.Row{Symbol: sym(i)}
	}
	m := model{
		width: 80, height: 12,
		levels: []string{"DEBUG", "INFO", "WARN", "ERROR"}, level: 1,
		snap: bot.Snapshot{Rows: rows},
	}
	m = press(t, m, tea.KeyRight)
	if m.screen != 1 || m.cursor != 0 {
		t.Fatalf("right screen=%d cursor=%d", m.screen, m.cursor)
	}
	m = press(t, m, tea.KeyDown)
	if m.cursor != 1 {
		t.Fatalf("down cursor=%d", m.cursor)
	}
	m = press(t, m, tea.KeyUp)
	if m.cursor != 0 {
		t.Fatalf("up cursor=%d", m.cursor)
	}
	m = press(t, m, tea.KeyLeft)
	m = press(t, m, tea.KeyLeft)
	if m.screen != 0 {
		t.Fatalf("left stops at dashboard, screen=%d", m.screen)
	}
	m.screen = 4
	m = press(t, m, tea.KeyRight)
	if m.screen != 5 || m.calc.field != 0 {
		t.Fatalf("right opens calculator, screen=%d field=%d", m.screen, m.calc.field)
	}
	m = press(t, m, tea.KeyRight)
	if m.screen != 5 || m.calc.field != 1 {
		t.Fatalf("right moves calc field on calc, screen=%d field=%d", m.screen, m.calc.field)
	}
	m = press(t, m, tea.KeyLeft)
	if m.calc.field != 0 {
		t.Fatalf("left moves calc field, field=%d", m.calc.field)
	}
	m = pressText(t, m, "6")
	if m.screen != 5 {
		t.Fatalf("6 stays on calc")
	}
	m = pressText(t, m, "1")
	if m.screen != 0 {
		t.Fatalf("1 jumps to dashboard from calc")
	}

	var lines []string
	for i := 0; i < 20; i++ {
		lines = append(lines, `{"ts":"2026-12-03T05:26:01Z","symbol":"`+sym(i)+`","side":"buy","qty":1,"price":1,"notional":1,"intent":"rebalance_initial"}`)
	}
	m = model{width: 80, height: 12, screen: 2, trades: lines}
	plain := strip(m.View().Content)
	if strings.Contains(plain, "S00") || !strings.Contains(plain, "S19") {
		t.Fatalf("trades should follow the newest\n%s", plain)
	}
	for i := 0; i < 20; i++ {
		m = press(t, m, tea.KeyUp)
	}
	plain = strip(m.View().Content)
	if !strings.Contains(plain, "S00") || strings.Contains(plain, "S19") {
		t.Fatalf("up should scroll to the oldest fill\n%s", plain)
	}
	m = press(t, m, tea.KeyDown)
	plain = strip(m.View().Content)
	if strings.Contains(plain, "S00") {
		t.Fatalf("down should leave the oldest fill\n%s", plain)
	}
}

func TestCalculatorUsesSizing(t *testing.T) {
	m := model{
		width: 100, height: 24, screen: 5,
		calc: calcState{
			touched: true, equity: 200, margin: 0.10, pool: 50, minNotional: 1, beta: 1.1,
			symbols: []string{"AAPL", "MSFT", "ZZ"},
		},
	}
	plain := strip(m.View().Content)
	if lipgloss.Height(m.View().Content) != 24 {
		t.Fatalf("height %d", lipgloss.Height(m.View().Content))
	}
	for _, want := range []string{"Calculator", "calc", "$11.00", "$11.20", "capped by equity", "AAPL", "file has 3 names", "cash share", "swing", "inputs above", "←→↑↓ field"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "2164") {
		t.Fatalf("small account should not fit 2164 slots\n%s", plain)
	}

	m = pressText(t, m, "+")
	if m.calc.equity != 300 {
		t.Fatalf("investment coarse step = %v", m.calc.equity)
	}
	m.calc.equity = 200
	m = pressText(t, m, ".")
	if m.calc.equity != 201 {
		t.Fatalf("investment fine step = %v", m.calc.equity)
	}
	m = pressText(t, m, ",")
	if m.calc.equity != 200 {
		t.Fatalf("investment fine step down = %v", m.calc.equity)
	}
	m = press(t, m, tea.KeyDown)
	m = pressText(t, m, "+")
	if m.calc.field != 1 || m.calc.margin != 0.11 {
		t.Fatalf("margin field=%d margin=%v", m.calc.field, m.calc.margin)
	}
	m.snap = bot.Snapshot{Tradable: 25000, Margin: 0.10, Pool: 50, NActive: 50, Target: 476.19}
	m = pressText(t, m, "r")
	plain = strip(m.View().Content)
	if m.calc.equity != 25000 || m.calc.touched {
		t.Fatalf("reset equity=%v touched=%v", m.calc.equity, m.calc.touched)
	}
	for _, want := range []string{"2164", "capped by pool", "$476.19", "$25,000.00"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q\n%s", want, plain)
		}
	}
}

func TestUSDRoundsCarry(t *testing.T) {
	if got := usd(1.995); got != "$2.00" {
		t.Fatalf("%s", got)
	}
	if got := usd(0.999); got != "$1.00" {
		t.Fatalf("%s", got)
	}
	if got := usd(-19.995); got != "-$20.00" {
		t.Fatalf("%s", got)
	}
	if got := usd(16973.36); got != "$16,973.36" {
		t.Fatalf("%s", got)
	}
}

func press(t *testing.T, m model, code rune) model {
	t.Helper()
	next, _ := m.Update(tea.KeyPressMsg{Code: code})
	got, ok := next.(model)
	if !ok {
		t.Fatalf("update returned %T", next)
	}
	return got
}

func pressText(t *testing.T, m model, text string) model {
	t.Helper()
	next, _ := m.Update(tea.KeyPressMsg{Text: text, Code: rune(text[0])})
	got, ok := next.(model)
	if !ok {
		t.Fatalf("update returned %T", next)
	}
	return got
}

func sym(i int) string { return "S" + pad2(i) }

func pad2(i int) string {
	if i < 10 {
		return "0" + itoa(i)
	}
	return itoa(i)
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b [8]byte
	n := len(b)
	for i > 0 {
		n--
		b[n] = byte('0' + i%10)
		i /= 10
	}
	return string(b[n:])
}

func strip(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b {
			j := i + 1
			for j < len(s) && s[j] != 'm' {
				j++
			}
			if j < len(s) {
				i = j
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
