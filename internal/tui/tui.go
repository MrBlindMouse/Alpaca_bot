// Package tui is the keyboard UI. Logging stays on the log file while it is attached.
package tui

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"alpaca-bot/internal/bot"
	"alpaca-bot/internal/journal"
)

type refreshMsg time.Time

type model struct {
	loop     *bot.Loop
	cancel   context.CancelFunc
	screen   int
	cursor   int
	width    int
	height   int
	snap     bot.Snapshot
	logs     []string
	trades   []string
	level    int
	levels   []string
	tradeOff int // lines above the newest fill
	logOff   int // lines above the newest log line
	calc     calcState
}

// calcState is the what-if on the calculator screen. It never writes the bot.
type calcState struct {
	touched     bool
	field       int
	equity      float64
	margin      float64
	pool        int
	minNotional float64
	beta        float64
	symbols     []string
}

func Run(ctx context.Context, loop *bot.Loop) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = loop.Run(ctx, false)
	}()
	m := model{
		loop: loop, cancel: cancel, width: 80, height: 24,
		levels: []string{"DEBUG", "INFO", "WARN", "ERROR"}, level: 1,
		snap: loop.Snapshot(),
	}
	p := tea.NewProgram(m)
	_, err := p.Run()
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
	return err
}

func (m model) Init() tea.Cmd { return refresh() }

func refresh() tea.Cmd {
	return func() tea.Msg {
		time.Sleep(500 * time.Millisecond)
		return refreshMsg(time.Now())
	}
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case refreshMsg:
		m.snap = m.loop.Snapshot()
		cfg := m.loop.Config()
		m.logs, _ = journal.Tail(cfg.LogFile, 200)
		m.trades, _ = journal.Tail(cfg.TradesFile, 200)
		if m.cursor >= len(m.snap.Rows) {
			m.cursor = len(m.snap.Rows) - 1
		}
		if m.cursor < 0 {
			m.cursor = 0
		}
		m.followLiveCalc()
		return m, refresh()
	case tea.KeyPressMsg:
		if msg.String() == "q" || msg.String() == "ctrl+c" {
			m.cancel()
			return m, tea.Quit
		}
		m.handleKey(msg)
	}
	return m, nil
}

func keepLevel(line, min string) bool {
	rank := map[string]int{"DEBUG": 0, "INFO": 1, "WARN": 2, "ERROR": 3}
	have := "INFO"
	for _, lv := range []string{"DEBUG", "INFO", "WARN", "ERROR"} {
		if strings.Contains(line, "level="+lv) {
			have = lv
		}
	}
	return rank[have] >= rank[min]
}
