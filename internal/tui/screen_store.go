package tui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"oldpc2cloud/internal/i18n"
	"oldpc2cloud/internal/modules"
	"oldpc2cloud/internal/store"
	"oldpc2cloud/internal/sysrun"
)

// storeState is the App Store screen state. The store checks GitHub every
// few seconds for modules on the configured account
// (topic module-os) and for new releases of installed modules.
type storeState struct {
	repos     []store.ModuleRepo
	reposTime time.Time
	checking  bool
	checked   bool
	errMsg    string
	notice    string

	sel       int
	busy      bool
	busyMsg   string
	busyID    string
	lastCheck time.Time
}

// storeCheckMsg is the background check res.
type storeCheckMsg struct {
	repos []store.ModuleRepo
	err   error
}

// storeInstallMsg is the result of installing or updating a module.
type storeInstallMsg struct {
	repo store.ModuleRepo
	err  error
}

// storeHTTPClient returns the HTTP client for GitHub requests. Tests can
// override it through Env.StoreHTTP.
func (m *MainModel) storeHTTPClient() *http.Client {
	if m.env.StoreHTTP != nil {
		return m.env.StoreHTTP
	}
	return &http.Client{Timeout: 20 * time.Second}
}

func (m *MainModel) storeReady() bool {
	return m.cfg.Store.Enabled
}

// storeCheckInterval is how often the Store asks GH for changes.
func (m *MainModel) storeCheckInterval() time.Duration {
	sec := m.cfg.Store.CheckSeconds
	if sec < 10 {
		sec = 30
	}
	return time.Duration(sec) * time.Second
}

// storeDue reports whether a store check is due.
func (m *MainModel) storeDue() bool {
	if !m.storeReady() || m.st.checking {
		return false
	}
	return m.st.lastCheck.IsZero() || time.Since(m.st.lastCheck) >= m.storeCheckInterval()-500*time.Millisecond
}

// storeCheckCmd lists the public repositories of the configured GitHub account
// that carry the module topic and loads their latest release.
func (m *MainModel) storeCheckCmd() tea.Cmd {
	client := m.storeHTTPClient()
	owner := m.cfg.Store.GitHubAccount
	topic := m.cfg.Store.GitHubTopic
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		repos, err := store.Catalog(ctx, client, owner, topic)
		return storeCheckMsg{repos: repos, err: err}
	}
}

// startStoreCheck starts a check and sets the checking flag.
func (m *MainModel) startStoreCheck() tea.Cmd {
	if m.st.checking || !m.storeReady() {
		return nil
	}
	m.st.checking = true
	m.st.lastCheck = time.Now()
	// Only the visible App Store shows the search animation; background polls
	// run without the artificial pause.
	visible := m.focusContent && m.activeTarget == targetAppStore
	pause := m.cfg.Interface.Animations && visible
	return m.withBusyTick(withSearchPause(pause, m.storeCheckCmd()))
}

// updateStoreMsg handles the asynchronous store messages.
func (m *MainModel) updateStoreMsg(msg tea.Msg) (bool, tea.Cmd) {
	lang := m.cfg.System.Language
	switch msg := msg.(type) {
	case storeCheckMsg:
		m.st.checking = false
		m.st.checked = true
		if msg.err != nil {
			if !errors.Is(msg.err, context.Canceled) {
				m.st.errMsg = msg.err.Error()
			}
			return true, nil
		}
		m.st.errMsg = ""
		m.st.repos = msg.repos
		m.st.reposTime = time.Now()
		if m.st.sel >= len(m.st.repos) {
			m.st.sel = len(m.st.repos) - 1
		}
		if m.st.sel < 0 {
			m.st.sel = 0
		}
		return true, nil
	case storeInstallMsg:
		m.st.busy = false
		m.st.busyMsg = ""
		m.st.busyID = ""
		if msg.err != nil {
			m.st.errMsg = msg.err.Error()
			m.st.notice = ""
			return true, nil
		}
		m.st.notice = fmt.Sprintf(i18n.T(lang, "%s installed and started.", "%s wurde installiert und gestartet."), msg.repo.Name)
		m.st.errMsg = ""
		if m.env.Modules != nil {
			m.loadModules()
		}
		m.clampAfterModulesChanged()
		// Load the status of the new module right away so Installed Modules
		// shows it without a manual refresh.
		return true, m.beginModuleBusy(i18n.T(lang, "Refreshing module status...", "Modulstatus wird aktualisiert..."), m.refreshStatusesCmd())
	}
	return false, nil
}

// storeInstallable reports whether the repository can be installed right now.
func (m *MainModel) storeInstallable(repo store.ModuleRepo) bool {
	return repo.ModuleID != "" && repo.Release != nil && repo.Asset != nil
}

// installedFor returns the installed module for a repository.
func (m *MainModel) installedFor(repo store.ModuleRepo) (modules.Module, bool) {
	if repo.ModuleID == "" {
		return modules.Module{}, false
	}
	for _, mod := range m.modules {
		if mod.ID == repo.ModuleID {
			return mod, true
		}
	}
	return modules.Module{}, false
}

// startStoreInstall runs the real install: download the newest release asset,
// verify its checksum, unpack it and start the module service. For an
// installed module with a new release it updates the module.
func (m *MainModel) startStoreInstall(repo store.ModuleRepo) tea.Cmd {
	lang := m.cfg.System.Language
	manager := m.env.Modules
	client := m.storeHTTPClient()
	repoCopy := repo
	if manager == nil {
		m.st.errMsg = i18n.T(lang, "Module manager is not available.", "Modulmanager ist nicht verfügbar.")
		return nil
	}
	if !m.storeInstallable(repoCopy) {
		m.st.errMsg = i18n.T(lang, "This module has no release package yet.", "Für dieses Modul gibt es noch kein Release-Paket.")
		return nil
	}
	if _, guarded := m.env.Runner.(sysrun.GuardedRunner); guarded {
		m.st.errMsg = i18n.T(lang, "Installing modules is disabled in preview mode.", "Das Installieren von Modulen ist im Vorschaumodus deaktiviert.")
		return nil
	}
	downloadDir := filepath.Join(m.env.Paths.StateDir(), "store", "downloads")
	installed, isInstalled := m.installedFor(repoCopy)
	updating := isInstalled && repoCopy.Release != nil && installed.Version != strings.TrimPrefix(repoCopy.Release.Tag, "v")
	m.st.busy = true
	m.st.busyID = repoCopy.ModuleID
	if updating {
		m.st.busyMsg = fmt.Sprintf(i18n.T(lang, "Updating %s from its latest release...", "%s wird aus dem neuesten Release aktualisiert..."), repoCopy.Name)
	} else {
		m.st.busyMsg = fmt.Sprintf(i18n.T(lang, "Downloading %s from its latest release...", "%s wird aus dem neuesten Release heruntergeladen..."), repoCopy.Name)
	}
	m.st.errMsg = ""
	m.st.notice = ""
	cmd := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		pkg, err := store.Download(ctx, client, repoCopy.Release, *repoCopy.Asset, downloadDir)
		if err != nil {
			return storeInstallMsg{repo: repoCopy, err: err}
		}
		// Remove the downloaded archive after the install attempt so the
		// live system's RAM disk does not fill up.
		defer os.Remove(pkg.Path)
		if updating {
			// Remove the old module files and unit first, but keep the state
			// directory so configuration, users and uploaded files survive
			// the update.
			if err := manager.UninstallForUpdate(ctx, installed); err != nil {
				return storeInstallMsg{repo: repoCopy, err: fmt.Errorf("update: %w", err)}
			}
		}
		if _, err := manager.Install(ctx, pkg.Path, repoCopy.ModuleID, true); err != nil {
			return storeInstallMsg{repo: repoCopy, err: err}
		}
		return storeInstallMsg{repo: repoCopy}
	}
	return m.withBusyTick(cmd)
}

// updateStoreKey handles the App Store screen. It returns back=true when Esc
// asks to leave the screen.
func (m *MainModel) updateStoreKey(msg tea.KeyMsg) (bool, tea.Cmd) {
	if m.st.busy {
		return false, nil
	}
	if m.local.open {
		return m.updateLocalKey(msg)
	}
	switch msg.String() {
	case "esc", "backspace":
		return true, nil
	case "l", "tab":
		return false, m.openLocalBrowser()
	case "up", "k":
		if m.st.sel > 0 {
			m.st.sel--
			m.st.errMsg = ""
		}
	case "down", "j":
		if m.st.sel < len(m.st.repos)-1 {
			m.st.sel++
			m.st.errMsg = ""
		}
	case "r":
		return false, m.startStoreCheck()
	case "enter":
		if len(m.st.repos) == 0 {
			return false, m.startStoreCheck()
		}
		if m.st.sel < 0 || m.st.sel >= len(m.st.repos) {
			return false, nil
		}
		return false, m.startStoreInstall(m.st.repos[m.st.sel])
	}
	return false, nil
}

// renderAppStore draws the module list of the configured GitHub account.
func (m *MainModel) renderAppStore(w, h int, preview bool, lang string) string {
	s := m.styles
	owner := m.cfg.Store.GitHubAccount
	topic := m.cfg.Store.GitHubTopic
	if !preview && m.local.open {
		return m.renderLocalBrowser(w, h, preview, lang)
	}
	lines := []string{""}
	if !m.cfg.Store.Enabled {
		lines = append(lines, "  "+s.bold().Render(i18n.T(lang, "The App Store is switched off.", "Der App Store ist ausgeschaltet.")))
		for _, l := range wrapText(i18n.T(lang, "Enable store in Settings to list modules.", "Aktiviere den Store in den Einstellungen, um Module anzuzeigen."), w-6) {
			lines = append(lines, "  "+s.muted().Render(l))
		}
		lines = append(lines, "")
		for _, l := range wrapText(i18n.T(lang, "Press L to browse local files and USB drives for ISO images.", "Drücke L, um lokale Dateien und USB-Sticks nach ISO-Abbildern zu durchsuchen."), w-6) {
			lines = append(lines, "  "+s.muted().Render(l))
		}
		return strings.Join(lines, "\n")
	}
	// Header with the check status.
	anim := m.cfg.Interface.Animations && !preview
	status := ""
	if m.st.checking {
		spinner := spinnerText(m.frame, anim)
		status = s.sectionLabel(spinner + " " + i18n.T(lang, "Checking GitHub for modules...", "GitHub wird nach Modulen durchsucht..."))
	} else if !m.st.reposTime.IsZero() {
		status = s.muted().Render(fmt.Sprintf(i18n.T(lang, "Checked %s  -  refreshes every %ds", "Geprüft %s  -  Aktualisierung alle %ds"), m.st.reposTime.Local().Format("15:04:05"), int(m.storeCheckInterval().Seconds())))
	} else if m.st.checked {
		status = s.muted().Render(fmt.Sprintf(i18n.T(lang, "Checks GitHub every %ds", "Prüft GitHub alle %ds"), int(m.storeCheckInterval().Seconds())))
	}
	if status != "" {
		lines = append(lines, "  "+status)
		if m.st.checking {
			lines = append(lines, "  "+s.searchBar(m.frame, w-8, anim))
		}
	}
	lines = append(lines, kvLines(i18n.T(lang, "Source", "Quelle"), fmt.Sprintf("github.com/%s  -  %s: %s", owner, i18n.T(lang, "topic", "Topic"), topic), 10, w, s)...)
	for _, l := range wrapText(i18n.T(lang, "Press L to browse local files and USB drives for ISO images.", "Drücke L, um lokale Dateien und USB-Sticks nach ISO-Abbildern zu durchsuchen."), w-6) {
		lines = append(lines, "  "+s.muted().Render(l))
	}
	if m.st.errMsg != "" {
		lines = append(lines, s.errorLines(m.st.errMsg, w)...)
	}
	if m.st.notice != "" {
		for _, l := range wrapText(m.st.notice, w-6) {
			lines = append(lines, "  "+s.success().Render(l))
		}
	}
	if m.st.busy {
		lines = append(lines, "  "+s.sectionLabel(spinnerText(m.frame, anim)+" "+m.st.busyMsg))
		lines = append(lines, "  "+s.searchBar(m.frame, w-8, anim))
	}
	lines = append(lines, "")

	if len(m.st.repos) == 0 {
		if m.st.checking || (!m.st.checked && m.storeReady()) {
			lines = append(lines, "  "+s.muted().Render(i18n.T(lang, "Looking for public repositories with this topic...", "Suche nach öffentlichen Repositories mit diesem Topic...")))
		} else if m.st.checked && m.st.errMsg == "" {
			lines = append(lines, "  "+s.bold().Render(i18n.T(lang, "No modules are available yet.", "Es sind noch keine Module verfügbar.")))
			for _, l := range wrapText(fmt.Sprintf(i18n.T(lang, "Modules appear here when a public repository of github.com/%s has the topic \"%s\" and a GitHub Release with the module file.", "Module erscheinen hier, wenn ein öffentliches Repository von github.com/%s das Topic \"%s\" und ein GitHub Release mit der Moduldatei hat."), owner, topic), w-6) {
				lines = append(lines, "  "+s.muted().Render(l))
			}
		}
		lines = append(lines, "", "  "+s.muted().Render(i18n.T(lang, "Press R to check GitHub now.", "Drücke R, um GitHub jetzt zu prüfen.")))
		return strings.Join(lines, "\n")
	}

	sel := m.st.sel
	if sel < 0 {
		sel = 0
	}
	if sel >= len(m.st.repos) {
		sel = len(m.st.repos) - 1
	}
	// The list takes at most half of the screen; the rest shows details of
	// the selected module.
	listSpace := len(m.st.repos)
	if listSpace > h/2 {
		listSpace = h / 2
	}
	if listSpace < 1 {
		listSpace = 1
	}
	start := windowStart(len(m.st.repos), listSpace, sel)
	if start > 0 {
		lines = append(lines, s.scrollHint(start, 0, lang)...)
	}
	for i := start; i < len(m.st.repos) && i < start+listSpace; i++ {
		repo := m.st.repos[i]
		installed, ok := m.installedFor(repo)
		tag := ""
		switch {
		case m.st.busy && m.st.busyID != "" && m.st.busyID == repo.ModuleID:
			tag = i18n.T(lang, "installing...", "wird installiert...")
		case ok && repo.Release != nil && installed.Version != cleanTag(repo.Release.Tag):
			tag = fmt.Sprintf(i18n.T(lang, "v%s -> %s  update", "v%s -> %s  Update"), installed.Version, cleanTag(repo.Release.Tag))
		case ok:
			tag = i18n.T(lang, "installed", "installiert")
		case repo.Release == nil:
			tag = i18n.T(lang, "no release", "kein Release")
		case repo.Asset == nil:
			tag = i18n.T(lang, "no module file", "keine Moduldatei")
		default:
			tag = "v" + cleanTag(repo.Release.Tag)
		}
		row := fmt.Sprintf("%s  -  %s", repo.Name, tag)
		if i == sel && m.cfg.Interface.Animations && !preview {
			row = s.pulseGlyph("›", m.frame) + " " + row
		}
		lines = append(lines, s.option(row, i == sel, true, w))
	}
	if below := len(m.st.repos) - (start + listSpace); below > 0 {
		lines = append(lines, s.scrollHint(0, below, lang)...)
	}

	// Details for the selected repository.
	repo := m.st.repos[sel]
	lines = append(lines, "")
	if name := store.DisplayName(repo); name != "" {
		lines = append(lines, "  "+s.bold().Render(name))
	}
	if repo.Description != "" {
		for _, l := range wrapText(repo.Description, w-6) {
			lines = append(lines, "  "+s.text().Render(l))
		}
	}
	lines = append(lines, kvLines(i18n.T(lang, "Repository", "Repository"), fmt.Sprintf("github.com/%s/%s", repo.Owner, repo.Name), 12, w, s)...)
	if repo.ModuleID != "" {
		lines = append(lines, kvLines(i18n.T(lang, "Module ID", "Modul-ID"), repo.ModuleID, 12, w, s)...)
	}
	switch {
	case repo.Release == nil:
		lines = append(lines, s.errorLine(i18n.T(lang, "This repository has no GitHub Release yet.", "Dieses Repository hat noch kein GitHub Release.")))
	case repo.Asset == nil:
		lines = append(lines, s.errorLine(i18n.T(lang, "The latest release has no module file (.tar.gz, .tgz or .zip).", "Das neueste Release enthält keine Moduldatei (.tar.gz, .tgz oder .zip).")))
	default:
		lines = append(lines, kvLines(i18n.T(lang, "Release", "Release"), fmt.Sprintf("%s  (%s, %s)", cleanTag(repo.Release.Tag), repo.Asset.Name, formatBytes(uint64(repo.Asset.Size))), 12, w, s)...)
	}
	if repo.ModuleID == "" {
		lines = append(lines, s.errorLine(i18n.T(lang, "No module.json with an \"id\" was found in this repository.", "In diesem Repository wurde keine module.json mit einer \"id\" gefunden.")))
	}
	if !m.storeInstallable(repo) {
		lines = append(lines, "  "+s.muted().Render(i18n.T(lang, "This module cannot be installed yet.", "Dieses Modul kann noch nicht installiert werden.")))
	}
	return strings.Join(sliceForView(lines, h, 0), "\n")
}

// cleanTag turns a release tag like "v1.2.0" into "1.2.0" for display.
func cleanTag(tag string) string {
	return strings.TrimPrefix(strings.TrimSpace(tag), "v")
}

// storeFooter returns the key hints of the App Store.
func (m *MainModel) storeFooter(lang string) string {
	s := m.styles
	if m.st.busy || m.st.checking {
		return s.muted().Render(i18n.T(lang, "Please wait - the App Store is working.", "Bitte warten - der App Store arbeitet."))
	}
	if m.local.open {
		return m.localFooter(lang)
	}
	enter := i18n.T(lang, "Install / Update", "Installieren / Aktualisieren")
	if len(m.st.repos) == 0 {
		enter = i18n.T(lang, "Check again", "Erneut prüfen")
	}
	return s.keyHints("↑↓|"+i18n.T(lang, "Select", "Auswählen"), "Enter|"+enter, "L|"+i18n.T(lang, "Local files", "Lokale Dateien"), "R|"+i18n.T(lang, "Check now", "Jetzt prüfen"), "Esc|"+i18n.T(lang, "Back", "Zurück"))
}
