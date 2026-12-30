package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/i18n"
	"oldpc2cloud/internal/modules"
	"oldpc2cloud/internal/network"
	"oldpc2cloud/internal/system"
)

type menuTarget int

const (
	targetDashboard menuTarget = iota
	targetAppStore
	targetModules
	targetNetwork
	targetStorage
	targetSystem
	targetSettings
	targetUsers
	targetUpdates
	targetModule
	targetRestart
	targetShutdown
)

type menuItem struct {
	target   menuTarget
	label    string
	moduleID string
}

type tickMsg time.Time

type snapshotMsg struct {
	snap *system.Snapshot
	err  error
}

type ifacesMsg struct {
	ifaces []network.Interface
	err    error
}

type confirmKind int

const (
	confirmRestart confirmKind = iota
	confirmShutdown
)

type confirmState struct {
	kind confirmKind
	yes  bool
	busy bool
	done bool
	err  string
}

type powerResultMsg struct {
	kind confirmKind
	err  error
}

// ExternalSettingsChangedMsg refreshes the console after an API settings update.
type ExternalSettingsChangedMsg struct {
	Config *config.Config
}

// MainModel is the main OldPC2Cloud interface after onboarding.
type MainModel struct {
	env    Env
	cfg    *config.Config
	styles Styles

	width, height int
	now           time.Time
	loc           *time.Location
	frame         int
	busyTicking   bool

	menuIdx         int
	focusContent    bool
	activeTarget    menuTarget
	activeModuleID  string
	previewTarget   menuTarget
	previewModuleID string
	confirm         *confirmState

	snap           *system.Snapshot
	snapErr        error
	snapLoading    bool
	lastSnapStart  time.Time
	snapErrLogged  bool
	ifaces         []network.Interface
	ifacesErr      error
	ifacesLoading  bool
	lastIfaceStart time.Time
	wifiPrepareAt  time.Time
	modules        []modules.Module
	moduleIssues   []error

	dashScroll  int
	appScroll   int
	sysScroll   int
	storeScroll int

	set   settingsState
	net   networkScreenState
	mod   modulesState
	sto   storageScreenState
	st    storeState
	upd   updatesState
	usr   usersState
	local localState
}

func loadLocation(tz string) *time.Location {
	if loc, err := time.LoadLocation(tz); err == nil {
		return loc
	}
	return time.Local
}

func newMainModel(env Env, cfg *config.Config) *MainModel {
	if cfg == nil {
		cfg = config.Default()
	}
	m := &MainModel{
		env:           env,
		cfg:           cfg,
		styles:        newStyles(cfg.Interface.Theme, cfg.Interface.Accent),
		width:         100,
		height:        30,
		now:           time.Now(),
		loc:           loadLocation(cfg.System.Timezone),
		previewTarget: targetDashboard,
	}
	m.loadModules()
	m.resetUsersInputs()
	return m
}

func (m *MainModel) loadModules() {
	if m.env.Modules == nil {
		m.modules = nil
		m.moduleIssues = nil
		return
	}
	mods, issues := m.env.Modules.Scan()
	m.modules = mods
	m.moduleIssues = issues
}

func (m *MainModel) reloadModulesCmd() tea.Cmd {
	manager := m.env.Modules
	return func() tea.Msg {
		if manager == nil {
			return modulesReloadedMsg{issues: []error{errors.New("module manager is not available")}}
		}
		mods, issues := manager.Scan()
		return modulesReloadedMsg{mods: mods, issues: issues}
	}
}

func (m *MainModel) Init() tea.Cmd {
	m.snapLoading = true
	m.lastSnapStart = time.Now()
	m.ifacesLoading = true
	m.lastIfaceStart = time.Now()
	m.wifiPrepareAt = time.Now()
	cmds := []tea.Cmd{m.nextTick(), m.collectSnapshotCmd(), m.prepareNetworkCmd()}
	if m.cfg.Interface.Animations {
		cmds = append(cmds, m.idleTickCmd())
	}
	// The App Store checks GitHub right at start; the second tick runs the
	// next check every cfg.Store.CheckSeconds seconds.
	if cmd := m.startStoreCheck(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	// Record the USB drives that are already attached, so the file browser
	// opens automatically only for sticks that are plugged in later.
	if !m.env.Paths.IsAltRoot() {
		m.local.pollAt = time.Now()
		cmds = append(cmds, m.scanLocalPlacesCmd(true))
	}
	return tea.Batch(cmds...)
}

func (m *MainModel) fetchIfacesCmd() tea.Cmd {
	svc := m.env.Network
	return func() tea.Msg {
		if svc == nil {
			return ifacesMsg{err: errors.New("network service is not available")}
		}
		ifaces, err := svc.Interfaces(context.Background())
		return ifacesMsg{ifaces: ifaces, err: err}
	}
}

// hasWifiInterface reports whether the last interface refresh listed a Wi-Fi
// adapter.
func (m *MainModel) hasWifiInterface() bool {
	for _, iface := range m.ifaces {
		if iface.Type == "wifi" {
			return true
		}
	}
	return false
}

// prepareNetworkCmd brings the Wi-Fi hardware up (driver module, rfkill,
// radio switch, NetworkManager) before reading the interface list. Without
// this the first boot shows no usable Wi-Fi until the Network or Settings
// screen is opened, because only that screen ran the preparation.
func (m *MainModel) prepareNetworkCmd() tea.Cmd {
	svc := m.env.Network
	return func() tea.Msg {
		if svc == nil {
			return ifacesMsg{err: errors.New("network service is not available")}
		}
		ctx := context.Background()
		if m.cfg.Network.WifiEnabled {
			svc.PrepareWifi(ctx)
		}
		ifaces, err := svc.Interfaces(ctx)
		return ifacesMsg{ifaces: ifaces, err: err}
	}
}

func (m *MainModel) nextTick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m *MainModel) collectSnapshotCmd() tea.Cmd {
	collector := m.env.Collector
	showVirtual := m.cfg.Storage.ShowVirtualFilesystems
	return func() tea.Msg {
		if collector == nil {
			return snapshotMsg{err: errors.New("system statistics collector is not available")}
		}
		snap, err := collector.Collect(showVirtual)
		return snapshotMsg{snap: snap, err: err}
	}
}

func (m *MainModel) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case ExternalSettingsChangedMsg:
		m.applyExternalConfig(msg.Config)
		return nil

	case tea.WindowSizeMsg:
		w, h := safeSize(msg.Width, msg.Height)
		m.width, m.height = w, h
		m.resizeSettingsInput()
		m.resizeNetworkInputs()
		m.resizeUsersInputs()
		return nil

	case tickMsg:
		m.now = time.Time(msg)
		m.frame++
		var cmds []tea.Cmd
		interval := time.Duration(m.cfg.Interface.RefreshIntervalSeconds) * time.Second
		if interval < time.Second {
			interval = time.Second
		}
		due := func(last time.Time) bool {
			return last.IsZero() || time.Since(last) >= interval-100*time.Millisecond
		}
		if !m.snapLoading && due(m.lastSnapStart) {
			m.snapLoading = true
			m.lastSnapStart = time.Now()
			cmds = append(cmds, m.collectSnapshotCmd())
		}
		if !m.ifacesLoading && due(m.lastIfaceStart) {
			m.ifacesLoading = true
			m.lastIfaceStart = time.Now()
			// Keep trying to bring Wi-Fi up after boot until an adapter is listed.
			if !m.hasWifiInterface() && (m.wifiPrepareAt.IsZero() || time.Since(m.wifiPrepareAt) >= 10*time.Second) {
				m.wifiPrepareAt = time.Now()
				cmds = append(cmds, m.prepareNetworkCmd())
			} else {
				cmds = append(cmds, m.fetchIfacesCmd())
			}
		}
		if m.storeDue() {
			if cmd := m.startStoreCheck(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		if m.localPollDue() {
			m.local.pollAt = time.Now()
			cmds = append(cmds, m.scanLocalPlacesCmd(true))
		}
		if cmd := m.updatesTick(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		cmds = append(cmds, m.nextTick())
		return tea.Batch(cmds...)

	case snapshotMsg:
		m.snapLoading = false
		if msg.err != nil {
			m.snap = nil
			m.snapErr = msg.err
			if !m.snapErrLogged {
				m.env.logger().Warn("system statistics refresh failed", "error", msg.err.Error())
				m.snapErrLogged = true
			}
		} else {
			m.snap = msg.snap
			m.snapErr = nil
			m.snapErrLogged = false
		}
		return nil

	case ifacesMsg:
		m.ifacesLoading = false
		if msg.err != nil {
			m.ifaces = nil
			m.ifacesErr = msg.err
		} else {
			m.ifaces = msg.ifaces
			m.ifacesErr = nil
		}
		return nil

	case powerResultMsg:
		if m.confirm == nil || m.confirm.kind != msg.kind {
			return nil
		}

		m.confirm.busy = false
		if msg.err != nil {
			m.confirm.err = msg.err.Error()
			m.confirm.done = false
			m.env.logger().Warn("power action failed", "error", msg.err.Error())
			return nil
		}
		m.confirm.err = ""
		m.confirm.done = true
		return nil

	case tea.MouseMsg:
		return m.updateMainMouse(msg)

	case tea.KeyMsg:
		if m.confirm != nil {
			return m.updateConfirmKey(msg)
		}
		if m.focusContent {
			return m.updateContentKey(msg)
		}
		return m.updateMenuKey(msg)
	}

	if handled, cmd := m.updateIdleMsg(msg); handled {
		return cmd
	}
	if handled, cmd := m.updateBusyMsg(msg); handled {
		return cmd
	}
	if handled, cmd := m.updateStoreMsg(msg); handled {
		return cmd
	}
	if handled, cmd := m.updateLocalMsg(msg); handled {
		return cmd
	}
	if handled, cmd := m.updateUpdatesMsg(msg); handled {
		return cmd
	}
	if handled, cmd := m.updateModulesMsg(msg); handled {
		return cmd
	}
	if handled, cmd := m.updateNetworkMsg(msg); handled {
		return cmd
	}
	if handled, cmd := m.updateSettingsMsg(msg); handled {
		return cmd
	}
	return nil
}

func (m *MainModel) applyExternalConfig(cfg *config.Config) {
	if cfg == nil {
		return
	}
	m.cfg = cfg.Clone()
	m.styles = newStyles(cfg.Interface.Theme, cfg.Interface.Accent)
	m.loc = loadLocation(cfg.System.Timezone)
	m.env.applyRuntimeConfig(cfg)
	if !m.set.dirty && m.set.draft != nil {
		m.set.draft = cfg.Clone()
	}
}

// ---------- menu ----------

func (m *MainModel) menuItems() []menuItem {
	lang := m.cfg.System.Language
	items := []menuItem{
		{target: targetDashboard, label: i18n.T(lang, "Dashboard", "Dashboard")},
		{target: targetAppStore, label: i18n.T(lang, "App Store", "App Store")},
		{target: targetModules, label: i18n.T(lang, "Installed Modules", "Module")},
		{target: targetNetwork, label: i18n.T(lang, "Network", "Netzwerk")},
		{target: targetStorage, label: i18n.T(lang, "Storage", "Speicher")},
		{target: targetSystem, label: i18n.T(lang, "System Information", "Systeminfo")},
		{target: targetSettings, label: i18n.T(lang, "Settings", "Einstellungen")},
		{target: targetUsers, label: i18n.T(lang, "User Management", "Benutzerverwaltung")},
	}
	for _, mod := range m.modules {
		items = append(items, menuItem{target: targetModule, label: mod.Name, moduleID: mod.ID})
	}
	items = append(items,
		menuItem{target: targetUpdates, label: i18n.T(lang, "Updates", "Aktualisierungen")},
		menuItem{target: targetRestart, label: i18n.T(lang, "Restart", "Neu starten")},
		menuItem{target: targetShutdown, label: i18n.T(lang, "Shutdown", "Herunterfahren")},
	)
	return items
}

func (m *MainModel) selectedItem() menuItem {
	items := m.menuItems()
	if m.menuIdx < 0 {
		m.menuIdx = 0
	}
	if m.menuIdx >= len(items) {
		m.menuIdx = len(items) - 1
	}
	if m.menuIdx < 0 {
		return menuItem{target: targetDashboard}
	}
	return items[m.menuIdx]
}

func (m *MainModel) syncPreview() {
	it := m.selectedItem()
	if isScreenTarget(it.target) {
		m.previewTarget = it.target
		m.previewModuleID = it.moduleID
	}
}

func isScreenTarget(t menuTarget) bool {
	return t != targetRestart && t != targetShutdown
}

func (m *MainModel) clampAfterModulesChanged() {
	items := m.menuItems()
	if m.menuIdx >= len(items) {
		m.menuIdx = len(items) - 1
	}
	if m.menuIdx < 0 {
		m.menuIdx = 0
	}
	if m.previewTarget == targetModule && !m.moduleExists(m.previewModuleID) {
		m.previewTarget = targetModules
		m.previewModuleID = ""
	}
	if m.focusContent && m.activeTarget == targetModule && !m.moduleExists(m.activeModuleID) {
		m.leaveContent()
	}
	m.syncPreview()
}

func (m *MainModel) moduleExists(id string) bool {
	if id == "" {
		return false
	}
	for _, mod := range m.modules {
		if mod.ID == id {
			return true
		}
	}
	return false
}

func (m *MainModel) updateMenuKey(msg tea.KeyMsg) tea.Cmd {
	items := m.menuItems()
	if len(items) == 0 {
		return nil
	}
	switch msg.String() {
	case "up", "k":
		m.menuIdx = (m.menuIdx - 1 + len(items)) % len(items)
		m.syncPreview()
	case "down", "j":
		m.menuIdx = (m.menuIdx + 1) % len(items)
		m.syncPreview()
	case "enter":
		it := m.selectedItem()
		switch it.target {
		case targetRestart:
			m.confirm = &confirmState{kind: confirmRestart}
			return nil
		case targetShutdown:
			m.confirm = &confirmState{kind: confirmShutdown}
			return nil
		default:
			return m.openContent(it)
		}
	}
	return nil
}

func (m *MainModel) openContent(it menuItem) tea.Cmd {
	m.focusContent = true
	m.activeTarget = it.target
	m.activeModuleID = it.moduleID
	switch it.target {
	case targetSettings:
		m.initSettingsState()
		return nil
	case targetUsers:
		return m.initUsersState()
	case targetUpdates:
		return m.initUpdatesState()
	case targetNetwork:
		return m.initNetworkState()
	case targetModules, targetModule:
		return m.initModulesState(it.target == targetModule, it.moduleID)
	case targetStorage:
		m.initStorageState()
		return nil
	case targetDashboard:
		m.dashScroll = 0
	case targetAppStore:
		m.appScroll = 0
	case targetSystem:
		m.sysScroll = 0
	}
	return nil
}

func (m *MainModel) leaveContent() {
	m.focusContent = false
	m.activeModuleID = ""
	m.cancelLocalSearch()
	m.local.scanning = false
	m.local.open = false
	m.local.naming = false
	m.local.installing = false
	// If an overlay-owned operation is in flight it refuses to leave; this is
	// only called after the active screen allowed it.
	m.clampAfterModulesChanged()
	m.syncPreview()
}

func (m *MainModel) updateContentKey(msg tea.KeyMsg) tea.Cmd {
	key := msg.String()
	switch m.activeTarget {
	case targetSettings:
		back, cmd := m.updateSettingsKey(msg)
		if back {
			m.leaveContent()
		}
		return cmd
	case targetUsers:
		back, cmd := m.updateUsersKey(msg)
		if back {
			m.leaveContent()
		}
		return cmd
	case targetNetwork:
		back, cmd := m.updateNetworkKey(msg)
		if back {
			m.leaveContent()
		}
		return cmd
	case targetModules, targetModule:
		back, cmd := m.updateModulesKey(msg)
		if back {
			m.leaveContent()
		}
		return cmd
	case targetStorage:
		if key == "esc" || key == "backspace" {
			m.leaveContent()
			return nil
		}
		return m.updateStorageKey(msg)
	case targetAppStore:
		back, cmd := m.updateStoreKey(msg)
		if back {
			m.leaveContent()
		}
		return cmd
	case targetUpdates:
		back, cmd := m.updateUpdatesKey(msg)
		if back {
			m.leaveContent()
		}
		return cmd
	case targetDashboard, targetSystem:
		return m.updateSimpleScreenKey(msg)
	}
	if key == "esc" || key == "backspace" {
		m.leaveContent()
	}
	return nil
}

func (m *MainModel) simpleScrollPtr(target menuTarget) *int {
	switch target {
	case targetDashboard:
		return &m.dashScroll
	case targetAppStore:
		return &m.appScroll
	case targetSystem:
		return &m.sysScroll
	}
	return nil
}

func (m *MainModel) updateSimpleScreenKey(msg tea.KeyMsg) tea.Cmd {
	key := msg.String()
	ptr := m.simpleScrollPtr(m.activeTarget)
	switch key {
	case "esc", "backspace":
		m.leaveContent()
	case "up", "k":
		if ptr != nil && *ptr > 0 {
			*ptr--
		}
	case "down", "j":
		if ptr != nil {
			*ptr++
		}
	case "pgup":
		if ptr != nil {
			*ptr -= 5
			if *ptr < 0 {
				*ptr = 0
			}
		}
	case "pgdown":
		if ptr != nil {
			*ptr += 5
		}
	}
	return nil
}

// ---------- restart / shutdown confirmation ----------

func (m *MainModel) updateConfirmKey(msg tea.KeyMsg) tea.Cmd {
	c := m.confirm
	if c == nil {
		return nil
	}
	key := msg.String()
	if c.busy || c.done {
		return nil
	}
	switch key {
	case "left", "right", "up", "down", "tab", "shift+tab":
		c.yes = !c.yes
		c.err = ""
	case "esc":
		m.confirm = nil
	case "enter":
		if !c.yes {
			m.confirm = nil
			return nil
		}
		c.busy = true
		c.err = ""
		kind := c.kind
		manager := m.env.System
		return func() tea.Msg {
			if manager == nil {
				return powerResultMsg{kind: kind, err: errors.New("system service is not available")}
			}
			var err error
			if kind == confirmRestart {
				err = manager.Reboot(context.Background())
			} else {
				err = manager.PowerOff(context.Background())
			}
			return powerResultMsg{kind: kind, err: err}
		}
	}
	return nil
}

// confirmOverlay renders the restart/shutdown modal over the whole body area.
func (m *MainModel) confirmOverlay(w, bodyH int, lang string) string {
	c := m.confirm
	if c == nil {
		return m.styles.centeredPanel("", "", w, bodyH, 60)
	}
	s := m.styles
	boxW := w - 8
	if boxW > 66 {
		boxW = 66
	}
	if boxW < 28 {
		boxW = w - 4
	}
	textW := boxW - 8
	if textW < 16 {
		textW = 16
	}
	var lines []string
	switch c.kind {
	case confirmRestart:
		lines = append(lines, s.bold().Render(i18n.T(lang, "Restart the server?", "Server neu starten?")))
		lines = append(lines, "")
		if c.done {
			lines = append(lines, s.accentBold().Render(i18n.T(lang, "Restart requested. Waiting for systemd...", "Neustart angefordert. Warte auf systemd...")))
			lines = append(lines, "", s.muted().Render(i18n.T(lang, "The console will return after the reboot.", "Die Konsole erscheint nach dem Neustart wieder.")))
			return s.centeredPanel(i18n.T(lang, "Restart", "Neu starten"), strings.Join(lines, "\n"), w, bodyH, boxW)
		}
		if c.busy {
			anim := m.cfg.Interface.Animations
			lines = append(lines, s.accentBold().Render(spinnerText(m.frame, anim)+" "+i18n.T(lang, "Asking systemd to reboot...", "systemd wird zum Neustart aufgefordert...")))
			lines = append(lines, "", "  "+s.searchBar(m.frame, textW, anim))
			return s.centeredPanel(i18n.T(lang, "Restart", "Neu starten"), strings.Join(lines, "\n"), w, bodyH, boxW)
		}
		for _, l := range wrapText(i18n.T(lang, "All running services will be stopped and the server will restart. This console will disconnect.", "Alle laufenden Dienste werden beendet und der Server startet neu. Diese Konsole wird getrennt."), textW) {
			lines = append(lines, s.text().Render(l))
		}
	case confirmShutdown:
		lines = append(lines, s.bold().Render(i18n.T(lang, "Shut down the server?", "Server herunterfahren?")))
		lines = append(lines, "")
		if c.done {
			lines = append(lines, s.accentBold().Render(i18n.T(lang, "Shutdown requested. Waiting for systemd...", "Herunterfahren angefordert. Warte auf systemd...")))
			lines = append(lines, "", s.muted().Render(i18n.T(lang, "It is now safe to turn off the power once the screen goes blank.", "Sobald der Bildschirm dunkel wird, kann die Stromversorgung sicher ausgeschaltet werden.")))
			return s.centeredPanel(i18n.T(lang, "Shutdown", "Herunterfahren"), strings.Join(lines, "\n"), w, bodyH, boxW)
		}
		if c.busy {
			anim := m.cfg.Interface.Animations
			lines = append(lines, s.accentBold().Render(spinnerText(m.frame, anim)+" "+i18n.T(lang, "Asking systemd to power off...", "systemd wird zum Herunterfahren aufgefordert...")))
			lines = append(lines, "", "  "+s.searchBar(m.frame, textW, anim))
			return s.centeredPanel(i18n.T(lang, "Shutdown", "Herunterfahren"), strings.Join(lines, "\n"), w, bodyH, boxW)
		}
		for _, l := range wrapText(i18n.T(lang, "All running services will be stopped and the server will power off. Press the power button to start it again.", "Alle laufenden Dienste werden beendet und der Server fährt herunter. Drücke den Einschaltknopf, um ihn wieder zu starten."), textW) {
			lines = append(lines, s.text().Render(l))
		}
	}
	if c.err != "" {
		lines = append(lines, "")
		lines = append(lines, s.errorLines(i18n.T(lang, "The request failed: ", "Die Anfrage ist fehlgeschlagen: ")+c.err, textW)...)
	}
	lines = append(lines, "")
	optW := boxW - 6
	noLabel := i18n.T(lang, "No, cancel", "Nein, abbrechen")
	yesLabel := i18n.T(lang, "Yes, restart now", "Ja, jetzt neu starten")
	if c.kind == confirmShutdown {
		yesLabel = i18n.T(lang, "Yes, shut down now", "Ja, jetzt herunterfahren")
	}
	lines = append(lines,
		s.option(noLabel, !c.yes, true, optW),
		s.option(yesLabel, c.yes, true, optW),
		"",
		s.muted().Render("← → "+i18n.T(lang, "Choose", "Auswählen")+"   Enter "+i18n.T(lang, "Confirm", "Bestätigen")+"   Esc "+i18n.T(lang, "Cancel", "Abbrechen")),
	)
	title := i18n.T(lang, "Confirm restart", "Neustart bestätigen")
	if c.kind == confirmShutdown {
		title = i18n.T(lang, "Confirm shutdown", "Herunterfahren bestätigen")
	}
	return s.centeredPanel(title, strings.Join(lines, "\n"), w, bodyH, boxW)
}

// ---------- View ----------

func sidebarWidth(w int) int {
	switch {
	case w >= 110:
		return 28
	case w >= 90:
		return 26
	default:
		return 22
	}
}

func (m *MainModel) View(w, h int) string {
	w, h = safeSize(w, h)
	if w != m.width || h != m.height {
		m.width, m.height = w, h
		m.resizeSettingsInput()
		m.resizeNetworkInputs()
		m.resizeUsersInputs()
	}
	s := m.styles
	lang := m.cfg.System.Language
	bodyH := bodyHeight(h)

	header := m.viewHeader(w, lang)
	footer := s.footerBar(m.footerHints(lang), w)

	var bodyLines []string
	switch {
	case m.confirm != nil:
		bodyLines = strings.Split(m.confirmOverlay(w, bodyH, lang), "\n")
	case m.focusContent:
		if overlay, ok := m.activeOverlay(w, bodyH, lang); ok {
			bodyLines = strings.Split(overlay, "\n")
		} else if w >= 72 {
			sw := sidebarWidth(w)
			cw := w - sw - 2
			side := strings.Split(m.viewSidebar(sw, bodyH, lang), "\n")
			content := strings.Split(m.viewActivePanel(cw, bodyH, lang), "\n")
			for i := 0; i < bodyH; i++ {
				a, b := "", ""
				if i < len(side) {
					a = side[i]
				}
				if i < len(content) {
					b = content[i]
				}
				bodyLines = append(bodyLines, a+s.bgSpace(2)+b)
			}
		} else {
			bodyLines = strings.Split(m.viewActivePanel(w, bodyH, lang), "\n")
		}
	default:
		if w >= 72 {
			sw := sidebarWidth(w)
			cw := w - sw - 2
			side := strings.Split(m.viewSidebar(sw, bodyH, lang), "\n")
			content := strings.Split(m.viewPreviewPanel(cw, bodyH, lang), "\n")
			for i := 0; i < bodyH; i++ {
				a, b := "", ""
				if i < len(side) {
					a = side[i]
				}
				if i < len(content) {
					b = content[i]
				}
				bodyLines = append(bodyLines, a+s.bgSpace(2)+b)
			}
		} else {
			bodyLines = strings.Split(m.viewSidebar(w, bodyH, lang), "\n")
		}
	}

	lines := make([]string, 0, h)
	lines = append(lines, header, s.bgSpace(w))
	lines = append(lines, bodyLines...)
	lines = append(lines, s.bgSpace(w), footer)
	if len(lines) < h {
		for len(lines) < h {
			lines = append(lines, s.bgSpace(w))
		}
	} else if len(lines) > h {
		lines = lines[:h]
	}
	return strings.Join(lines, "\n")
}

func (m *MainModel) viewHeader(w int, lang string) string {
	s := m.styles
	left := s.pill("OLDPC2CLOUD") + " " + s.bold().Render(m.cfg.System.Hostname)
	if m.cfg.Interface.Animations {
		left += " " + s.pulseGlyph("·", m.frame)
	}
	var rightParts []string
	if m.cfg.Interface.ShowSystemStats {
		cpu := "--"
		ram := "--"
		if m.snap != nil {
			cpu = fmt.Sprintf("%.0f%%", m.snap.CPUPercent)
			ram = fmt.Sprintf("%.0f%%", m.snap.Memory.UsedPercent)
		}
		rightParts = append(rightParts, s.statChip("CPU", cpu), s.statChip("RAM", ram))
	}
	if m.cfg.Interface.ShowClock {
		clock := m.now.In(m.loc).Format("2006-01-02 15:04:05")
		rightParts = append(rightParts, s.bold().Render(clock))
	}
	right := strings.Join(rightParts, " ")
	return s.topBar(left, right, w)
}

// sidebarRow is one line of the sidebar: either a group heading, a blank
// spacer or a menu item with its index in menuItems().
type sidebarRow struct {
	heading string
	item    int
}

// sidebarRows builds the grouped sidebar layout. Menu items keep their order
// and indices; headings and spacers only add visual structure.
func sidebarRows(items []menuItem, lang string) []sidebarRow {
	groupOf := func(it menuItem) string {
		switch it.target {
		case targetDashboard, targetAppStore, targetModules:
			return "overview"
		case targetNetwork, targetStorage, targetSystem, targetSettings, targetUsers:
			return "server"
		case targetModule:
			return "modules"
		default:
			return "system"
		}
	}
	labels := map[string]string{
		"overview": i18n.T(lang, "OVERVIEW", "ÜBERSICHT"),
		"server":   i18n.T(lang, "SERVER", "SERVER"),
		"modules":  i18n.T(lang, "MODULES", "MODULE"),
		"system":   i18n.T(lang, "SYSTEM", "SYSTEM"),
	}
	order := []string{"overview", "server", "modules", "system"}
	var rows []sidebarRow
	for _, group := range order {
		started := false
		for idx, it := range items {
			if groupOf(it) != group {
				continue
			}
			if !started {
				if len(rows) > 0 {
					rows = append(rows, sidebarRow{item: -1})
				}
				rows = append(rows, sidebarRow{heading: labels[group], item: -1})
				started = true
			}
			rows = append(rows, sidebarRow{item: idx})
		}
	}
	return rows
}

// sidebarSelectedRow returns the row index of the selected menu item.
func sidebarSelectedRow(rows []sidebarRow, menuIdx int) int {
	for i, row := range rows {
		if row.item == menuIdx {
			return i
		}
	}
	return 0
}

func (m *MainModel) viewSidebar(width, height int, lang string) string {
	s := m.styles
	items := m.menuItems()
	rows := sidebarRows(items, lang)
	innerW := width - 2
	innerH := height - 2
	if innerH < 1 {
		innerH = 1
	}
	start := windowStart(len(rows), innerH, sidebarSelectedRow(rows, m.menuIdx))
	var lines []string
	for i := start; i < len(rows) && i < start+innerH; i++ {
		row := rows[i]
		if row.item < 0 {
			if row.heading == "" {
				lines = append(lines, "")
			} else {
				lines = append(lines, fit(s.sidebarHeading(row.heading), innerW))
			}
			continue
		}
		selected := row.item == m.menuIdx
		label := items[row.item].label
		if selected && m.focusContent {
			lines = append(lines, s.optionSoft(label, innerW))
		} else {
			lines = append(lines, s.option(label, selected, true, innerW))
		}
	}
	return s.panel(i18n.T(lang, "Menu", "Menü"), strings.Join(lines, "\n"), width, height)
}

func (m *MainModel) contentTitle(target menuTarget, moduleID string, lang string) string {
	switch target {
	case targetDashboard:
		return i18n.T(lang, "Dashboard", "Dashboard")
	case targetAppStore:
		return i18n.T(lang, "App Store", "App Store")
	case targetModules:
		return i18n.T(lang, "Installed Modules", "Installierte Module")
	case targetModule:
		for _, mod := range m.modules {
			if mod.ID == moduleID {
				return mod.Name
			}
		}
		return i18n.T(lang, "Module", "Modul")
	case targetNetwork:
		return i18n.T(lang, "Network", "Netzwerk")
	case targetStorage:
		return i18n.T(lang, "Storage", "Speicher")
	case targetSystem:
		return i18n.T(lang, "System Information", "Systeminformationen")
	case targetSettings:
		return i18n.T(lang, "Settings", "Einstellungen")
	case targetUsers:
		return i18n.T(lang, "User Management", "Benutzerverwaltung")
	case targetUpdates:
		return i18n.T(lang, "Updates", "Aktualisierungen")
	}
	return ""
}

func (m *MainModel) viewPreviewPanel(width, height int, lang string) string {
	target := m.previewTarget
	moduleID := m.previewModuleID
	innerW, innerH := width-2, height-2
	body := m.renderScreenBody(target, moduleID, innerW, innerH, true, lang)
	return m.styles.panel(m.contentTitle(target, moduleID, lang), body, width, height)
}

func (m *MainModel) viewActivePanel(width, height int, lang string) string {
	innerW, innerH := width-2, height-2
	body := m.renderScreenBody(m.activeTarget, m.activeModuleID, innerW, innerH, false, lang)
	return m.styles.panel(m.contentTitle(m.activeTarget, m.activeModuleID, lang), body, width, height)
}

func (m *MainModel) renderScreenBody(target menuTarget, moduleID string, innerW, innerH int, preview bool, lang string) string {
	switch target {
	case targetDashboard:
		return m.renderDashboard(innerW, innerH, preview, lang)
	case targetAppStore:
		return m.renderAppStore(innerW, innerH, preview, lang)
	case targetSystem:
		return m.renderSystemInfo(innerW, innerH, preview, lang)
	case targetStorage:
		return m.renderStorage(innerW, innerH, preview, lang)
	case targetSettings:
		return m.renderSettings(innerW, innerH, preview, lang)
	case targetUsers:
		return m.renderUsers(innerW, innerH, preview, lang)
	case targetUpdates:
		return m.renderUpdates(innerW, innerH, preview, lang)
	case targetNetwork:
		return m.renderNetwork(innerW, innerH, preview, lang)
	case targetModules:
		// The Installed Modules screen switches between its list and detail
		// views in place; the detail view manages the selected module.
		if !preview && m.mod.view == modViewDetail {
			return m.renderModules(innerW, innerH, false, m.mod.selectedID, true, lang)
		}
		return m.renderModules(innerW, innerH, preview, "", false, lang)
	case targetModule:
		return m.renderModules(innerW, innerH, preview, moduleID, true, lang)
	}
	return ""
}

func (m *MainModel) activeOverlay(w, bodyH int, lang string) (string, bool) {
	if !m.focusContent {
		return "", false
	}
	switch m.activeTarget {
	case targetSettings:
		return m.settingsOverlay(w, bodyH, lang)
	case targetUsers:
		return m.usersOverlay(w, bodyH, lang)
	case targetModules, targetModule:
		return m.modulesOverlay(w, bodyH, lang)
	case targetAppStore:
		return m.storeLocalOverlay(w, bodyH, lang)
	}
	return "", false
}

func (m *MainModel) footerHints(lang string) string {
	s := m.styles
	if m.confirm != nil {
		if m.confirm.busy || m.confirm.done {
			return s.muted().Render(i18n.T(lang, "Please wait - systemd is handling the request.", "Bitte warten - systemd bearbeitet die Anfrage."))
		}
		return s.keyHints("← →|"+i18n.T(lang, "Choose", "Auswählen"), "Enter|"+i18n.T(lang, "Confirm", "Bestätigen"), "Esc|"+i18n.T(lang, "Cancel", "Abbrechen"))
	}
	if !m.focusContent {
		hints := []string{"↑↓|" + i18n.T(lang, "Select", "Auswählen"), "Enter|" + i18n.T(lang, "Open", "Öffnen")}
		if m.env.Paths.IsAltRoot() {
			hints = append(hints, "Ctrl+C|"+i18n.T(lang, "Exit preview", "Vorschau beenden"))
		}
		return s.keyHints(hints...)
	}
	switch m.activeTarget {
	case targetSettings:
		return m.settingsFooter(lang)
	case targetUsers:
		return m.usersFooter(lang)
	case targetNetwork:
		return m.networkFooter(lang)
	case targetModules, targetModule:
		return m.modulesFooter(lang)
	case targetAppStore:
		return m.storeFooter(lang)
	case targetUpdates:
		return m.updatesFooter(lang)
	default:
		scroll := i18n.T(lang, "Scroll", "Scrollen")
		back := i18n.T(lang, "Back", "Zurück")
		if m.activeTarget == targetStorage {
			if m.sto.overlay != storeOverlayNone {
				return s.keyHints("Enter|" + i18n.T(lang, "Close", "Schließen"))
			}
			return s.keyHints("↑↓|"+i18n.T(lang, "Select", "Auswählen"), "Esc|"+back)
		}
		return s.keyHints("↑↓|"+scroll, "Esc|"+back)
	}
}
