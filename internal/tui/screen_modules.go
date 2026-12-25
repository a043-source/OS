package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"oldpc2cloud/internal/i18n"
	"oldpc2cloud/internal/modules"
	"oldpc2cloud/internal/sysrun"
	"oldpc2cloud/internal/vmm"
)

type moduleView int

const (
	modViewList moduleView = iota
	modViewDetail
)

type moduleOverlay int

const (
	modOverlayNone moduleOverlay = iota
	modOverlayLogs
	modOverlayConfig
	modOverlayUninstall
)

type modulesState struct {
	view       moduleView
	fromMenu   bool
	selectedID string
	listIdx    int
	detailIdx  int
	statuses   map[string]modules.ServiceState
	statusErrs map[string]string
	overlay    moduleOverlay
	busy       bool
	busyMsg    string
	errMsg     string
	notice     string
	doc        string
	docScroll  int
	confirmIdx int
}

type modTickMsg time.Time

type modulesReloadedMsg struct {
	mods   []modules.Module
	issues []error
}

type moduleStatusesMsg struct {
	statuses map[string]modules.ServiceState
	errs     map[string]string
}

type moduleActionDoneMsg struct {
	id     string
	action string
	err    error
}

type moduleLogsMsg struct {
	id   string
	text string
	err  error
}

type moduleConfigMsg struct {
	id   string
	path string
	data []byte
	err  error
}

// vmConsoleDoneMsg is sent after the View action closed the VM console and the
// console handed the terminal back to the interface.
type vmConsoleDoneMsg struct {
	id  string
	err error
}

// moduleActionKind identifies one row of the module action list.
type moduleActionKind int

const (
	modActStart moduleActionKind = iota
	modActStop
	modActRestart
	modActView
	modActLogs
	modActConfig
	modActUninstall
)

type moduleActionItem struct {
	kind    moduleActionKind
	label   string
	enabled bool
}

func (m *MainModel) moduleTickCmd() tea.Cmd {
	return tea.Tick(140*time.Millisecond, func(time.Time) tea.Msg { return modTickMsg(time.Now()) })
}

func (m *MainModel) beginModuleBusy(msg string, cmd tea.Cmd) tea.Cmd {
	m.mod.busy = true
	m.mod.busyMsg = msg
	m.mod.errMsg = ""
	if cmd == nil {
		return m.moduleTickCmd()
	}
	return tea.Batch(cmd, m.moduleTickCmd())
}

func (m *MainModel) findModule(id string) (modules.Module, bool) {
	for _, mod := range m.modules {
		if mod.ID == id {
			return mod, true
		}
	}
	return modules.Module{}, false
}

func (m *MainModel) refreshStatusesCmd() tea.Cmd {
	manager := m.env.Modules
	mods := append([]modules.Module(nil), m.modules...)
	return func() tea.Msg {
		msg := moduleStatusesMsg{
			statuses: map[string]modules.ServiceState{},
			errs:     map[string]string{},
		}
		if manager == nil {
			return msg
		}
		for _, mod := range mods {
			st, err := manager.Status(context.Background(), mod)
			if err != nil {
				msg.errs[mod.ID] = err.Error()
				continue
			}
			msg.statuses[mod.ID] = st
		}
		return msg
	}
}

func (m *MainModel) initModulesState(fromMenu bool, moduleID string) tea.Cmd {
	if m.env.Modules != nil {
		m.loadModules()
	}
	lang := m.cfg.System.Language
	m.mod = modulesState{
		view:       modViewList,
		statuses:   map[string]modules.ServiceState{},
		statusErrs: map[string]string{},
	}
	if fromMenu {
		if mod, ok := m.findModule(moduleID); ok {
			m.mod.view = modViewDetail
			m.mod.fromMenu = true
			m.mod.selectedID = mod.ID
		} else {
			// The module disappeared between the menu render and opening it.
			m.activeTarget = targetModules
			m.activeModuleID = ""
		}
	}
	m.mod.listIdx = 0
	if m.mod.view == modViewDetail && !fromMenu {
		m.mod.view = modViewList
	}
	m.syncPreview()
	return m.beginModuleBusy(i18n.T(lang, "Refreshing module status...", "Modulstatus wird aktualisiert..."), m.refreshStatusesCmd())
}

func (m *MainModel) moduleStatus(mod modules.Module, lang string) (plain string, hex string) {
	s := m.styles
	if !mod.UnitInstalled {
		return i18n.T(lang, "No service", "Kein Dienst"), s.T.Muted
	}
	if errText, ok := m.mod.statusErrs[mod.ID]; ok && errText != "" {
		return i18n.T(lang, "Status unavailable", "Status nicht verfügbar"), s.T.Danger
	}
	st, ok := m.mod.statuses[mod.ID]
	if !ok {
		return i18n.T(lang, "Status not loaded", "Status nicht geladen"), s.T.Muted
	}
	switch st.ActiveState {
	case "active":
		return i18n.T(lang, "Running", "Läuft"), s.T.Success
	case "failed":
		return i18n.T(lang, "Failed", "Fehlgeschlagen"), s.T.Danger
	case "activating":
		return i18n.T(lang, "Starting", "Startet"), s.T.Warning
	case "deactivating":
		return i18n.T(lang, "Stopping", "Stoppt"), s.T.Warning
	case "inactive":
		if st.LoadState == "not-found" {
			return i18n.T(lang, "Unit not loaded", "Dienst nicht geladen"), s.T.Warning
		}
		return i18n.T(lang, "Stopped", "Gestoppt"), s.T.Muted
	case "reloading":
		return i18n.T(lang, "Reloading", "Lädt neu"), s.T.Warning
	case "":
		return i18n.T(lang, "Unknown", "Unbekannt"), s.T.Warning
	default:
		return st.ActiveState, s.T.Warning
	}
}

// updateModulesMsg handles asynchronous module operations.
func (m *MainModel) updateModulesMsg(msg tea.Msg) (bool, tea.Cmd) {
	lang := m.cfg.System.Language
	switch msg := msg.(type) {
	case modTickMsg:
		if m.mod.busy {
			m.frame++
			return true, m.moduleTickCmd()
		}
		return true, nil

	case modulesReloadedMsg:
		m.mod.busy = false
		m.modules = msg.mods
		m.moduleIssues = msg.issues
		m.clampAfterModulesChanged()
		return true, nil

	case moduleStatusesMsg:
		m.mod.busy = false
		m.mod.statuses = msg.statuses
		m.mod.statusErrs = msg.errs
		if m.mod.statuses == nil {
			m.mod.statuses = map[string]modules.ServiceState{}
		}
		if m.mod.statusErrs == nil {
			m.mod.statusErrs = map[string]string{}
		}
		return true, nil

	case moduleActionDoneMsg:
		m.mod.busy = false
		if msg.err != nil {
			m.mod.errMsg = msg.err.Error()
			m.mod.notice = ""
			return true, nil
		}
		m.mod.errMsg = ""
		switch msg.action {
		case "start":
			m.mod.notice = i18n.T(lang, "Service start requested.", "Dienststart wurde angefordert.")
		case "stop":
			m.mod.notice = i18n.T(lang, "Service stop requested.", "Dienststopp wurde angefordert.")
		case "restart":
			m.mod.notice = i18n.T(lang, "Service restart requested.", "Dienstneustart wurde angefordert.")
		case "uninstall":
			notice := i18n.T(lang, "Module uninstalled.", "Modul wurde deinstalliert.")
			if m.env.Modules != nil {
				m.loadModules()
			}
			m.mod.overlay = modOverlayNone
			m.mod.view = modViewList
			m.mod.selectedID = ""
			m.mod.detailIdx = 0
			m.mod.listIdx = 0
			m.mod.notice = notice
			m.mod.errMsg = ""
			m.clampAfterModulesChanged()
			return true, nil
		}
		// Refresh real systemd state after a service action.
		return true, m.beginModuleBusy(i18n.T(lang, "Refreshing module status...", "Modulstatus wird aktualisiert..."), m.refreshStatusesCmd())

	case moduleLogsMsg:
		m.mod.busy = false
		if msg.err != nil {
			m.mod.errMsg = msg.err.Error()
			m.mod.notice = ""
			return true, nil
		}
		doc := msg.text
		if strings.TrimSpace(doc) == "" {
			doc = i18n.T(lang, "No log entries were returned for this service.", "Für diesen Dienst wurden keine Protokolleinträge gefunden.")
		}
		m.mod.doc = doc
		m.mod.docScroll = 0
		m.mod.overlay = modOverlayLogs
		return true, nil

	case vmConsoleDoneMsg:
		m.mod.busy = false
		if msg.err != nil {
			m.mod.errMsg = i18n.T(lang, "The VM console ended with an error: ", "Die VM-Konsole wurde mit einem Fehler beendet: ") + msg.err.Error()
			m.mod.notice = ""
		} else {
			m.mod.errMsg = ""
			m.mod.notice = i18n.T(lang, "Returned from the VM console.", "Zurück von der VM-Konsole.")
		}
		return true, m.refreshStatusesCmd()

	case moduleConfigMsg:
		m.mod.busy = false
		if msg.err != nil {
			m.mod.errMsg = msg.err.Error()
			m.mod.notice = ""
			return true, nil
		}
		var b strings.Builder
		if msg.path == "" && len(msg.data) == 0 {
			b.WriteString(i18n.T(lang, "This module has no configuration file.", "Dieses Modul hat keine Konfigurationsdatei."))
		} else {
			b.WriteString(i18n.T(lang, "Configuration file: ", "Konfigurationsdatei: ") + msg.path + "\n")
			b.WriteString(i18n.T(lang, "View only - editing module configuration is Coming Soon.", "Nur Ansicht - Bearbeiten der Modulkonfiguration ist bald verfügbar.") + "\n\n")
			b.WriteString(string(msg.data))
		}
		m.mod.doc = b.String()
		m.mod.docScroll = 0
		m.mod.overlay = modOverlayConfig
		return true, nil
	}
	return false, nil
}

// moduleActionItems returns the action list of a module. Regular modules show
// start, stop, restart, logs, configuration and uninstall. Modules that run an
// ISO image in a virtual machine get a View row that attaches the VM console.
func (m *MainModel) moduleActionItems(mod modules.Module) []moduleActionItem {
	lang := m.cfg.System.Language
	hasService := mod.UnitInstalled
	hasDeps := len(mod.MissingDependencies) == 0
	running := false
	if st, ok := m.mod.statuses[mod.ID]; ok && st.ActiveState == "active" {
		running = true
	}
	items := []moduleActionItem{
		{kind: modActStart, label: i18n.T(lang, "Start service", "Dienst starten"), enabled: hasService && hasDeps},
		{kind: modActStop, label: i18n.T(lang, "Stop service", "Dienst stoppen"), enabled: hasService},
		{kind: modActRestart, label: i18n.T(lang, "Restart service", "Dienst neu starten"), enabled: hasService && hasDeps},
	}
	if mod.IsVM() {
		items = append(items, moduleActionItem{
			kind:    modActView,
			label:   i18n.T(lang, "View (VM console)", "View (VM-Konsole)"),
			enabled: hasService && hasDeps && running,
		})
	}
	items = append(items,
		moduleActionItem{kind: modActLogs, label: i18n.T(lang, "View logs", "Protokolle anzeigen"), enabled: hasService},
		moduleActionItem{kind: modActConfig, label: i18n.T(lang, "View configuration", "Konfiguration anzeigen"), enabled: true},
		moduleActionItem{kind: modActUninstall, label: i18n.T(lang, "Uninstall module", "Modul deinstallieren"), enabled: true},
	)
	return items
}

func (m *MainModel) startModuleAction(mod modules.Module, action string) tea.Cmd {
	manager := m.env.Modules
	modCopy := mod
	lang := m.cfg.System.Language
	var verb string
	switch action {
	case "start":
		verb = i18n.T(lang, "Starting service for ", "Dienst wird gestartet für ")
	case "stop":
		verb = i18n.T(lang, "Stopping service for ", "Dienst wird gestoppt für ")
	case "restart":
		verb = i18n.T(lang, "Restarting service for ", "Dienst wird neu gestartet für ")
	default:
		verb = i18n.T(lang, "Uninstalling ", "Deinstalliere ")
	}
	cmd := func() tea.Msg {
		if manager == nil {
			return moduleActionDoneMsg{id: modCopy.ID, action: action, err: errors.New("module manager is not available")}
		}
		ctx := context.Background()
		var err error
		switch action {
		case "start":
			err = manager.Start(ctx, modCopy)
		case "stop":
			err = manager.Stop(ctx, modCopy)
		case "restart":
			err = manager.Restart(ctx, modCopy)
		case "uninstall":
			err = manager.Uninstall(ctx, modCopy)
		}
		return moduleActionDoneMsg{id: modCopy.ID, action: action, err: err}
	}
	return m.beginModuleBusy(verb+mod.Name+"...", cmd)
}

func (m *MainModel) startModuleLogs(mod modules.Module) tea.Cmd {
	manager := m.env.Modules
	modCopy := mod
	lines := m.cfg.Modules.LogLines
	lang := m.cfg.System.Language
	cmd := func() tea.Msg {
		if manager == nil {
			return moduleLogsMsg{id: modCopy.ID, err: errors.New("module manager is not available")}
		}
		text, err := manager.Logs(context.Background(), modCopy, lines)
		return moduleLogsMsg{id: modCopy.ID, text: text, err: err}
	}
	return m.beginModuleBusy(i18n.T(lang, "Reading service logs for ", "Protokolle werden gelesen für ")+mod.Name+"...", cmd)
}

// startModuleView attaches the serial console of a running VM module. The
// terminal is handed over to the hidden vm-console command (Bubble Tea
// ExecProcess); the screen returns when the user presses Ctrl+] or the VM
// closes the console.
func (m *MainModel) startModuleView(mod modules.Module) tea.Cmd {
	lang := m.cfg.System.Language
	if _, guarded := m.env.Runner.(sysrun.GuardedRunner); guarded || m.env.Paths.IsAltRoot() {
		m.mod.errMsg = i18n.T(lang, "The VM console is disabled in preview mode.", "Die VM-Konsole ist im Vorschaumodus deaktiviert.")
		return nil
	}
	socket := vmm.ConsoleSocket(m.env.Paths, mod.ID)
	if fi, err := os.Stat(socket); err != nil || fi.Mode()&os.ModeSocket == 0 {
		m.mod.errMsg = i18n.T(lang, "The VM console is not ready yet. Wait until the virtual machine has started, then try View again.", "Die VM-Konsole ist noch nicht bereit. Warte, bis die virtuelle Maschine gestartet ist, und versuche View dann erneut.")
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		m.mod.errMsg = i18n.T(lang, "Cannot open the VM console: ", "Die VM-Konsole kann nicht geöffnet werden: ") + err.Error()
		return nil
	}
	m.mod.errMsg = ""
	m.mod.notice = ""
	cmd := exec.Command(exe, "vm-console", socket)
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		return vmConsoleDoneMsg{id: mod.ID, err: err}
	})
}

func (m *MainModel) startModuleConfig(mod modules.Module) tea.Cmd {
	manager := m.env.Modules
	modCopy := mod
	lang := m.cfg.System.Language
	cmd := func() tea.Msg {
		if manager == nil {
			return moduleConfigMsg{id: modCopy.ID, err: errors.New("module manager is not available")}
		}
		data, err := manager.ReadConfig(modCopy)
		if err != nil {
			return moduleConfigMsg{id: modCopy.ID, err: err}
		}
		path := ""
		if len(data) > 0 {
			path = modCopy.ConfigPath
		}
		return moduleConfigMsg{id: modCopy.ID, path: path, data: data}
	}
	return m.beginModuleBusy(i18n.T(lang, "Reading configuration for ", "Konfiguration wird gelesen für ")+mod.Name+"...", cmd)
}

func (m *MainModel) refreshModulesAction() tea.Cmd {
	lang := m.cfg.System.Language
	if m.env.Modules != nil {
		m.loadModules()
	}
	m.mod.view = modViewList
	m.mod.selectedID = ""
	m.mod.listIdx = 0
	m.clampAfterModulesChanged()
	return m.beginModuleBusy(i18n.T(lang, "Refreshing modules and service status...", "Module und Dienststatus werden aktualisiert..."), m.refreshStatusesCmd())
}

func (m *MainModel) activateModuleRow() tea.Cmd {
	lang := m.cfg.System.Language
	if m.mod.view == modViewList {
		if m.mod.listIdx >= len(m.modules) {
			return m.refreshModulesAction()
		}
		mod := m.modules[m.mod.listIdx]
		m.mod.selectedID = mod.ID
		m.mod.view = modViewDetail
		m.mod.detailIdx = 0
		m.mod.fromMenu = false
		m.mod.errMsg = ""
		m.mod.notice = ""
		return nil
	}
	mod, ok := m.findModule(m.mod.selectedID)
	if !ok {
		m.mod.view = modViewList
		m.mod.selectedID = ""
		return nil
	}
	actions := m.moduleActionItems(mod)
	idx := m.mod.detailIdx
	if idx < 0 || idx >= len(actions) {
		return nil
	}
	act := actions[idx]
	if act.kind == modActUninstall {
		m.mod.overlay = modOverlayUninstall
		m.mod.confirmIdx = 0
		m.mod.errMsg = ""
		return nil
	}
	if !act.enabled {
		if act.kind == modActView {
			m.mod.errMsg = i18n.T(lang, "Start the module first. View opens the VM console while the service is running.", "Starte das Modul zuerst. View öffnet die VM-Konsole, solange der Dienst läuft.")
		} else if !mod.UnitInstalled {
			m.mod.errMsg = i18n.T(lang, "This module has no service unit installed, so this action is unavailable.", "Für dieses Modul ist keine Diensteinheit installiert, daher ist diese Aktion nicht verfügbar.")
		} else if len(mod.MissingDependencies) > 0 {
			m.mod.errMsg = i18n.T(lang, "Install the missing dependencies first: ", "Installiere zuerst die fehlenden Abhängigkeiten: ") + strings.Join(mod.MissingDependencies, ", ")
		}
		return nil
	}
	m.mod.notice = ""
	switch act.kind {
	case modActStart:
		return m.startModuleAction(mod, "start")
	case modActStop:
		return m.startModuleAction(mod, "stop")
	case modActRestart:
		return m.startModuleAction(mod, "restart")
	case modActView:
		return m.startModuleView(mod)
	case modActLogs:
		return m.startModuleLogs(mod)
	case modActConfig:
		return m.startModuleConfig(mod)
	}
	return nil
}

func (m *MainModel) moduleDocLines() []string {
	lines := strings.Split(m.mod.doc, "\n")
	if len(lines) == 0 {
		return []string{""}
	}
	return lines
}

func (m *MainModel) updateModulesKey(msg tea.KeyMsg) (bool, tea.Cmd) {
	if m.mod.busy {
		return false, nil
	}
	key := msg.String()
	if m.mod.overlay != modOverlayNone {
		switch m.mod.overlay {
		case modOverlayLogs, modOverlayConfig:
			total := len(m.moduleDocLines())
			maxScroll := total - 1
			if maxScroll < 0 {
				maxScroll = 0
			}
			switch key {
			case "up", "k":
				if m.mod.docScroll > 0 {
					m.mod.docScroll--
				}
			case "down", "j":
				if m.mod.docScroll < maxScroll {
					m.mod.docScroll++
				}
			case "pgup":
				m.mod.docScroll -= 8
				if m.mod.docScroll < 0 {
					m.mod.docScroll = 0
				}
			case "pgdown":
				m.mod.docScroll += 8
				if m.mod.docScroll > maxScroll {
					m.mod.docScroll = maxScroll
				}
			case "home":
				m.mod.docScroll = 0
			case "end":
				m.mod.docScroll = maxScroll
			case "esc", "backspace":
				m.mod.overlay = modOverlayNone
				m.mod.doc = ""
			}
		case modOverlayUninstall:
			switch key {
			case "left", "right", "up", "down", "tab", "shift+tab":
				m.mod.confirmIdx = 1 - m.mod.confirmIdx
			case "enter":
				if m.mod.confirmIdx == 0 {
					m.mod.overlay = modOverlayNone
					return false, nil
				}
				mod, ok := m.findModule(m.mod.selectedID)
				if !ok {
					m.mod.overlay = modOverlayNone
					return false, nil
				}
				m.mod.overlay = modOverlayNone
				return false, m.startModuleAction(mod, "uninstall")
			case "esc":
				m.mod.overlay = modOverlayNone
			}
		}
		return false, nil
	}

	if m.mod.view == modViewList {
		total := len(m.modules) + 1 // synthetic Refresh row
		switch key {
		case "up", "k":
			if m.mod.listIdx > 0 {
				m.mod.listIdx--
			}
		case "down", "j":
			if m.mod.listIdx < total-1 {
				m.mod.listIdx++
			}
		case "enter":
			return false, m.activateModuleRow()
		case "esc", "backspace":
			return true, nil
		}
		return false, nil
	}

	// Detail view.
	switch key {
	case "up", "k":
		if m.mod.detailIdx > 0 {
			m.mod.detailIdx--
			m.mod.errMsg = ""
			m.mod.notice = ""
		}
	case "down", "j":
		maxIdx := 5
		if mod, ok := m.findModule(m.mod.selectedID); ok {
			maxIdx = len(m.moduleActionItems(mod)) - 1
		}
		if m.mod.detailIdx < maxIdx {
			m.mod.detailIdx++
			m.mod.errMsg = ""
			m.mod.notice = ""
		}
	case "enter":
		return false, m.activateModuleRow()
	case "esc", "backspace":
		if m.mod.fromMenu {
			return true, nil
		}
		m.mod.view = modViewList
		m.mod.selectedID = ""
		m.mod.detailIdx = 0
		m.mod.errMsg = ""
		m.mod.notice = ""
		return false, nil
	}
	return false, nil
}

func (m *MainModel) modulesFooter(lang string) string {
	s := m.styles
	if m.mod.busy {
		return s.muted().Render(i18n.T(lang, "Please wait - module operation in progress.", "Bitte warten - Modulvorgang läuft."))
	}
	closeLabel := i18n.T(lang, "Close", "Schließen")
	switch m.mod.overlay {
	case modOverlayLogs, modOverlayConfig:
		return s.keyHints("↑↓|"+i18n.T(lang, "Scroll", "Scrollen"), "PgUp PgDn|"+i18n.T(lang, "Page", "Seite"), "Esc|"+closeLabel)
	case modOverlayUninstall:
		return s.keyHints("← →|"+i18n.T(lang, "Choose", "Auswählen"), "Enter|"+i18n.T(lang, "Confirm", "Bestätigen"), "Esc|"+i18n.T(lang, "Cancel", "Abbrechen"))
	}
	back := i18n.T(lang, "Back", "Zurück")
	if m.mod.view == modViewList {
		return s.keyHints("↑↓|"+i18n.T(lang, "Select", "Auswählen"), "Enter|"+i18n.T(lang, "Open / Refresh", "Öffnen / Aktualisieren"), "Esc|"+back)
	}
	return s.keyHints("↑↓|"+i18n.T(lang, "Select", "Auswählen"), "Enter|"+i18n.T(lang, "Run", "Ausführen"), "Esc|"+back)
}

func (m *MainModel) modulesOverlay(w, bodyH int, lang string) (string, bool) {
	s := m.styles
	if m.mod.busy {
		boxW := w - 8
		if boxW > 62 {
			boxW = 62
		}
		if boxW < 26 {
			boxW = w - 4
		}
		textW := boxW - 8
		if textW < 16 {
			textW = 16
		}
		spinner := spinnerFrame(m.frame)
		if !m.cfg.Interface.Animations {
			spinner = spinnerFrame(-1)
		}
		lines := []string{"  " + s.accentBold().Render(spinner+" "+m.mod.busyMsg), ""}
		for _, l := range wrapText(i18n.T(lang, "Systemd and the module manager are performing a real operation.", "Systemd und der Modulmanager führen einen echten Vorgang aus."), textW) {
			lines = append(lines, s.muted().Render(l))
		}
		return s.centeredPanel(i18n.T(lang, "Installed Modules", "Installierte Module"), strings.Join(lines, "\n"), w, bodyH, boxW), true
	}
	mod, _ := m.findModule(m.mod.selectedID)
	switch m.mod.overlay {
	case modOverlayLogs, modOverlayConfig:
		boxW := w - 4
		if boxW > 116 {
			boxW = 116
		}
		innerW := boxW - 2
		vis := bodyH - 2
		if vis < 1 {
			vis = 1
		}
		doc := m.moduleDocLines()
		maxScroll := len(doc) - vis
		if maxScroll < 0 {
			maxScroll = 0
		}
		if m.mod.docScroll > maxScroll {
			m.mod.docScroll = maxScroll
		}
		if m.mod.docScroll < 0 {
			m.mod.docScroll = 0
		}
		end := m.mod.docScroll + vis
		if end > len(doc) {
			end = len(doc)
		}
		var rows []string
		for _, line := range doc[m.mod.docScroll:end] {
			rows = append(rows, truncate(strings.ReplaceAll(line, "\t", "    "), innerW-2))
		}
		if len(rows) == 0 {
			rows = []string{s.muted().Render(i18n.T(lang, "Nothing to show.", "Nichts anzuzeigen."))}
		}
		title := i18n.T(lang, "Logs: ", "Protokolle: ") + mod.Name
		if m.mod.overlay == modOverlayConfig {
			title = i18n.T(lang, "Configuration: ", "Konfiguration: ") + mod.Name
		}
		return s.centeredPanel(title, strings.Join(rows, "\n"), w, bodyH, boxW), true

	case modOverlayUninstall:
		boxW := w - 8
		if boxW > 64 {
			boxW = 64
		}
		if boxW < 28 {
			boxW = w - 4
		}
		textW := boxW - 8
		if textW < 16 {
			textW = 16
		}
		var lines []string
		for _, l := range wrapText(i18n.T(lang, "Uninstall ", "Deinstalliere ")+mod.Name+"?", textW) {
			lines = append(lines, s.bold().Render(l))
		}
		lines = append(lines, "")
		warning := i18n.T(lang, "This stops and disables the service, then deletes the module files, its systemd unit and its saved configuration. This cannot be undone.", "Dies stoppt und deaktiviert den Dienst und löscht danach die Moduldateien, die systemd-Einheit und die gespeicherte Konfiguration. Das kann nicht rückgängig gemacht werden.")
		for _, l := range wrapText(warning, textW) {
			lines = append(lines, s.text().Render(l))
		}
		lines = append(lines, "")
		optW := boxW - 6
		lines = append(lines,
			s.option(i18n.T(lang, "No, keep the module", "Nein, Modul behalten"), m.mod.confirmIdx == 0, true, optW),
			s.option(i18n.T(lang, "Yes, uninstall it", "Ja, deinstallieren"), m.mod.confirmIdx == 1, true, optW),
		)
		return s.centeredPanel(i18n.T(lang, "Uninstall module?", "Modul deinstallieren?"), strings.Join(lines, "\n"), w, bodyH, boxW), true
	}
	return "", false
}

// ---------- modules view ----------

func (m *MainModel) moduleSummaryLines(mod modules.Module, w int, lang string) []string {
	s := m.styles
	plain, hex := m.moduleStatus(mod, lang)
	status := lipgloss.NewStyle().Foreground(color(hex)).Bold(true).Render(plain)
	lines := []string{"  " + s.bold().Render(mod.Name+"  v"+mod.Version) + "  " + status}
	for _, l := range wrapText(mod.Description, w-6) {
		lines = append(lines, "  "+s.text().Render(l))
	}
	service := mod.Unit
	if !mod.UnitInstalled {
		service += "  (" + i18n.T(lang, "unit not installed", "Einheit nicht installiert") + ")"
	}
	lines = append(lines, kvLines(i18n.T(lang, "Module ID", "Modul-ID"), mod.ID, 13, w, s)...)
	lines = append(lines, kvLines(i18n.T(lang, "Service", "Dienst"), service, 13, w, s)...)
	deps := i18n.T(lang, "none", "keine")
	if len(mod.Dependencies) > 0 {
		deps = strings.Join(mod.Dependencies, ", ")
	}
	lines = append(lines, kvLines(i18n.T(lang, "Dependencies", "Abhängigkeiten"), deps, 13, w, s)...)
	if len(mod.MissingDependencies) > 0 {
		lines = append(lines, s.errorLines(i18n.T(lang, "Missing dependencies: ", "Fehlende Abhängigkeiten: ")+strings.Join(mod.MissingDependencies, ", "), w)...)
	}
	if msg, ok := m.mod.statusErrs[mod.ID]; ok && msg != "" {
		lines = append(lines, s.errorLines(i18n.T(lang, "Status error: ", "Statusfehler: ")+msg, w)...)
	}
	if mod.IsVM() {
		lines = append(lines, m.vmSummaryLines(mod, w, lang)...)
	}
	return lines
}

// vmSummaryLines shows the ISO image, VM size, network mode and web address of
// an image module.
func (m *MainModel) vmSummaryLines(mod modules.Module, w int, lang string) []string {
	s := m.styles
	var lines []string
	lines = append(lines, kvLines(i18n.T(lang, "ISO image", "ISO-Abbild"), filepath.Base(mod.VM.ISO), 14, w, s)...)
	if mod.VM.Boot == "disk" {
		lines = append(lines, kvLines(i18n.T(lang, "Boot", "Start"), i18n.T(lang, "from the installed disk image", "vom installierten Festplatten-Abbild"), 14, w, s)...)
	}
	lines = append(lines, kvLines(i18n.T(lang, "Console", "Konsole"), i18n.T(lang, "View opens the serial console; Ctrl+] returns", "View öffnet die serielle Konsole; Strg+] führt zurück"), 14, w, s)...)
	if cfg, err := vmm.LoadModuleConfig(mod.ConfigPath); err == nil {
		value := fmt.Sprintf(i18n.T(lang, "%d MB RAM, %d CPU(s), %d GB disk", "%d MB RAM, %d CPU(s), %d GB Festplatte"), cfg.MemoryMB, cfg.CPUs, cfg.DiskGB)
		lines = append(lines, kvLines(i18n.T(lang, "Machine", "Maschine"), value, 14, w, s)...)
	}
	stateDir := filepath.Dir(mod.ConfigPath)
	rt, err := vmm.ReadRuntime(stateDir)
	if err == nil && rt != nil {
		switch rt.Mode {
		case "lan":
			value := fmt.Sprintf(i18n.T(lang, "LAN, bridged via %s - the VM gets its own IP from the router", "LAN, über %s gebrückt - die VM bekommt eine eigene IP vom Router"), rt.Uplink)
			lines = append(lines, kvLines(i18n.T(lang, "Network", "Netzwerk"), value, 14, w, s)...)
			if mod.VM.WebPort > 0 {
				lines = append(lines, kvLines(i18n.T(lang, "Web UI", "Web-Oberfläche"), fmt.Sprintf("http://<VM-IP>:%d", mod.VM.WebPort), 14, w, s)...)
			}
		case "nat":
			ports := joinPorts(rt.HostForwards)
			value := fmt.Sprintf(i18n.T(lang, "NAT via %s (Wi-Fi host) - reachable on the server IP, ports %s", "NAT über %s (WLAN-Host) - erreichbar über die Server-IP, Ports %s"), rt.Uplink, ports)
			lines = append(lines, kvLines(i18n.T(lang, "Network", "Netzwerk"), value, 14, w, s)...)
			if mod.VM.WebPort > 0 && rt.HostIP != "" {
				lines = append(lines, kvLines(i18n.T(lang, "Web UI", "Web-Oberfläche"), fmt.Sprintf("http://%s:%d", rt.HostIP, mod.VM.WebPort), 14, w, s)...)
			}
		}
	} else {
		value := i18n.T(lang, "LAN when Ethernet is connected, otherwise NAT over Wi-Fi", "LAN, wenn Ethernet verbunden ist, sonst NAT über WLAN")
		lines = append(lines, kvLines(i18n.T(lang, "Network", "Netzwerk"), value, 14, w, s)...)
	}
	return lines
}

func joinPorts(ports []int) string {
	if len(ports) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(ports))
	for _, p := range ports {
		parts = append(parts, fmt.Sprintf("%d", p))
	}
	return strings.Join(parts, ", ")
}

func (m *MainModel) renderModuleList(w, h int, preview bool, lang string) string {
	s := m.styles
	total := len(m.modules)
	if total == 0 {
		lines := []string{
			"",
			"  " + s.bold().Render(i18n.T(lang, "No modules are installed.", "Es sind keine Module installiert.")),
			"",
		}
		text := i18n.T(lang,
			"Open the App Store to install modules from GitHub releases. No demo modules are shipped and nothing is simulated here.",
			"Öffne den App Store, um Module aus GitHub-Releases zu installieren. Es sind keine Demo-Module enthalten und nichts wird simuliert.")
		for _, l := range wrapText(text, w-6) {
			lines = append(lines, "  "+s.muted().Render(l))
		}
		lines = append(lines, "")
		arch := i18n.T(lang,
			"A module is a directory in /usr/share/oldpc2cloud/modules with a module.json manifest and an optional systemd unit oldpc2cloud-module-<id>.service. Valid installed modules appear here and in the main menu.",
			"Ein Modul ist ein Verzeichnis in /usr/share/oldpc2cloud/modules mit einer module.json und einer optionalen systemd-Einheit oldpc2cloud-module-<id>.service. Gültige installierte Module erscheinen hier und im Hauptmenü.")
		for _, l := range wrapText(arch, w-6) {
			lines = append(lines, "  "+s.muted().Render(l))
		}
		if len(m.moduleIssues) > 0 {
			lines = append(lines, "")
			lines = append(lines, s.errorLines(fmt.Sprintf(i18n.T(lang, "%d installed module manifest(s) were rejected: ", "%d installierte Modulmanifest(e) wurden abgelehnt: "), len(m.moduleIssues))+firstIssue(m.moduleIssues), w)...)
		}
		if m.mod.notice != "" && !preview {
			lines = append(lines, "", "  "+s.success().Render(m.mod.notice))
		}
		if !preview {
			lines = append(lines, "")
			lines = append(lines, s.option(i18n.T(lang, "Refresh list and statuses", "Liste und Status aktualisieren"), m.mod.listIdx == 0, true, w))
		}
		if len(lines) > h && h > 0 {
			lines = lines[:h]
		}
		return strings.Join(lines, "\n")
	}

	// Details for the selected module (active view) or an intro (preview).
	var detail []string
	if preview {
		for _, l := range wrapText(i18n.T(lang, "Press Enter to open Installed Modules and manage services, logs, configuration and removal.", "Drücke die Eingabetaste, um Installierte Module zu öffnen und Dienste, Protokolle, Konfiguration und Entfernung zu verwalten."), w-6) {
			detail = append(detail, "  "+s.muted().Render(l))
		}
	} else {
		sel := m.mod.listIdx
		if sel >= total {
			detail = []string{"  " + s.muted().Render(i18n.T(lang, "Rescan installed modules and query systemd for fresh service statuses.", "Installierte Module neu einlesen und frische Dienststatus von systemd abfragen."))}
		} else {
			mod := m.modules[sel]
			for _, l := range wrapText(mod.Description, w-6) {
				detail = append(detail, "  "+s.text().Render(l))
			}
			deps := i18n.T(lang, "none", "keine")
			if len(mod.Dependencies) > 0 {
				deps = strings.Join(mod.Dependencies, ", ")
			}
			detail = append(detail, kvLines(i18n.T(lang, "Dependencies", "Abhängigkeiten"), deps, 13, w, s)...)
			if len(mod.MissingDependencies) > 0 {
				detail = append(detail, s.errorLine(i18n.T(lang, "Missing: ", "Fehlt: ")+strings.Join(mod.MissingDependencies, ", ")))
			}
		}
		if m.mod.notice != "" {
			detail = append(detail, "  "+s.success().Render(truncate(m.mod.notice, w-4)))
		}
		if m.mod.errMsg != "" {
			detail = append(detail, s.errorLines(m.mod.errMsg, w)...)
		}
	}
	if len(m.moduleIssues) > 0 {
		detail = append(detail, s.errorLine(truncate(fmt.Sprintf(i18n.T(lang, "Rejected manifests: %d - ", "Abgelehnte Manifeste: %d - "), len(m.moduleIssues))+firstIssue(m.moduleIssues), w-4)))
	}

	summary := fmt.Sprintf(i18n.T(lang, "%d installed module(s)", "%d installierte(s) Modul(e)"), total)
	if len(m.moduleIssues) > 0 {
		summary += fmt.Sprintf(i18n.T(lang, "  -  %d rejected", "  -  %d abgelehnt"), len(m.moduleIssues))
	}
	headerLine := "  " + s.muted().Render(summary)
	rows := total
	if !preview {
		rows++ // Refresh row
	}
	// Keep room for the header and detail block; the list scrolls.
	listH := h - 1 - len(detail) - 1
	if listH < 1 {
		listH = 1
	}
	if listH > rows {
		listH = rows
	}
	cursor := 0
	if !preview {
		cursor = m.mod.listIdx
		if cursor >= rows {
			cursor = rows - 1
		}
	}
	start := windowStart(rows, listH, cursor)
	var lines []string
	lines = append(lines, headerLine)
	for i := start; i < rows && i < start+listH; i++ {
		if i < total {
			mod := m.modules[i]
			plain, _ := m.moduleStatus(mod, lang)
			label := fmt.Sprintf("%s  v%s  -  %s", mod.Name, mod.Version, plain)
			lines = append(lines, s.option(label, !preview && i == cursor, true, w))
		} else {
			lines = append(lines, s.option(i18n.T(lang, "Refresh list and statuses", "Liste und Status aktualisieren"), !preview && i == cursor, true, w))
		}
	}
	lines = append(lines, "")
	lines = append(lines, detail...)
	if len(lines) > h {
		lines = lines[:h]
	}
	return strings.Join(lines, "\n")
}

func firstIssue(issues []error) string {
	if len(issues) == 0 {
		return ""
	}
	return shortError(issues[0], 140)
}

func (m *MainModel) renderModules(w, h int, preview bool, moduleID string, detail bool, lang string) string {
	s := m.styles
	if !detail {
		return m.renderModuleList(w, h, preview, lang)
	}
	if preview {
		mod, ok := m.findModule(moduleID)
		if !ok {
			return "  " + s.muted().Render(i18n.T(lang, "This module is no longer installed.", "Dieses Modul ist nicht mehr installiert."))
		}
		lines := []string{""}
		lines = append(lines, m.moduleSummaryLines(mod, w, lang)...)
		lines = append(lines, "")
		for _, l := range wrapText(i18n.T(lang, "Press Enter to manage this module: service control, logs, configuration and uninstall.", "Drücke die Eingabetaste, um dieses Modul zu verwalten: Dienststeuerung, Protokolle, Konfiguration und Deinstallation."), w-6) {
			lines = append(lines, "  "+s.muted().Render(l))
		}
		if len(lines) > h {
			lines = lines[:h]
		}
		return strings.Join(lines, "\n")
	}
	mod, ok := m.findModule(m.mod.selectedID)
	if !ok {
		return m.renderModuleList(w, h, false, lang)
	}
	summary := m.moduleSummaryLines(mod, w, lang)
	actions := m.moduleActionItems(mod)
	var actionLines []string
	actionLines = append(actionLines, "")
	for i, act := range actions {
		actionLines = append(actionLines, s.option(act.label, i == m.mod.detailIdx, act.enabled, w))
	}
	var msgLines []string
	if m.mod.notice != "" {
		for _, l := range wrapText(m.mod.notice, w-6) {
			msgLines = append(msgLines, "  "+s.success().Render(l))
		}
	}
	if m.mod.errMsg != "" {
		msgLines = append(msgLines, s.errorLines(m.mod.errMsg, w)...)
	}
	if len(msgLines) > 0 {
		actionLines = append(actionLines, "")
		actionLines = append(actionLines, msgLines...)
	}
	// Summary is clipped if needed; actions stay visible.
	room := h - len(actionLines)
	if room < 1 {
		room = 1
	}
	if len(summary) > room {
		if room > 1 {
			summary = append(summary[:room-1], "  "+s.muted().Render("..."))
		} else {
			summary = summary[:room]
		}
	}
	lines := append(summary, actionLines...)
	if len(lines) > h {
		lines = lines[:h]
	}
	return strings.Join(lines, "\n")
}
