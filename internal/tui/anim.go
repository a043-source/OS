package tui

import (
	"math/rand/v2"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// idleTickMsg drives the small idle animations: the header dot, the pulsing
// Wi-Fi signal glyphs, the pulsing selection marker and the animated scroll
// hints. It runs at a calm pace (600 ms). Busy searches and waiting dialogs
// switch the tick chain to the faster busyTickMsg so spinners and loading
// bars move smoothly.
type idleTickMsg time.Time

// busyTickMsg drives the fast search and busy animations.
type busyTickMsg time.Time

const (
	idleTickInterval = 600 * time.Millisecond
	busyTickInterval = 120 * time.Millisecond

	// searchPauseMin and searchPauseMax bound the artificial pause before a
	// search result is shown. The pause keeps the search animation visible
	// even when the real search finishes in milliseconds.
	searchPauseMin = 780 * time.Millisecond
	searchPauseMax = 2800 * time.Millisecond
)

func (m *MainModel) idleTickCmd() tea.Cmd {
	return tea.Tick(idleTickInterval, func(time.Time) tea.Msg { return idleTickMsg(time.Now()) })
}

func busyTickCmd() tea.Cmd {
	return tea.Tick(busyTickInterval, func(time.Time) tea.Msg { return busyTickMsg(time.Now()) })
}

// searchPause returns a random artificial pause between searchPauseMin and
// searchPauseMax.
func searchPause() time.Duration {
	span := int64(searchPauseMax - searchPauseMin)
	return searchPauseMin + time.Duration(rand.Int64N(span+1))
}

// withSearchPause delays the result of cmd until at least one artificial
// pause has passed since the search started. When animations are disabled the
// pause is skipped because there is no animation to see.
func withSearchPause(animations bool, cmd tea.Cmd) tea.Cmd {
	if cmd == nil || !animations {
		return cmd
	}
	return func() tea.Msg {
		start := time.Now()
		msg := cmd()
		if wait := searchPause() - time.Since(start); wait > 0 {
			time.Sleep(wait)
		}
		return msg
	}
}

// busyAnimating reports whether an operation with the shared busy animation
// is running. The Network and Installed Modules screens advance the frame
// with their own faster ticks.
func (m *MainModel) busyAnimating() bool {
	if m.confirm != nil && m.confirm.busy {
		return true
	}
	if m.set.applying {
		return true
	}
	// Store and update animations only run while their screen is visible;
	// background checks must not speed up the idle animations elsewhere.
	if m.focusContent && m.activeTarget == targetAppStore && (m.st.checking || m.st.busy) {
		return true
	}
	if m.focusContent && m.activeTarget == targetUpdates && (m.upd.checking || m.upd.busy) {
		return true
	}
	if m.local.searching || m.local.scanning || m.local.installing {
		return true
	}
	if m.snap == nil && m.snapLoading && m.snapErr == nil {
		return true
	}
	return false
}

// withBusyTick adds the fast busy tick to cmd when animations are enabled, an
// animated operation is running and no fast tick chain is active yet.
func (m *MainModel) withBusyTick(cmd tea.Cmd) tea.Cmd {
	if cmd == nil || !m.cfg.Interface.Animations || m.busyTicking || !m.busyAnimating() {
		return cmd
	}
	return tea.Batch(cmd, busyTickCmd())
}

// updateIdleMsg handles the calm idle tick. While a busy animation runs it
// hands the tick chain over to the faster busy tick. Busy screens with their
// own tick keep the idle chain alive without advancing the shared frame.
func (m *MainModel) updateIdleMsg(msg tea.Msg) (bool, tea.Cmd) {
	if _, ok := msg.(idleTickMsg); !ok {
		return false, nil
	}
	if !m.cfg.Interface.Animations {
		return true, nil
	}
	if m.busyAnimating() {
		if m.busyTicking {
			return true, nil
		}
		m.busyTicking = true
		return true, busyTickCmd()
	}
	if m.confirm != nil || m.net.busy || m.mod.busy {
		return true, m.idleTickCmd()
	}
	m.frame++
	return true, m.idleTickCmd()
}

// updateBusyMsg advances the frame while a search or waiting dialog runs and
// returns to the calm idle tick when the operation finished.
func (m *MainModel) updateBusyMsg(msg tea.Msg) (bool, tea.Cmd) {
	if _, ok := msg.(busyTickMsg); !ok {
		return false, nil
	}
	if !m.cfg.Interface.Animations {
		m.busyTicking = false
		return true, nil
	}
	if !m.busyAnimating() {
		if !m.busyTicking {
			return true, nil
		}
		m.busyTicking = false
		return true, m.idleTickCmd()
	}
	m.busyTicking = true
	m.frame++
	return true, busyTickCmd()
}
