package tui

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// idleTickMsg drives the small idle animations: the header dot, the pulsing
// Wi-Fi signal glyphs, the pulsing selection marker and the animated scroll
// hints. It runs at a calm pace (600 ms) only while the interface is idle and
// animations are enabled. Busy screens run their own faster tick.
type idleTickMsg time.Time

// idleTickCmd schedules the next idle animation tick.
func (m *MainModel) idleTickCmd() tea.Cmd {
	return tea.Tick(600*time.Millisecond, func(time.Time) tea.Msg { return idleTickMsg(time.Now()) })
}

// updateIdleMsg handles idleTickMsg. It advances the frame counter only while
// the interface is idle and then schedules the next tick. While a busy screen
// is active (network, modules, settings apply or a confirmation dialog), the
// idle tick pauses and restarts after the busy state ends.
func (m *MainModel) updateIdleMsg(msg tea.Msg) (bool, tea.Cmd) {
	if _, ok := msg.(idleTickMsg); !ok {
		return false, nil
	}
	if !m.cfg.Interface.Animations {
		return true, nil
	}
	if m.confirm != nil || m.net.busy || m.mod.busy || m.set.applying || m.st.busy {
		return true, nil
	}
	m.frame++
	return true, m.idleTickCmd()
}
