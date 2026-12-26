package tui

import (
	tea "github.com/charmbracelet/bubbletea"
)

// Mouse handling for the onboarding wizard, the main interface and the error
// screen.
//
// Clicks and the scroll wheel work with the terminal mouse protocol. The
// interface does not draw its own pointer or cursor: the terminal shows its
// normal pointer and the screen stays free of an overlaid marker.

// ---- onboarding mouse ----

// updateOnboardingMouse remembers the pointer position and turns a left click
// or the wheel into the keyboard action so mouse and keyboard share one code
// path.
func (m *OnboardingModel) updateOnboardingMouse(msg tea.MouseMsg) tea.Cmd {
	ev := tea.MouseEvent(msg)
	if m.anyBusy() {
		return nil
	}
	switch ev.Button {
	case tea.MouseButtonWheelUp:
		return m.Update(tea.KeyMsg{Type: tea.KeyUp})
	case tea.MouseButtonWheelDown:
		return m.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	if ev.Action != tea.MouseActionPress || ev.Button != tea.MouseButtonLeft {
		return nil
	}
	// A left click confirms the focused row, exactly like Enter.
	return m.Update(tea.KeyMsg{Type: tea.KeyEnter})
}

// ---- main interface mouse ----

// updateMainMouse remembers the pointer position and turns clicks, wheel and
// release into keyboard actions so mouse and keyboard always share one code
// path.
func (m *MainModel) updateMainMouse(msg tea.MouseMsg) tea.Cmd {
	ev := tea.MouseEvent(msg)

	switch ev.Button {
	case tea.MouseButtonWheelUp:
		return m.mouseScroll(-1)
	case tea.MouseButtonWheelDown:
		return m.mouseScroll(1)
	}
	if ev.Action != tea.MouseActionPress || ev.Button != tea.MouseButtonLeft {
		return nil
	}
	return m.mouseClick(ev.X, ev.Y)
}

// mouseScroll moves the selection one row in the active list, like the Up and
// Down keys. Screens without a list ignore it.
func (m *MainModel) mouseScroll(dir int) tea.Cmd {
	key := tea.KeyMsg{Type: tea.KeyUp}
	if dir > 0 {
		key = tea.KeyMsg{Type: tea.KeyDown}
	}
	if m.confirm != nil {
		return m.updateConfirmKey(tea.KeyMsg{Type: tea.KeyLeft})
	}
	if !m.focusContent {
		return m.updateMenuKey(key)
	}
	switch m.activeTarget {
	case targetStorage:
		return m.updateStorageKey(key)
	case targetModules, targetModule:
		if m.mod.overlay == modOverlayNone {
			_, cmd := m.updateModulesKey(key)
			return cmd
		}
		return nil
	case targetNetwork:
		if m.net.busy {
			return nil
		}
		_, cmd := m.updateNetworkKey(key)
		return cmd
	case targetAppStore:
		_, cmd := m.updateStoreKey(key)
		return cmd
	case targetUpdates:
		_, cmd := m.updateUpdatesKey(key)
		return cmd
	case targetSettings:
		if m.set.applying || m.set.overlay != setOverlayNone {
			return nil
		}
		_, cmd := m.updateSettingsKey(key)
		return cmd
	case targetUsers:
		if m.usr.view == usersViewModules {
			return nil
		}
		_, cmd := m.updateUsersKey(key)
		return cmd
	default:
		return m.updateSimpleScreenKey(key)
	}
}

// mouseClick handles a left click at cell (x,y). Overlays are modal, so a
// click there confirms what Enter confirms.
func (m *MainModel) mouseClick(x, y int) tea.Cmd {
	w, h := m.width, m.height
	if w <= 0 || h <= 0 {
		return nil
	}
	if m.confirm != nil {
		return m.updateConfirmKey(tea.KeyMsg{Type: tea.KeyEnter})
	}
	if m.focusContent && m.activeTarget == targetAppStore && m.local.naming {
		// The module name dialog edits text; a click must not install the ISO
		// by accident.
		return nil
	}
	if m.activeOverlayOpen() {
		// Settings/modules overlays confirm with Enter.
		return m.updateContentKey(tea.KeyMsg{Type: tea.KeyEnter})
	}
	if !m.focusContent {
		sw := sidebarWidth(w)
		if w >= 72 && x < sw {
			return m.clickSidebar(y, sw, h)
		}
		return m.updateMenuKey(tea.KeyMsg{Type: tea.KeyEnter})
	}
	switch m.activeTarget {
	case targetNetwork:
		return m.clickNetwork(x, y, w, h)
	case targetStorage:
		return m.clickStorage(y, w, h)
	case targetSettings:
		return m.clickSettings(y, w, h)
	case targetModules, targetModule:
		return m.clickModules(y, w, h)
	case targetAppStore:
		return m.clickStore(y, w, h)
	case targetUsers:
		return m.clickUsers(y, w, h)
	}
	// Dashboard, System information: no clickable rows.
	return nil
}

// clickStore selects the module row under the pointer in the App Store and
// confirms it like Enter. Rows without a match confirm the current selection.
func (m *MainModel) clickStore(y, w, h int) tea.Cmd {
	if m.st.busy {
		return nil
	}
	if m.local.open {
		// The local browser is keyboard driven so a stray click cannot open or
		// install the highlighted ISO image.
		return nil
	}
	br, ok := bodyRow(y, h)
	if !ok {
		return nil
	}
	row := br - 1
	// App Store panel body: blank, status, source (1-2 lines), optional
	// error/notice/busy lines, blank, list or empty text.
	lines := 1
	if !m.st.reposTime.IsZero() || m.st.checked || m.st.checking {
		lines++
	}
	lines += len(kvLines("Source", "github.com/"+m.cfg.Store.GitHubAccount+"  -  topic: "+m.cfg.Store.GitHubTopic, 10, w, m.styles))
	if m.st.errMsg != "" {
		lines += len(m.styles.errorLines(m.st.errMsg, w))
	}
	if m.st.notice != "" {
		lines += len(wrapText(m.st.notice, w-6))
	}
	if m.st.busy {
		lines++
	}
	lines++ // blank line before the list
	if len(m.st.repos) == 0 {
		_, cmd := m.updateStoreKey(tea.KeyMsg{Type: tea.KeyEnter})
		return cmd
	}
	listSpace := len(m.st.repos)
	if listSpace > h/2 {
		listSpace = h / 2
	}
	if listSpace < 1 {
		listSpace = 1
	}
	sel := m.st.sel
	if sel < 0 {
		sel = 0
	}
	if sel >= len(m.st.repos) {
		sel = len(m.st.repos) - 1
	}
	start := windowStart(len(m.st.repos), listSpace, sel)
	scrollTop := 0
	if start > 0 {
		scrollTop = len(m.styles.scrollHint(start, 0, m.cfg.System.Language))
	}
	idx := start + (row - lines - scrollTop)
	if row >= lines+scrollTop && idx >= 0 && idx < len(m.st.repos) && idx < start+listSpace {
		m.st.sel = idx
	}
	_, cmd := m.updateStoreKey(tea.KeyMsg{Type: tea.KeyEnter})
	return cmd
}

// activeOverlayOpen reports whether a settings or module overlay is visible.
func (m *MainModel) activeOverlayOpen() bool {
	if !m.focusContent {
		return false
	}
	switch m.activeTarget {
	case targetSettings:
		return m.set.applying || m.set.overlay != setOverlayNone
	case targetModules, targetModule:
		return m.mod.busy || m.mod.overlay != modOverlayNone
	case targetUsers:
		return m.usr.overlay != usersOverlayNone
	case targetAppStore:
		return m.local.installing || m.local.naming
	}
	return false
}

// clickUsers confirms the focused entry like Enter. Module checkboxes are
// toggled with the keyboard so a click does not accidentally grant access.
func (m *MainModel) clickUsers(y, w, h int) tea.Cmd {
	if m.usr.view == usersViewModules {
		return nil
	}
	_, cmd := m.updateUsersKey(tea.KeyMsg{Type: tea.KeyEnter})
	return cmd
}

// bodyRow returns the 0-based body row for screen row y. The main layout is:
// header row 0, blank row 1, body rows 2..h-3, blank row h-2, footer row h-1.
func bodyRow(y, h int) (int, bool) {
	top, bottom := 2, h-2
	if y < top || y >= bottom {
		return 0, false
	}
	return y - top, true
}

// clickSidebar selects the menu row at screen row y and opens it.
func (m *MainModel) clickSidebar(y, sw, h int) tea.Cmd {
	br, ok := bodyRow(y, h)
	if !ok {
		return nil
	}
	bodyH := h - 4
	innerH := bodyH - 2
	// row 0 = top border, row 1 = first content row
	row := br - 1
	if row < 0 || row >= innerH {
		return nil
	}
	items := m.menuItems()
	rows := sidebarRows(items, m.cfg.System.Language)
	start := windowStart(len(rows), innerH, sidebarSelectedRow(rows, m.menuIdx))
	idx := start + row
	if idx < 0 || idx >= len(rows) || rows[idx].item < 0 {
		return nil
	}
	m.menuIdx = rows[idx].item
	m.syncPreview()
	return m.updateMenuKey(tea.KeyMsg{Type: tea.KeyEnter})
}

// clickNetwork handles clicks in the Network screen and its sub-stages.
func (m *MainModel) clickNetwork(x, y, w, h int) tea.Cmd {
	if m.net.busy {
		return nil
	}
	br, ok := bodyRow(y, h)
	if !ok {
		return nil
	}
	row := br - 1
	switch m.net.stage {
	case netScreenMain:
		// Content: blank, "Actions" title, then 4 options.
		first := 2
		if row >= first && row < first+4 {
			m.net.actionIdx = row - first
			_, cmd := m.updateNetworkKey(tea.KeyMsg{Type: tea.KeyEnter})
			return cmd
		}
		return nil
	case netScreenEthSelect:
		first := 3 // blank, title, blank
		if idx := row - first; idx >= 0 && idx < len(m.net.ethIfaces) {
			m.net.focus = idx
		}
	case netScreenWifiSelect:
		first := 3
		if idx := row - first; idx >= 0 && idx < len(m.net.wifiIfaces) {
			m.net.focus = idx
		}
	case netScreenEthMode:
		first := 6 // blank, title, blank, interface, blank, then 2 options
		if idx := row - first; idx >= 0 && idx <= 1 {
			m.net.ethMode = idx
		}
	case netScreenWifiList:
		if idx := m.wifiListRowAt(row, w, h); idx >= 0 {
			m.net.wifiSel = idx
		}
	}
	_, cmd := m.updateNetworkKey(tea.KeyMsg{Type: tea.KeyEnter})
	return cmd
}

// wifiListRowAt maps a panel content row to the visible Wi-Fi list index.
// It mirrors the line accounting of renderNetwork for netScreenWifiList.
func (m *MainModel) wifiListRowAt(row, w, h int) int {
	lang := m.cfg.System.Language
	innerW := w - sidebarWidth(w) - 4
	if w < 72 {
		innerW = w - 2
	}
	if innerW < 10 {
		innerW = 10
	}
	head := 3 // blank, title, blank
	msgLines := m.netMessageLines(innerW, lang)
	head += len(msgLines)
	if len(msgLines) > 0 {
		head++
	}
	if len(m.net.wifiNets) == 0 && m.net.errMsg == "" {
		head++
	}
	entries := len(m.net.wifiNets) + 1
	visible := (h - 4) - head
	if visible < 1 {
		visible = 1
	}
	start := windowStart(entries, visible, m.net.wifiSel)
	if row < head {
		return -1
	}
	idx := start + (row - head)
	if idx < 0 || idx >= entries {
		return -1
	}
	return idx
}

// clickStorage selects the filesystem row under the pointer. Details are
// fixed: blank, 3 kv lines, bar, status. The list sits between the "Mounted"
// header and the blank line before the details.
func (m *MainModel) clickStorage(y, w, h int) tea.Cmd {
	if m.snap == nil || len(m.snap.Filesystems) == 0 {
		return nil
	}
	br, ok := bodyRow(y, h)
	if !ok {
		return nil
	}
	row := br - 1
	filesystems := m.snap.Filesystems
	n := len(filesystems)
	bodyH := h - 4
	details := 1 + 5
	listSpace := bodyH - 1 - details
	if listSpace < 1 {
		listSpace = 1
	}
	if listSpace > n {
		listSpace = n
	}
	first := 1 // "Mounted" header
	sel := m.sto.sel
	if sel < 0 {
		sel = 0
	}
	if sel >= n {
		sel = n - 1
	}
	start := windowStart(n, listSpace, sel)
	idx := start + (row - first)
	if row >= first && row < first+listSpace && idx >= 0 && idx < n {
		m.sto.sel = idx
	}
	return nil
}

// clickSettings confirms the focused entry like Enter.
func (m *MainModel) clickSettings(y, w, h int) tea.Cmd {
	if m.set.applying {
		return nil
	}
	_, cmd := m.updateSettingsKey(tea.KeyMsg{Type: tea.KeyEnter})
	return cmd
}

// clickModules confirms the focused entry like Enter.
func (m *MainModel) clickModules(y, w, h int) tea.Cmd {
	if m.mod.busy {
		return nil
	}
	_, cmd := m.updateModulesKey(tea.KeyMsg{Type: tea.KeyEnter})
	return cmd
}

// updateErrorMouse lets the error screen be confirmed by click or wheel.
func (a *App) updateErrorMouse(msg tea.MouseMsg) tea.Cmd {
	ev := tea.MouseEvent(msg)
	switch ev.Button {
	case tea.MouseButtonWheelUp:
		a.errFocus = 0
	case tea.MouseButtonWheelDown:
		a.errFocus = 1
	}
	if ev.Action == tea.MouseActionPress && ev.Button == tea.MouseButtonLeft {
		return a.updateErrorKey(tea.KeyMsg{Type: tea.KeyEnter})
	}
	return nil
}
