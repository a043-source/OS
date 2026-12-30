package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"oldpc2cloud/internal/i18n"
	"oldpc2cloud/internal/localfiles"
	"oldpc2cloud/internal/modules"
	"oldpc2cloud/internal/sysrun"
	"oldpc2cloud/internal/vmm"
)

// localPollInterval is how often the running console looks for a newly
// plugged-in USB drive while no other operation is in progress.
const localPollInterval = 5 * time.Second

// localViewKind is the current page of the local file browser inside the App
// Store.
type localViewKind int

const (
	localViewPlaces localViewKind = iota
	localViewDir
	localViewSearch
	localViewResults
)

// localState is the state of the local file browser in the App Store: the
// drive and folder list, the ISO search, the module name dialog and the
// running ISO module installation.
type localState struct {
	open     bool
	view     localViewKind
	prev     localViewKind
	places   []localfiles.Place
	placeIdx int
	scanning bool
	scanErr  string

	dir     string
	entries []localfiles.Entry
	idx     int

	searchInput  textinput.Model
	searchRoot   string
	searchLabel  string
	searchQuery  string
	searching    bool
	searchSeq    int
	results      []localfiles.Finding
	truncated    bool
	resultsRoot  string
	resultsQuery string

	naming     bool
	isoPath    string
	isoInfo    localfiles.ISORecord
	nameInput  textinput.Model
	nameErr    string
	installing bool

	errMsg string
	notice string

	pollAt  time.Time
	usbSeen map[string]bool
}

type localPlacesMsg struct {
	places []localfiles.Place
	err    error
	auto   bool
}

type localDirMsg struct {
	dir     string
	entries []localfiles.Entry
	err     error
}

type localSearchMsg struct {
	seq       int
	root      string
	label     string
	query     string
	results   []localfiles.Finding
	truncated bool
	err       error
}

type localInstallMsg struct {
	mod modules.Module
	err error
}

func (m *MainModel) newLocalTextInput(width int) textinput.Model {
	ti := textinput.New()
	ti.Prompt = "▌ "
	ti.CharLimit = 64
	ti.Width = width
	ti.PromptStyle = lipgloss.NewStyle().Foreground(color(m.styles.T.Accent)).Bold(true)
	ti.TextStyle = lipgloss.NewStyle().Foreground(color(m.styles.T.Text))
	ti.Cursor.Style = lipgloss.NewStyle().Foreground(color(m.styles.T.Accent))
	return ti
}

func (m *MainModel) ensureLocalInputs() {
	if m.local.searchInput.Prompt == "" {
		m.local.searchInput = m.newLocalTextInput(40)
	}
	if m.local.nameInput.Prompt == "" {
		m.local.nameInput = m.newLocalTextInput(40)
	}
}

// ---------- commands ----------

func (m *MainModel) scanLocalPlacesCmd(auto bool) tea.Cmd {
	runner := m.env.Runner
	p := m.env.Paths
	cmd := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		places, err := localfiles.ScanPlaces(ctx, runner, p)
		return localPlacesMsg{places: places, err: err, auto: auto}
	}
	if auto {
		return cmd
	}
	return withSearchPause(m.cfg.Interface.Animations, cmd)
}

func (m *MainModel) loadLocalDirCmd(dir string) tea.Cmd {
	return func() tea.Msg {
		entries, err := localfiles.ListDir(dir)
		return localDirMsg{dir: dir, entries: entries, err: err}
	}
}

func (m *MainModel) localSearchCmd(root, label, query string, seq int) tea.Cmd {
	p := m.env.Paths
	cmd := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		results, truncated, err := localfiles.Search(ctx, []string{root}, query, localfiles.SearchOptions{
			Skip: []string{p.ModulesDir()},
		})
		return localSearchMsg{seq: seq, root: root, label: label, query: query, results: results, truncated: truncated, err: err}
	}
	return withSearchPause(m.cfg.Interface.Animations, cmd)
}

// cancelLocalSearch stops the visible search state and makes sure a late
// result of the canceled search is ignored.
func (m *MainModel) cancelLocalSearch() {
	if m.local.searching {
		m.local.searchSeq++
		m.local.searching = false
	}
}

func (m *MainModel) localInstallCmd(isoPath, name string) tea.Cmd {
	installer := vmm.Installer{
		Runner:     m.env.Runner,
		Paths:      m.env.Paths,
		Modules:    m.env.Modules,
		AppVersion: m.env.Version,
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		mod, err := installer.InstallISO(ctx, isoPath, name)
		if err != nil {
			return localInstallMsg{err: err}
		}
		return localInstallMsg{mod: *mod}
	}
}

// ---------- opening ----------

// openLocalBrowser opens the local file browser on the drive list and starts
// a fresh scan.
func (m *MainModel) openLocalBrowser() tea.Cmd {
	m.cancelLocalSearch()
	m.ensureLocalInputs()
	m.local.open = true
	m.local.view = localViewPlaces
	m.local.placeIdx = 0
	m.local.idx = 0
	m.local.errMsg = ""
	m.local.notice = ""
	m.local.naming = false
	m.local.installing = false
	m.local.searching = false
	m.local.scanning = true
	m.local.scanErr = ""
	return m.withBusyTick(m.scanLocalPlacesCmd(false))
}

// openLocalForPlace switches to the App Store and opens the folder of place
// directly. The USB watcher uses it when a stick is plugged in.
func (m *MainModel) openLocalForPlace(place localfiles.Place) {
	m.cancelLocalSearch()
	m.ensureLocalInputs()
	m.focusContent = true
	m.activeTarget = targetAppStore
	for i, it := range m.menuItems() {
		if it.target == targetAppStore {
			m.menuIdx = i
			break
		}
	}
	m.syncPreview()
	m.local.open = true
	m.local.view = localViewDir
	m.local.dir = place.Path
	m.local.entries = nil
	m.local.idx = 0
	m.local.errMsg = ""
	m.local.notice = ""
	m.local.naming = false
	m.local.searching = false
	m.local.scanning = false
	for i, pl := range m.local.places {
		if pl.Path == place.Path {
			m.local.placeIdx = i
			break
		}
	}
}

func (m *MainModel) currentPlace() (localfiles.Place, bool) {
	if m.local.placeIdx < 0 || m.local.placeIdx >= len(m.local.places) {
		return localfiles.Place{}, false
	}
	return m.local.places[m.local.placeIdx], true
}

// noteUSBPlaces compares the USB drives of a poll with the previous poll and
// returns the first newly plugged-in drive. The first call only records the
// baseline so drives that were already attached at boot do not open the file
// browser by surprise.
func (m *MainModel) noteUSBPlaces(places []localfiles.Place) (localfiles.Place, bool) {
	key := func(p localfiles.Place) string { return p.Device + "|" + p.Path }
	next := map[string]bool{}
	for _, p := range places {
		if p.Source == "usb" {
			next[key(p)] = true
		}
	}
	if m.local.usbSeen == nil {
		m.local.usbSeen = next
		return localfiles.Place{}, false
	}
	var found localfiles.Place
	ok := false
	for _, p := range places {
		if p.Source != "usb" {
			continue
		}
		if !m.local.usbSeen[key(p)] && !ok {
			found, ok = p, true
		}
	}
	// Drives that were unplugged are forgotten so plugging them in again
	// opens the browser again.
	m.local.usbSeen = next
	return found, ok
}

func (m *MainModel) canAutoOpenLocal() bool {
	if m.confirm != nil || m.set.applying || m.set.overlay != setOverlayNone || m.net.busy || m.mod.busy || m.usr.overlay != usersOverlayNone {
		return false
	}
	if m.st.busy || m.local.installing || m.local.naming {
		return false
	}
	if m.focusContent && m.activeTarget != targetAppStore {
		return false
	}
	if m.local.open && (m.local.view == localViewSearch || m.local.searching) {
		return false
	}
	return true
}

func (m *MainModel) localPollDue() bool {
	if _, guarded := m.env.Runner.(sysrun.GuardedRunner); guarded {
		return false
	}
	if m.env.Paths.IsAltRoot() {
		return false
	}
	if m.local.scanning {
		return false
	}
	return m.local.pollAt.IsZero() || time.Since(m.local.pollAt) >= localPollInterval
}

// ---------- messages ----------

func (m *MainModel) updateLocalMsg(msg tea.Msg) (bool, tea.Cmd) {
	lang := m.cfg.System.Language
	switch msg := msg.(type) {
	case localPlacesMsg:
		m.local.scanning = false
		if msg.err != nil && !errors.Is(msg.err, sysrun.ErrDisabled) && !errors.Is(msg.err, context.Canceled) {
			m.local.scanErr = shortError(msg.err, 160)
		} else if msg.err == nil {
			m.local.scanErr = ""
		}
		m.local.places = msg.places
		if m.local.placeIdx >= len(m.local.places) {
			m.local.placeIdx = len(m.local.places) - 1
		}
		if m.local.placeIdx < 0 {
			m.local.placeIdx = 0
		}
		if msg.auto {
			if place, ok := m.noteUSBPlaces(msg.places); ok && m.canAutoOpenLocal() {
				m.openLocalForPlace(place)
				m.local.notice = fmt.Sprintf(i18n.T(lang, "%s was plugged in. Choose an ISO image to install it as a module.", "%s wurde eingesteckt. Wähle ein ISO-Abbild, um es als Modul zu installieren."), place.Name)
				return true, m.loadLocalDirCmd(place.Path)
			}
			return true, nil
		}
		return true, nil

	case localDirMsg:
		if !m.local.open || m.local.view != localViewDir || m.local.dir != msg.dir {
			return true, nil
		}
		m.local.idx = 0
		if msg.err != nil {
			m.local.entries = nil
			m.local.errMsg = i18n.T(lang, "Cannot open this folder: ", "Dieser Ordner kann nicht geöffnet werden: ") + shortError(msg.err, 140)
			return true, nil
		}
		m.local.entries = msg.entries
		m.local.errMsg = ""
		return true, nil

	case localSearchMsg:
		if msg.seq != m.local.searchSeq {
			return true, nil
		}
		m.local.searching = false
		if !m.local.open {
			return true, nil
		}
		m.local.resultsRoot = msg.root
		m.local.resultsQuery = msg.query
		m.local.results = msg.results
		m.local.truncated = msg.truncated
		m.local.searchLabel = msg.label
		m.local.idx = 0
		if msg.err != nil {
			m.local.errMsg = i18n.T(lang, "The search failed: ", "Die Suche ist fehlgeschlagen: ") + shortError(msg.err, 140)
			return true, nil
		}
		m.local.errMsg = ""
		return true, nil

	case localInstallMsg:
		m.local.installing = false
		m.st.busy = false
		m.st.busyID = ""
		m.st.busyMsg = ""
		if msg.err != nil {
			m.local.nameErr = shortError(msg.err, 400)
			return true, nil
		}
		isoName := m.local.isoInfo.Name
		mod := msg.mod
		m.local.open = false
		m.local.naming = false
		m.local.nameErr = ""
		m.local.errMsg = ""
		m.local.notice = ""
		m.st.errMsg = ""
		m.st.notice = ""
		if m.env.Modules != nil {
			m.loadModules()
		}
		// Select the new module in the sidebar and show its control screen
		// with the standard actions (start, stop, view, logs, config).
		for i, it := range m.menuItems() {
			if it.target == targetModule && it.moduleID == mod.ID {
				m.menuIdx = i
				break
			}
		}
		m.activeTarget = targetModule
		m.activeModuleID = mod.ID
		m.syncPreview()
		cmd := m.initModulesState(true, mod.ID)
		m.mod.notice = fmt.Sprintf(i18n.T(lang, "%s was created from %s. Choose Start service to boot it.", "%s wurde aus %s erstellt. Wähle „Dienst starten“, um es zu booten."), mod.Name, isoName)
		return true, cmd
	}
	return false, nil
}

// ---------- keys ----------

func clampIndex(i, n int) int {
	if n <= 0 {
		return 0
	}
	if i < 0 {
		return 0
	}
	if i >= n {
		return n - 1
	}
	return i
}

// visibleLocalEntries returns the folders and ISO images of the current
// folder. Other files stay hidden because they cannot be installed.
func (m *MainModel) visibleLocalEntries() (shown []localfiles.Entry, hidden int) {
	for _, e := range m.local.entries {
		if e.IsDir || e.IsISO {
			shown = append(shown, e)
		} else {
			hidden++
		}
	}
	return shown, hidden
}

// updateLocalKey handles keys while the local file browser is open. The
// returned bool is always false: Esc closes the browser or a dialog step by
// step, never the whole App Store in one jump.
func (m *MainModel) updateLocalKey(msg tea.KeyMsg) (bool, tea.Cmd) {
	if m.local.installing || m.st.busy {
		return false, nil
	}
	key := msg.String()
	m.ensureLocalInputs()

	if m.local.naming {
		switch key {
		case "enter":
			return false, m.submitLocalName()
		case "esc":
			m.local.naming = false
			m.local.nameErr = ""
			m.local.nameInput.Blur()
			return false, nil
		default:
			var cmd tea.Cmd
			m.local.nameInput, cmd = m.local.nameInput.Update(msg)
			m.local.nameErr = ""
			return false, cmd
		}
	}

	switch m.local.view {
	case localViewSearch:
		switch key {
		case "enter":
			query := strings.TrimSpace(m.local.searchInput.Value())
			m.local.searchInput.Blur()
			m.local.searching = true
			m.local.searchQuery = query
			m.local.view = localViewResults
			m.local.results = nil
			m.local.truncated = false
			m.local.errMsg = ""
			m.local.idx = 0
			m.local.searchSeq++
			seq := m.local.searchSeq
			return false, m.withBusyTick(m.localSearchCmd(m.local.searchRoot, m.local.searchLabel, query, seq))
		case "esc":
			m.local.searchInput.Blur()
			m.local.view = m.local.prev
			m.local.errMsg = ""
			return false, nil
		default:
			var cmd tea.Cmd
			m.local.searchInput, cmd = m.local.searchInput.Update(msg)
			return false, cmd
		}

	case localViewPlaces:
		switch key {
		case "up", "k":
			if m.local.placeIdx > 0 {
				m.local.placeIdx--
				m.local.errMsg = ""
			}
		case "down", "j":
			if m.local.placeIdx < len(m.local.places)-1 {
				m.local.placeIdx++
				m.local.errMsg = ""
			}
		case "enter":
			place, ok := m.currentPlace()
			if !ok {
				m.local.scanning = true
				return false, m.withBusyTick(m.scanLocalPlacesCmd(false))
			}
			m.local.view = localViewDir
			m.local.dir = place.Path
			m.local.entries = nil
			m.local.idx = 0
			m.local.errMsg = ""
			m.local.notice = ""
			return false, m.loadLocalDirCmd(place.Path)
		case "s", "/":
			place, ok := m.currentPlace()
			if !ok {
				return false, nil
			}
			m.local.prev = localViewPlaces
			m.local.searchRoot = place.Path
			m.local.searchLabel = place.Name
			m.local.searchInput = m.newLocalTextInput(40)
			m.local.searchInput.Focus()
			m.local.view = localViewSearch
			m.local.errMsg = ""
			return false, nil
		case "r":
			m.local.scanning = true
			m.local.scanErr = ""
			return false, m.withBusyTick(m.scanLocalPlacesCmd(false))
		case "esc", "backspace":
			m.cancelLocalSearch()
			m.local.scanning = false
			m.local.open = false
			m.local.errMsg = ""
			m.local.notice = ""
			return false, nil
		}
		return false, nil

	case localViewDir:
		shown, _ := m.visibleLocalEntries()
		switch key {
		case "up", "k":
			if m.local.idx > 0 {
				m.local.idx--
				m.local.errMsg = ""
			}
		case "down", "j":
			if m.local.idx < len(shown)-1 {
				m.local.idx++
				m.local.errMsg = ""
			}
		case "enter":
			if len(shown) == 0 {
				return false, nil
			}
			entry := shown[clampIndex(m.local.idx, len(shown))]
			if entry.IsDir {
				m.local.dir = entry.Path
				m.local.entries = nil
				m.local.idx = 0
				m.local.errMsg = ""
				return false, m.loadLocalDirCmd(entry.Path)
			}
			m.beginLocalInstall(entry.Path)
			return false, nil
		case "s", "/":
			m.local.prev = localViewDir
			m.local.searchRoot = m.local.dir
			m.local.searchLabel = m.local.dir
			m.local.searchInput = m.newLocalTextInput(40)
			m.local.searchInput.Focus()
			m.local.view = localViewSearch
			m.local.errMsg = ""
			return false, nil
		case "r":
			m.local.idx = 0
			return false, m.loadLocalDirCmd(m.local.dir)
		case "esc", "backspace":
			m.local.errMsg = ""
			m.local.notice = ""
			root := ""
			if place, ok := m.currentPlace(); ok {
				root = place.Path
			}
			parent := filepath.Dir(m.local.dir)
			if root != "" && parent != m.local.dir && (parent == root || strings.HasPrefix(parent, root+string(os.PathSeparator))) {
				m.local.dir = parent
				m.local.entries = nil
				m.local.idx = 0
				return false, m.loadLocalDirCmd(parent)
			}
			m.local.view = localViewPlaces
			m.local.idx = 0
		}
		return false, nil

	case localViewResults:
		switch key {
		case "up", "k":
			if m.local.idx > 0 {
				m.local.idx--
				m.local.errMsg = ""
			}
		case "down", "j":
			if m.local.idx < len(m.local.results)-1 {
				m.local.idx++
				m.local.errMsg = ""
			}
		case "enter":
			if len(m.local.results) == 0 {
				return false, nil
			}
			finding := m.local.results[clampIndex(m.local.idx, len(m.local.results))]
			m.beginLocalInstall(finding.Path)
			return false, nil
		case "s", "/":
			m.cancelLocalSearch()
			m.local.prev = localViewResults
			m.local.searchInput = m.newLocalTextInput(40)
			m.local.searchInput.Focus()
			m.local.view = localViewSearch
			m.local.errMsg = ""
			return false, nil
		case "esc", "backspace":
			m.cancelLocalSearch()
			m.local.errMsg = ""
			if m.local.prev == localViewDir {
				m.local.view = localViewDir
			} else {
				m.local.view = localViewPlaces
			}
			m.local.idx = 0
		}
		return false, nil
	}
	return false, nil
}

// beginLocalInstall validates the ISO image and opens the module name dialog.
func (m *MainModel) beginLocalInstall(path string) {
	lang := m.cfg.System.Language
	rec, err := localfiles.ValidateISO(path)
	if err != nil {
		m.local.errMsg = i18n.T(lang, "This file cannot be used as a module image: ", "Diese Datei kann nicht als Modul-Abbild verwendet werden: ") + err.Error()
		return
	}
	m.local.isoPath = path
	m.local.isoInfo = rec
	m.local.nameInput = m.newLocalTextInput(44)
	m.local.nameInput.SetValue(vmm.DefaultName(path))
	m.local.nameInput.CursorEnd()
	m.local.nameInput.Focus()
	m.local.naming = true
	m.local.nameErr = ""
	m.local.errMsg = ""
	m.local.notice = ""
}

// submitLocalName validates the module name and starts the asynchronous ISO
// module installation.
func (m *MainModel) submitLocalName() tea.Cmd {
	lang := m.cfg.System.Language
	name := strings.TrimSpace(m.local.nameInput.Value())
	if name == "" {
		m.local.nameErr = i18n.T(lang, "Enter a module name, for example HomeAssistant.", "Gib einen Modulnamen ein, zum Beispiel HomeAssistant.")
		return nil
	}
	id, err := vmm.NameToID(name)
	if err != nil {
		m.local.nameErr = i18n.T(lang, "This module name is not usable: ", "Dieser Modulname ist nicht verwendbar: ") + err.Error()
		return nil
	}
	if _, exists := m.findModule(id); exists {
		m.local.nameErr = fmt.Sprintf(i18n.T(lang, "A module with the name %q already exists. Choose another name.", "Ein Modul mit dem Namen %q existiert bereits. Wähle einen anderen Namen."), name)
		return nil
	}
	if _, err := os.Lstat(filepath.Join(m.env.Paths.ModulesDir(), id)); err == nil {
		m.local.nameErr = fmt.Sprintf(i18n.T(lang, "A module with the name %q already exists. Choose another name.", "Ein Modul mit dem Namen %q existiert bereits. Wähle einen anderen Namen."), name)
		return nil
	}
	if _, guarded := m.env.Runner.(sysrun.GuardedRunner); guarded {
		m.local.nameErr = i18n.T(lang, "Installing modules is disabled in preview mode.", "Das Installieren von Modulen ist im Vorschaumodus deaktiviert.")
		return nil
	}
	if m.env.Modules == nil {
		m.local.nameErr = i18n.T(lang, "Module manager is not available.", "Modulmanager ist nicht verfügbar.")
		return nil
	}
	m.local.nameErr = ""
	m.local.nameInput.Blur()
	m.local.installing = true
	m.st.busy = true
	m.st.busyID = id
	m.st.busyMsg = fmt.Sprintf(i18n.T(lang, "Copying %s and creating the module %s...", "Kopiere %s und erstelle das Modul %s..."), m.local.isoInfo.Name, name)
	m.st.errMsg = ""
	m.st.notice = ""
	return m.withBusyTick(m.localInstallCmd(m.local.isoPath, name))
}

// ---------- rendering ----------

func (m *MainModel) renderLocalBrowser(w, h int, preview bool, lang string) string {
	s := m.styles
	lines := []string{""}
	msgs := func() {
		if m.local.scanErr != "" {
			lines = append(lines, s.errorLines(i18n.T(lang, "Some drives could not be read: ", "Einige Laufwerke konnten nicht gelesen werden: ")+m.local.scanErr, w)...)
		}
		if m.local.errMsg != "" {
			lines = append(lines, s.errorLines(m.local.errMsg, w)...)
		}
		if m.local.notice != "" {
			for _, l := range wrapText(m.local.notice, w-6) {
				lines = append(lines, "  "+s.success().Render(l))
			}
		}
	}

	switch m.local.view {
	case localViewPlaces:
		intro := i18n.T(lang,
			"Local files and plugged-in USB drives. Choose a drive to look for an ISO image. USB drives are mounted read-only.",
			"Lokale Dateien und eingesteckte USB-Sticks. Wähle ein Laufwerk, um nach einem ISO-Abbild zu suchen. USB-Sticks werden nur lesend eingehängt.")
		for _, l := range wrapText(intro, w-6) {
			lines = append(lines, "  "+s.muted().Render(l))
		}
		if m.local.scanning {
			anim := m.cfg.Interface.Animations && !preview
			sp := spinnerText(m.frame, anim)
			lines = append(lines, "  "+s.sectionLabel(sp+" "+i18n.T(lang, "Looking for USB drives...", "Suche nach USB-Sticks...")))
			lines = append(lines, "  "+s.searchBar(m.frame, w-8, anim))
		}
		msgs()
		if len(m.local.places) == 0 {
			lines = append(lines, "", "  "+s.muted().Render(i18n.T(lang, "No drives were found. Press R to scan again.", "Keine Laufwerke gefunden. Drücke R, um erneut zu suchen.")))
			return strings.Join(sliceForView(lines, h, 0), "\n")
		}
		sel := clampIndex(m.local.placeIdx, len(m.local.places))
		detail := []string{}
		place := m.local.places[sel]
		kind := i18n.T(lang, "Local folder", "Lokaler Ordner")
		if place.Source == "usb" {
			kind = i18n.T(lang, "USB drive, read-only", "USB-Laufwerk, nur lesend")
		}
		detail = append(detail, kvLines(i18n.T(lang, "Path", "Pfad"), place.Path, 8, w, s)...)
		detail = append(detail, "  "+s.muted().Render(i18n.T(lang, "Type", "Art")+": "+kind+"   -   "+i18n.T(lang, "S searches this drive for ISO files", "S durchsucht dieses Laufwerk nach ISO-Dateien")))
		lines = append(lines, "")
		listH := h - len(lines) - len(detail) - 1
		if listH < 1 {
			listH = 1
		}
		if listH > len(m.local.places) {
			listH = len(m.local.places)
		}
		start := windowStart(len(m.local.places), listH, sel)
		for i := start; i < len(m.local.places) && i < start+listH; i++ {
			pl := m.local.places[i]
			tag := i18n.T(lang, "[Folder]", "[Ordner]")
			if pl.Source == "usb" {
				tag = "[USB]"
			}
			row := fmt.Sprintf("%s  %s", tag, pl.Name)
			lines = append(lines, s.option(row, i == sel && !preview, true, w))
		}
		lines = append(lines, "")
		lines = append(lines, detail...)
		return strings.Join(sliceForView(lines, h, 0), "\n")

	case localViewDir:
		crumb := i18n.T(lang, "Folder: ", "Ordner: ") + m.local.dir
		lines = append(lines, "  "+s.muted().Render(truncate(crumb, w-4)))
		shown, hidden := m.visibleLocalEntries()
		msgs()
		if len(shown) == 0 && m.local.errMsg == "" {
			lines = append(lines, "", "  "+s.muted().Render(i18n.T(lang, "No folders or ISO images are in this folder.", "In diesem Ordner sind keine Ordner oder ISO-Abbilder.")))
			if hidden > 0 {
				lines = append(lines, "  "+s.muted().Render(fmt.Sprintf(i18n.T(lang, "%d other file(s) are hidden because only ISO images can be installed.", "%d weitere Datei(en) sind ausgeblendet, weil nur ISO-Abbilder installiert werden können."), hidden)))
			}
			lines = append(lines, "", "  "+s.muted().Render(i18n.T(lang, "Esc goes back. S searches this folder for ISO files.", "Esc geht zurück. S durchsucht diesen Ordner nach ISO-Dateien.")))
			return strings.Join(sliceForView(lines, h, 0), "\n")
		}
		sel := clampIndex(m.local.idx, len(shown))
		var detail []string
		if len(shown) > 0 {
			e := shown[sel]
			if e.IsDir {
				detail = append(detail, "  "+s.muted().Render(i18n.T(lang, "Folder - Enter opens it.", "Ordner - Enter öffnet ihn.")))
			} else {
				detail = append(detail, "  "+s.muted().Render(fmt.Sprintf(i18n.T(lang, "ISO image, %s - Enter installs it as a module.", "ISO-Abbild, %s - Enter installiert es als Modul."), formatBytes(uint64(e.Size)))))
			}
			if hidden > 0 {
				detail = append(detail, "  "+s.muted().Render(fmt.Sprintf(i18n.T(lang, "%d other file(s) are hidden (folders and ISO images are shown).", "%d weitere Datei(en) sind ausgeblendet (Ordner und ISO-Abbilder werden angezeigt)."), hidden)))
			}
		}
		lines = append(lines, "")
		listH := h - len(lines) - len(detail) - 1
		if listH < 1 {
			listH = 1
		}
		if listH > len(shown) {
			listH = len(shown)
		}
		start := windowStart(len(shown), listH, sel)
		for i := start; i < len(shown) && i < start+listH; i++ {
			e := shown[i]
			row := e.Name
			if e.IsDir {
				row += "/"
			} else {
				row += "   " + formatBytes(uint64(e.Size))
			}
			lines = append(lines, s.option(row, i == sel && !preview, true, w))
		}
		lines = append(lines, "")
		lines = append(lines, detail...)
		return strings.Join(sliceForView(lines, h, 0), "\n")

	case localViewSearch:
		lines = append(lines, "  "+s.bold().Render(i18n.T(lang, "Search for ISO files", "Nach ISO-Dateien suchen")))
		lines = append(lines, "")
		lines = append(lines, kvLines(i18n.T(lang, "Folder", "Ordner"), m.local.searchRoot, 8, w, s)...)
		lines = append(lines, "")
		inputW := w - 16
		if inputW < 16 {
			inputW = 16
		}
		if inputW > 48 {
			inputW = 48
		}
		m.local.searchInput.Width = inputW
		lines = append(lines, "  "+s.sectionLabel(i18n.T(lang, "File name contains", "Dateiname enthält")))
		lines = append(lines, "  "+m.local.searchInput.View())
		lines = append(lines, "")
		for _, l := range wrapText(i18n.T(lang, "Type part of the file name and press Enter. Leave the field empty to list every ISO file in this folder and its subfolders.", "Tippe einen Teil des Dateinamens und drücke Enter. Lass das Feld leer, um alle ISO-Dateien in diesem Ordner und seinen Unterordnern anzuzeigen."), w-6) {
			lines = append(lines, "  "+s.muted().Render(l))
		}
		msgs()
		return strings.Join(sliceForView(lines, h, 0), "\n")

	case localViewResults:
		if m.local.searching {
			anim := m.cfg.Interface.Animations && !preview
			sp := spinnerText(m.frame, anim)
			lines = append(lines, "  "+s.sectionLabel(sp+" "+i18n.T(lang, "Searching for ISO files...", "Suche nach ISO-Dateien...")))
			lines = append(lines, "  "+s.searchBar(m.frame, w-8, anim))
			return strings.Join(sliceForView(lines, h, 0), "\n")
		}
		summary := fmt.Sprintf(i18n.T(lang, "%d ISO file(s) found in %s", "%d ISO-Datei(en) gefunden in %s"), len(m.local.results), truncate(m.local.searchLabel, w-32))
		if m.local.resultsQuery != "" {
			summary += fmt.Sprintf(i18n.T(lang, " for \"%s\"", " für \"%s\""), m.local.resultsQuery)
		}
		lines = append(lines, "  "+s.bold().Render(summary))
		if m.local.truncated {
			lines = append(lines, "  "+s.muted().Render(i18n.T(lang, "Only the first results are shown. Search again with a more precise name.", "Es werden nur die ersten Treffer angezeigt. Suche mit einem genaueren Namen erneut.")))
		}
		msgs()
		if len(m.local.results) == 0 && m.local.errMsg == "" {
			lines = append(lines, "", "  "+s.muted().Render(i18n.T(lang, "No ISO file matches. Press S to search again, Esc goes back.", "Keine ISO-Datei passt. Drücke S für eine neue Suche, Esc geht zurück.")))
			return strings.Join(sliceForView(lines, h, 0), "\n")
		}
		sel := clampIndex(m.local.idx, len(m.local.results))
		var detail []string
		if len(m.local.results) > 0 {
			for _, l := range wrapText(m.local.results[sel].Path, w-6) {
				detail = append(detail, "  "+s.muted().Render(l))
			}
		}
		lines = append(lines, "")
		listH := h - len(lines) - len(detail) - 1
		if listH < 1 {
			listH = 1
		}
		if listH > len(m.local.results) {
			listH = len(m.local.results)
		}
		start := windowStart(len(m.local.results), listH, sel)
		for i := start; i < len(m.local.results) && i < start+listH; i++ {
			f := m.local.results[i]
			row := fmt.Sprintf("%s   %s", f.Name, formatBytes(uint64(f.Size)))
			lines = append(lines, s.option(row, i == sel && !preview, true, w))
		}
		lines = append(lines, "")
		lines = append(lines, detail...)
		return strings.Join(sliceForView(lines, h, 0), "\n")
	}
	return strings.Join(sliceForView(lines, h, 0), "\n")
}

// storeLocalOverlay renders the module name dialog and the installation
// progress of an ISO module over the App Store screen.
func (m *MainModel) storeLocalOverlay(w, bodyH int, lang string) (string, bool) {
	if !m.focusContent || m.activeTarget != targetAppStore || !m.local.open {
		return "", false
	}
	s := m.styles
	if m.local.installing || (m.st.busy && m.local.naming) {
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
		anim := m.cfg.Interface.Animations
		sp := spinnerText(m.frame, anim)
		lines := []string{"  " + s.accentBold().Render(sp+" "+m.st.busyMsg), "", "  " + s.searchBar(m.frame, textW, anim), ""}
		for _, l := range wrapText(i18n.T(lang, "The ISO image is copied to the server and the virtual machine module is created. For a Home Assistant installer ISO the included Home Assistant OS image is also written to the virtual disk. This can take a few minutes.", "Das ISO-Abbild wird auf den Server kopiert und das Modul für die virtuelle Maschine wird erstellt. Bei einem Home-Assistant-Installer-ISO wird zusätzlich das enthaltene Home-Assistant-OS-Abbild auf die virtuelle Festplatte geschrieben. Das kann einige Minuten dauern."), textW) {
			lines = append(lines, s.muted().Render(l))
		}
		return s.centeredPanel(i18n.T(lang, "Installing ISO module", "ISO-Modul wird erstellt"), strings.Join(lines, "\n"), w, bodyH, boxW), true
	}
	if !m.local.naming {
		return "", false
	}
	boxW := w - 8
	if boxW > 72 {
		boxW = 72
	}
	if boxW < 28 {
		boxW = w - 4
	}
	textW := boxW - 8
	if textW < 16 {
		textW = 16
	}
	inputW := boxW - 14
	if inputW < 16 {
		inputW = 16
	}
	if inputW > 50 {
		inputW = 50
	}
	m.local.nameInput.Width = inputW
	var lines []string
	isoLine := i18n.T(lang, "ISO image: ", "ISO-Abbild: ") + m.local.isoInfo.Name + "  (" + formatBytes(uint64(m.local.isoInfo.Size)) + ")"
	for _, l := range wrapText(isoLine, textW) {
		lines = append(lines, s.text().Render(l))
	}
	lines = append(lines, "")
	intro := i18n.T(lang,
		"OldPC2Cloud copies this ISO to the server and creates a virtual machine module for it. You can start it and open its console with View.",
		"OldPC2Cloud kopiert dieses ISO auf den Server und erstellt daraus ein Modul für eine virtuelle Maschine. Du kannst es starten und mit View seine Konsole öffnen.")
	for _, l := range wrapText(intro, textW) {
		lines = append(lines, s.muted().Render(l))
	}
	lines = append(lines, "")
	lines = append(lines, "  "+s.sectionLabel(i18n.T(lang, "Module name (for example HomeAssistant)", "Modulname (zum Beispiel HomeAssistant)")))
	lines = append(lines, "  "+m.local.nameInput.View())
	if m.local.nameErr != "" {
		lines = append(lines, "")
		lines = append(lines, s.errorLines(m.local.nameErr, textW-2)...)
	}
	return s.centeredPanel(i18n.T(lang, "Install ISO as module", "ISO als Modul installieren"), strings.Join(lines, "\n"), w, bodyH, boxW), true
}

// localFooter returns the key hints of the local file browser.
func (m *MainModel) localFooter(lang string) string {
	s := m.styles
	back := i18n.T(lang, "Back", "Zurück")
	selectLabel := i18n.T(lang, "Select", "Auswählen")
	if m.local.naming {
		return s.keyHints("Enter|"+i18n.T(lang, "Install", "Installieren"), "Esc|"+i18n.T(lang, "Cancel", "Abbrechen"))
	}
	switch m.local.view {
	case localViewSearch:
		return s.keyHints("Enter|"+i18n.T(lang, "Search", "Suchen"), "Esc|"+i18n.T(lang, "Cancel", "Abbrechen"))
	case localViewResults:
		return s.keyHints("↑↓|"+selectLabel, "Enter|"+i18n.T(lang, "Install", "Installieren"), "S|"+i18n.T(lang, "Search again", "Neu suchen"), "Esc|"+back)
	case localViewDir:
		return s.keyHints("↑↓|"+selectLabel, "Enter|"+i18n.T(lang, "Open / Install", "Öffnen / Installieren"), "S|"+i18n.T(lang, "Search", "Suchen"), "R|"+i18n.T(lang, "Refresh", "Aktualisieren"), "Esc|"+back)
	default:
		return s.keyHints("↑↓|"+selectLabel, "Enter|"+i18n.T(lang, "Open", "Öffnen"), "S|"+i18n.T(lang, "Search ISO files", "ISO-Dateien suchen"), "R|"+i18n.T(lang, "Refresh", "Aktualisieren"), "Esc|"+back)
	}
}
