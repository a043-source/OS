package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Mouse and pointer handling for the onboarding wizard, the main interface
// and the error screen.
//
// The program enables terminal mouse reporting (SGR 1006, all motion) in
// main(). The terminal then sends clicks and pointer movement as cell
// coordinates. The app draws its own pointer: a small white ball (●) placed
// over the cell under the pointer. Bubble Tea hides the terminal cursor in
// the alternate screen, so the ball is the only visible pointer inside the
// interface.
//
// A plain Linux text console (TERM=linux on tty1) does not send mouse escape
// sequences. There the program reads the mouse directly from /dev/input/mice
// (see console_mouse.go) and feeds the same mouse events into the interface,
// so the ball and clicks also work on the real PC console. Terminals with
// mouse reporting (SSH client, xterm, Konsole, Windows Terminal, ...) use the
// terminal mouse protocol as before.

// mouseState keeps the last pointer cell. The zero value means "pointer
// unknown": no ball is drawn until the terminal reports the pointer once.
type mouseState struct {
	x, y    int
	visible bool
}

// pointerBall returns the styled white ball glyph for the pointer.
func (s Styles) pointerBall() string {
	return lipgloss.NewStyle().Foreground(color("#FFFFFF")).Background(color("#000000")).Bold(true).Render("●")
}

// overlayPointer puts the pointer ball into the rendered screen lines at the
// pointer cell. lines are the full visible screen rows in order. Exactly one
// cell is replaced; every other cell stays as rendered.
func overlayPointer(lines []string, mouse mouseState, w, h int) []string {
	if !mouse.visible || w < 1 || h < 1 {
		return lines
	}
	x, y := mouse.x, mouse.y
	if x < 0 || y < 0 || x >= w || y >= h || y >= len(lines) {
		return lines
	}
	// The ball is a single white cell with a black background so it stays
	// visible on dark and light panels.
	ball := "\x1b[0;1;97;40m●\x1b[0m"
	lines[y] = overlayCellANSI(lines[y], x, ball)
	return lines
}

// firstPlainCell returns the byte offset in s of the cell at cell index idx,
// skipping ANSI escape sequences. It returns -1 when idx is past the end.
func firstPlainCell(s string, idx int) int {
	cell := 0
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			i = skipANSI(s, i)
			continue
		}
		if cell == idx {
			return i
		}
		_, size := runeAt(s, i)
		i += size
		cell++
	}
	return -1
}

// skipANSI returns the index after the escape sequence starting at i.
func skipANSI(s string, i int) int {
	if i+1 >= len(s) {
		return len(s)
	}
	if s[i+1] == '[' {
		j := i + 2
		for j < len(s) {
			c := s[j]
			if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
				return j + 1
			}
			j++
		}
		return len(s)
	}
	if s[i+1] == ']' {
		j := i + 2
		for j < len(s) {
			if s[j] == 0x07 {
				return j + 1
			}
			if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
				return j + 2
			}
			j++
		}
		return len(s)
	}
	return i + 2
}

// runeAt decodes one UTF-8 rune at s[i] and returns it with its byte length.
func runeAt(s string, i int) (rune, int) {
	c := s[i]
	if c < 0x80 {
		return rune(c), 1
	}
	for _, r := range s[i:] {
		size := 1
		switch {
		case r < 0x80:
			size = 1
		case r < 0x800:
			size = 2
		case r < 0x10000:
			size = 3
		default:
			size = 4
		}
		return r, size
	}
	return rune(c), 1
}

// overlayCellANSI replaces the cell at cell index x in one rendered line with
// the styled replacement. It preserves the escape sequences of the line.
func overlayCellANSI(line string, x int, repl string) string {
	start := firstPlainCell(line, x)
	if start < 0 {
		return line
	}
	_, size := runeAt(line, start)
	return line[:start] + repl + line[start+size:]
}

// ---- onboarding mouse ----

// updateOnboardingMouse moves the pointer ball and turns a left click or the
// wheel into the keyboard action so mouse and keyboard share one code path.
func (m *OnboardingModel) updateOnboardingMouse(msg tea.MouseMsg) tea.Cmd {
	ev := tea.MouseEvent(msg)
	m.mouse.x, m.mouse.y = ev.X, ev.Y
	m.mouse.visible = true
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

// updateMainMouse moves the pointer ball and turns clicks, wheel and release
// into keyboard actions so mouse and keyboard always share one code path.
func (m *MainModel) updateMainMouse(msg tea.MouseMsg) tea.Cmd {
	ev := tea.MouseEvent(msg)
	m.mouse.x, m.mouse.y = ev.X, ev.Y
	m.mouse.visible = true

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
	// row 0 = top border, row 1 = first item
	row := br - 1
	if row < 0 || row >= innerH {
		return nil
	}
	items := m.menuItems()
	start := windowStart(len(items), innerH, m.menuIdx)
	idx := start + row
	if idx < 0 || idx >= len(items) {
		return nil
	}
	m.menuIdx = idx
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
