package tui

import tea "charm.land/bubbletea/v2"

// hintNav is shown on every screen so controls stay predictable.
const hintNav = "←→ 1–6  q"

func (m *model) handleKey(msg tea.KeyPressMsg) {
	switch msg.String() {
	case "1", "2", "3", "4", "5", "6":
		m.gotoScreen(int(msg.String()[0] - '1'))
		return
	case "left":
		if m.screen == 5 {
			m.nudgeCalcField(-1)
			return
		}
		if m.screen > 0 {
			m.gotoScreen(m.screen - 1)
		}
		return
	case "right":
		if m.screen == 5 {
			m.nudgeCalcField(1)
			return
		}
		if m.screen < 5 {
			m.gotoScreen(m.screen + 1)
		}
		return
	case "j", "down":
		m.move(1)
		return
	case "k", "up":
		m.move(-1)
		return
	}

	switch msg.String() {
	case "+", "=":
		m.adjust(1, false)
	case "-", "_":
		m.adjust(-1, false)
	case ",":
		m.adjust(-1, true)
	case ".":
		m.adjust(1, true)
	case "[":
		m.scrollPage(-1)
	case "]":
		m.scrollPage(1)
	case "f":
		if m.screen == 1 && m.cursor < len(m.snap.Rows) {
			m.loop.Force(m.snap.Rows[m.cursor].Symbol)
		}
	case "w":
		if m.screen == 1 && m.cursor < len(m.snap.Rows) {
			m.loop.WriteOff(m.snap.Rows[m.cursor].Symbol)
		}
	case "p":
		if m.screen == 4 {
			m.loop.SetPaused(!m.loop.Paused())
		}
	case "0":
		if m.screen == 4 {
			m.loop.ClearMargin()
		}
	case "c":
		if m.screen == 4 {
			m.loop.ResetCircuit()
		}
	case "r":
		if m.screen == 5 {
			m.calc.touched = false
			m.followLiveCalc()
		}
	}
}

// adjust changes the focused value on settings, calc, or logs (level filter).
func (m *model) adjust(dir int, fine bool) {
	if dir == 0 {
		return
	}
	switch m.screen {
	case 3:
		if fine {
			return
		}
		if dir > 0 && m.level < len(m.levels)-1 {
			m.level++
		} else if dir < 0 && m.level > 0 {
			m.level--
		}
	case 4:
		step := 0.01
		if fine {
			step = 0.001
		}
		m.loop.NudgeMargin(float64(dir) * step)
	case 5:
		m.nudgeCalc(dir, fine)
	}
}

func (m *model) scrollPage(dir int) {
	if dir == 0 {
		return
	}
	page := m.listRows()
	switch m.screen {
	case 2:
		m.tradeOff = nudgeOff(m.tradeOff, dir*page, m.tradeCount(), m.listRows())
	case 3:
		m.logOff = nudgeOff(m.logOff, dir*page, m.logCount(), m.listRows())
	}
}
