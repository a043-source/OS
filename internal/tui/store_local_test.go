package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/localfiles"
	"oldpc2cloud/internal/modules"
	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/testutil"
	"oldpc2cloud/internal/vmm"
)

func writeLocalTestISO(t *testing.T, path string, size int) {
	t.Helper()
	if size <= 0 {
		size = 128 << 10
	}
	data := make([]byte, size)
	copy(data[32769:], "CD001")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func touchLocalFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newLocalTestModel(t *testing.T, runner *testutil.FakeRunner) (*MainModel, paths.Paths) {
	t.Helper()
	env, p := newTestEnv(t, runner)
	cfg := config.Default()
	cfg.System.Language = config.LanguageEnglish
	m := newMainModel(env, cfg)
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 34})
	m.Update(snapshotMsg{snap: sampleSnapshot()})
	return m, p
}

func openStoreForLocal(t *testing.T, m *MainModel) {
	t.Helper()
	m.menuIdx = 1
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.focusContent || m.activeTarget != targetAppStore {
		t.Fatalf("App Store did not open: focus=%v target=%v", m.focusContent, m.activeTarget)
	}
}

func localKey(text string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)}
}

func testCallsContain(calls []testutil.Call, prefix string) bool {
	for _, c := range calls {
		if strings.HasPrefix(strings.Join(c.Args, " "), prefix) {
			return true
		}
	}
	return false
}

func TestLocalISOInstallFlow(t *testing.T) {
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if name == "systemctl" && len(args) > 0 && args[0] == "show" {
			return "LoadState=loaded\nActiveState=inactive\nSubState=dead\nUnitFileState=enabled\n", nil
		}
		if name == "lsblk" {
			return `{"blockdevices":[]}`, nil
		}
		return "", nil
	}}
	m, p := newLocalTestModel(t, runner)
	iso := filepath.Join(localfiles.ImportDir(p), "HomeAssistant.iso")
	writeLocalTestISO(t, iso, 128<<10)
	openStoreForLocal(t, m)

	// L opens the local file browser on the drive list.
	cmd := m.Update(localKey("l"))
	if cmd == nil {
		t.Fatal("L did not start a drive scan")
	}
	m.Update(collectOne(t, cmd, 5*time.Second))
	if !m.local.open || m.local.view != localViewPlaces {
		t.Fatalf("local browser not on the drive list: open=%v view=%v", m.local.open, m.local.view)
	}
	view := stripANSI(m.View(110, 34))
	mustContain(t, view, "Local files", "drive list")
	mustContain(t, view, "USB drives are mounted read-only", "drive list intro")

	// Enter opens the import folder.
	cmd = m.Update(keyMsg(tea.KeyEnter))
	if cmd == nil {
		t.Fatal("Enter on the local folder did not list its files")
	}
	m.Update(collectOne(t, cmd, 2*time.Second))
	if m.local.view != localViewDir {
		t.Fatalf("view = %v, want folder view", m.local.view)
	}
	view = stripANSI(m.View(110, 34))
	mustContain(t, view, "HomeAssistant.iso", "ISO in the folder")
	mustContain(t, view, "Enter installs it as a module", "ISO detail hint")

	// Enter on the ISO opens the module name dialog with a suggestion.
	m.Update(keyMsg(tea.KeyEnter))
	if !m.local.naming {
		t.Fatal("Enter on the ISO did not open the module name dialog")
	}
	view = stripANSI(m.View(110, 34))
	mustContain(t, view, "Install ISO as module", "name dialog title")
	mustContain(t, view, "Module name (for example HomeAssistant)", "name dialog label")
	if got := m.local.nameInput.Value(); got != "HomeAssistant" {
		t.Errorf("suggested module name = %q, want HomeAssistant", got)
	}
	m.Update(keyMsg(tea.KeyEscape))
	if m.local.naming || m.local.view != localViewDir {
		t.Fatalf("Esc did not cancel the name dialog: naming=%v view=%v", m.local.naming, m.local.view)
	}

	// Open the dialog again, type the name and confirm.
	m.Update(keyMsg(tea.KeyEnter))
	if !m.local.naming {
		t.Fatal("second Enter on the ISO did not open the name dialog")
	}
	m.local.nameInput.SetValue("")
	m.Update(localKey("HomeAssistant"))
	if got := m.local.nameInput.Value(); got != "HomeAssistant" {
		t.Fatalf("typed module name = %q, want HomeAssistant", got)
	}
	cmd = m.Update(keyMsg(tea.KeyEnter))
	if cmd == nil || !m.local.installing || !m.st.busy {
		t.Fatalf("Enter did not start the install: cmd=%v installing=%v busy=%v nameErr=%q", cmd != nil, m.local.installing, m.st.busy, m.local.nameErr)
	}
	view = stripANSI(m.View(110, 34))
	mustContain(t, view, "Installing ISO module", "progress dialog")

	msgs := collectBatch(t, cmd, 15*time.Second)
	var installRes *localInstallMsg
	for i := range msgs {
		if r, ok := msgs[i].(localInstallMsg); ok {
			installRes = &r
		}
	}
	if installRes == nil {
		t.Fatalf("install did not finish: %#v", msgs)
	}
	if installRes.err != nil {
		t.Fatalf("InstallISO failed: %v", installRes.err)
	}
	cmd = m.Update(*installRes)
	if m.local.installing || m.st.busy || m.local.open {
		t.Errorf("state after install: installing=%v busy=%v open=%v", m.local.installing, m.st.busy, m.local.open)
	}
	if m.activeTarget != targetModule || m.activeModuleID != "homeassistant" || m.mod.view != modViewDetail {
		t.Fatalf("not on the new module page: target=%v id=%q view=%v", m.activeTarget, m.activeModuleID, m.mod.view)
	}
	if !strings.Contains(m.mod.notice, "was created from HomeAssistant.iso") {
		t.Errorf("notice = %q, want created-from notice", m.mod.notice)
	}
	if cmd != nil {
		for _, msg := range collectBatch(t, cmd, 5*time.Second) {
			m.Update(msg)
		}
	}

	// The module files, ISO copy and service unit exist; the unit is enabled
	// but not started.
	modDir := filepath.Join(p.ModulesDir(), "homeassistant")
	stateDir := filepath.Join(p.ModuleStateDir(), "homeassistant")
	for _, path := range []string{
		filepath.Join(modDir, "module.json"),
		filepath.Join(modDir, "vm.json"),
		filepath.Join(stateDir, "image", "HomeAssistant.iso"),
		filepath.Join(stateDir, "config.json"),
		p.ModuleUnitFile("homeassistant"),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("installed file %s missing: %v", path, err)
		}
	}
	systemctl := runner.CallsNamed("systemctl")
	if !testCallsContain(systemctl, "enable oldpc2cloud-module-homeassistant.service") {
		t.Errorf("VM unit was not enabled: %+v", systemctl)
	}
	if testCallsContain(systemctl, "start oldpc2cloud-module-homeassistant.service") {
		t.Errorf("VM module was started before the user pressed Start: %+v", systemctl)
	}

	// The standard module page shows the actions and the VM summary.
	view = stripANSI(m.View(110, 34))
	mustContain(t, view, "HomeAssistant", "module title")
	mustContain(t, view, "Start service", "start action")
	mustContain(t, view, "View (VM console)", "VM console action")
	mustContain(t, view, "ISO image", "ISO summary label")
	mustContain(t, view, "HomeAssistant.iso", "ISO summary")
	mustContain(t, view, "2048 MB RAM, 2 CPU(s), 16 GB disk", "VM size summary")

	// Stopped VM: View asks to start the module first.
	for i := 0; i < 3; i++ {
		m.Update(keyMsg(tea.KeyDown))
	}
	if m.mod.detailIdx != 3 {
		t.Fatalf("detail cursor = %d, want 3 (View)", m.mod.detailIdx)
	}
	m.Update(keyMsg(tea.KeyEnter))
	if !strings.Contains(m.mod.errMsg, "Start the module first") {
		t.Errorf("View on a stopped VM error = %q, want start-first hint", m.mod.errMsg)
	}

	// The network mode and web address come from runtime.json.
	if err := vmm.WriteRuntime(stateDir, vmm.RuntimeInfo{Mode: "nat", Uplink: "wlan0", HostForwards: []int{8123}, WebPort: 8123, HostIP: "192.168.1.50"}); err != nil {
		t.Fatal(err)
	}
	m.mod.errMsg = ""
	m.mod.notice = ""
	view = stripANSI(m.View(110, 34))
	mustContain(t, view, "NAT via wlan0", "NAT network summary")
	mustContain(t, view, "http://192.168.1.50:8123", "NAT web address")
	if err := vmm.WriteRuntime(stateDir, vmm.RuntimeInfo{Mode: "lan", Uplink: "eth0", WebPort: 8123}); err != nil {
		t.Fatal(err)
	}
	m.mod.detailIdx = 0
	view = stripANSI(m.View(110, 34))
	mustContain(t, view, "LAN, bridged via eth0", "LAN network summary")
	mustContain(t, view, "http://<VM-IP>:8123", "LAN web address")

	// Running VM: View takes over the terminal. The preview guards refuse to
	// start a real console process.
	m.mod.statuses = map[string]modules.ServiceState{
		"homeassistant": {LoadState: "loaded", ActiveState: "active", SubState: "running", UnitFileState: "enabled"},
	}
	m.mod.detailIdx = 3
	m.mod.errMsg = ""
	m.mod.notice = ""
	m.Update(keyMsg(tea.KeyEnter))
	if !strings.Contains(m.mod.errMsg, "disabled in preview mode") {
		t.Errorf("View in preview mode error = %q, want preview message", m.mod.errMsg)
	}

	// Returning from the console shows a notice and refreshes the status.
	m.mod.detailIdx = 0
	cmd = m.Update(vmConsoleDoneMsg{id: "homeassistant"})
	if cmd == nil || !strings.Contains(m.mod.notice, "Returned from the VM console") {
		t.Errorf("vmConsoleDoneMsg: cmd=%v notice=%q", cmd != nil, m.mod.notice)
	}
}

func TestLocalBrowserSearchAndHiddenFiles(t *testing.T) {
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if name == "lsblk" {
			return `{"blockdevices":[]}`, nil
		}
		return "", nil
	}}
	m, p := newLocalTestModel(t, runner)
	importDir := localfiles.ImportDir(p)
	writeLocalTestISO(t, filepath.Join(importDir, "sub", "home-assistant-16.0.iso"), 128<<10)
	touchLocalFile(t, filepath.Join(importDir, "sub", "notes.txt"))
	writeLocalTestISO(t, filepath.Join(importDir, "other.iso"), 128<<10)
	openStoreForLocal(t, m)

	m.Update(collectOne(t, m.Update(localKey("l")), 5*time.Second))
	m.Update(collectOne(t, m.Update(keyMsg(tea.KeyEnter)), 2*time.Second))
	view := stripANSI(m.View(110, 34))
	mustContain(t, view, "sub/", "subfolder")
	mustContain(t, view, "other.iso", "top-level ISO")
	mustNotContain(t, view, "notes.txt", "file inside a closed folder")

	// Enter opens the subfolder; non-ISO files are hidden with a note.
	m.Update(collectOne(t, m.Update(keyMsg(tea.KeyEnter)), 2*time.Second))
	if m.local.dir != filepath.Join(importDir, "sub") {
		t.Fatalf("folder = %q, want sub", m.local.dir)
	}
	view = stripANSI(m.View(110, 34))
	mustContain(t, view, "home-assistant-16.0.iso", "ISO in subfolder")
	mustNotContain(t, view, "notes.txt", "non-ISO file")
	mustContain(t, view, "1 other file(s) are hidden", "hidden file note")

	// Search for "home": only the matching ISO is listed.
	m.Update(localKey("s"))
	if m.local.view != localViewSearch {
		t.Fatalf("view = %v, want search input", m.local.view)
	}
	m.Update(localKey("home"))
	searchCmd := m.Update(keyMsg(tea.KeyEnter))
	if searchCmd == nil || !m.local.searching {
		t.Fatalf("Enter did not start the search: cmd=%v searching=%v", searchCmd != nil, m.local.searching)
	}
	m.Update(collectOne(t, searchCmd, 5*time.Second))
	view = stripANSI(m.View(110, 34))
	mustContain(t, view, "1 ISO file(s) found", "search summary")
	mustContain(t, view, "home-assistant-16.0.iso", "search result")
	mustNotContain(t, view, "other.iso", "non-matching ISO in results")

	// Enter on the result opens the name dialog with a name from the file.
	m.Update(keyMsg(tea.KeyEnter))
	if !m.local.naming {
		t.Fatal("Enter on a search result did not open the name dialog")
	}
	if got := m.local.nameInput.Value(); got != "Home-assistant-16.0" {
		t.Errorf("suggested module name = %q, want Home-assistant-16.0", got)
	}
	m.Update(keyMsg(tea.KeyEscape))
	if m.local.naming || m.local.view != localViewResults {
		t.Fatalf("Esc after the name dialog: naming=%v view=%v", m.local.naming, m.local.view)
	}
	m.Update(keyMsg(tea.KeyEscape))
	if m.local.view != localViewDir {
		t.Fatalf("Esc on results: view=%v, want folder", m.local.view)
	}

	// Esc walks up one folder, then to the drive list, then closes the browser
	// while the App Store stays open.
	cmd := m.Update(keyMsg(tea.KeyEscape))
	if m.local.view != localViewDir || m.local.dir != importDir {
		t.Fatalf("Esc in subfolder: view=%v dir=%q, want folder view at import dir", m.local.view, m.local.dir)
	}
	if cmd != nil {
		m.Update(collectOne(t, cmd, 2*time.Second))
	}
	m.Update(keyMsg(tea.KeyEscape))
	if m.local.view != localViewPlaces {
		t.Fatalf("Esc in import folder: view=%v, want drive list", m.local.view)
	}
	m.Update(keyMsg(tea.KeyEscape))
	if m.local.open || !m.focusContent || m.activeTarget != targetAppStore {
		t.Errorf("Esc on drive list: open=%v focus=%v target=%v, want App Store without local browser", m.local.open, m.focusContent, m.activeTarget)
	}
}

func TestLocalRejectsInvalidISOAndDuplicateName(t *testing.T) {
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if name == "lsblk" {
			return `{"blockdevices":[]}`, nil
		}
		return "", nil
	}}
	m, p := newLocalTestModel(t, runner)
	importDir := localfiles.ImportDir(p)
	writeLocalTestISO(t, filepath.Join(importDir, "HomeAssistant.iso"), 128<<10)
	touchLocalFile(t, filepath.Join(importDir, "broken.iso"))
	writeTestModule(t, p, "homeassistant", "Home Assistant", "1.0.0", nil, false, false)
	openStoreForLocal(t, m)

	m.Update(collectOne(t, m.Update(localKey("l")), 5*time.Second))
	m.Update(collectOne(t, m.Update(keyMsg(tea.KeyEnter)), 2*time.Second))
	view := stripANSI(m.View(110, 34))
	mustContain(t, view, "broken.iso", "broken ISO in folder")
	mustContain(t, view, "HomeAssistant.iso", "valid ISO in folder")

	// First entry is broken.iso: it is rejected before the name dialog.
	m.Update(keyMsg(tea.KeyEnter))
	if m.local.naming {
		t.Fatal("broken ISO opened the module name dialog")
	}
	if !strings.Contains(m.local.errMsg, "cannot be used as a module image") {
		t.Errorf("broken ISO error = %q", m.local.errMsg)
	}

	// Second entry is the valid ISO; its suggested id already exists.
	m.Update(keyMsg(tea.KeyDown))
	if m.local.errMsg != "" {
		t.Errorf("error message was not cleared by moving the cursor: %q", m.local.errMsg)
	}
	m.Update(keyMsg(tea.KeyEnter))
	if !m.local.naming {
		t.Fatalf("valid ISO did not open the name dialog: err=%q", m.local.errMsg)
	}
	if got := m.local.nameInput.Value(); got != "HomeAssistant" {
		t.Errorf("suggested name = %q, want HomeAssistant", got)
	}
	m.Update(keyMsg(tea.KeyEnter))
	if m.local.installing {
		t.Fatal("duplicate module name started an installation")
	}
	if !strings.Contains(m.local.nameErr, "already exists") {
		t.Errorf("duplicate name error = %q, want already exists", m.local.nameErr)
	}
	view = stripANSI(m.View(110, 34))
	mustContain(t, view, "already exists", "duplicate name error in dialog")

	// A name without usable characters is rejected too.
	m.local.nameInput.SetValue("!")
	m.Update(keyMsg(tea.KeyEnter))
	if m.local.installing || !strings.Contains(m.local.nameErr, "not usable") {
		t.Errorf("invalid name: installing=%v nameErr=%q", m.local.installing, m.local.nameErr)
	}
}

func TestLocalScanErrorStopsSpinner(t *testing.T) {
	runner := &testutil.FakeRunner{}
	m, p := newLocalTestModel(t, runner)
	openStoreForLocal(t, m)
	m.local.open = true
	m.local.view = localViewPlaces
	m.local.scanning = true
	m.local.places = []localfiles.Place{{Name: "Local files", Path: localfiles.ImportDir(p), Source: "local"}}
	view := stripANSI(m.View(110, 34))
	mustContain(t, view, "Looking for USB drives", "scan spinner")

	cmd := m.Update(localPlacesMsg{places: m.local.places, err: errors.New("lsblk is not installed"), auto: false})
	if cmd != nil {
		t.Errorf("failed manual scan returned a command")
	}
	if m.local.scanning {
		t.Error("manual scan failure left the spinner running")
	}
	if !strings.Contains(m.local.scanErr, "lsblk is not installed") {
		t.Errorf("scan error = %q, want lsblk error", m.local.scanErr)
	}
	view = stripANSI(m.View(110, 34))
	mustNotContain(t, view, "Looking for USB drives", "spinner after failed scan")
	mustContain(t, view, "Some drives could not be read", "scan error message")

	// A failed automatic scan never leaves the spinner or polling stuck either.
	m.local.scanning = true
	m.Update(localPlacesMsg{places: m.local.places, err: errors.New("lsblk is not installed"), auto: true})
	if m.local.scanning {
		t.Error("automatic scan failure left the spinner running")
	}
}

func TestLocalUSBPlugInOpensBrowser(t *testing.T) {
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if name == "lsblk" {
			return `{"blockdevices":[]}`, nil
		}
		return "", nil
	}}
	m, p := newLocalTestModel(t, runner)
	importDir := localfiles.ImportDir(p)
	usbDir := filepath.Join(t.TempDir(), "HAOS")
	writeLocalTestISO(t, filepath.Join(usbDir, "haos_generic-x86-64-16.0.iso"), 128<<10)
	local := localfiles.Place{Name: "Local files", Path: importDir, Source: "local"}
	usb := localfiles.Place{Name: "USB: HAOS", Path: usbDir, Source: "usb", Device: "/dev/sdb1"}

	// The first automatic scan only records the baseline: a stick that is
	// already attached at start does not open the browser by surprise.
	if cmd := m.Update(localPlacesMsg{places: []localfiles.Place{local, usb}, auto: true}); cmd != nil || m.local.open {
		t.Fatalf("baseline scan opened the browser: open=%v cmd=%v", m.local.open, cmd != nil)
	}
	// Unplug the stick.
	if cmd := m.Update(localPlacesMsg{places: []localfiles.Place{local}, auto: true}); cmd != nil || m.local.open {
		t.Fatalf("unplug scan opened the browser: open=%v cmd=%v", m.local.open, cmd != nil)
	}
	// Plug it in: the App Store opens the file manager on the stick.
	cmd := m.Update(localPlacesMsg{places: []localfiles.Place{local, usb}, auto: true})
	if cmd == nil {
		t.Fatal("plugging in a USB drive did not open the browser")
	}
	if !m.local.open || !m.focusContent || m.activeTarget != targetAppStore {
		t.Fatalf("browser not open after plug-in: open=%v focus=%v target=%v", m.local.open, m.focusContent, m.activeTarget)
	}
	if m.local.view != localViewDir || m.local.dir != usbDir {
		t.Fatalf("browser view=%v dir=%q, want folder view of %s", m.local.view, m.local.dir, usbDir)
	}
	if !strings.Contains(m.local.notice, "USB: HAOS was plugged in") {
		t.Errorf("plug-in notice = %q", m.local.notice)
	}
	m.Update(collectOne(t, cmd, 2*time.Second))
	view := stripANSI(m.View(110, 34))
	mustContain(t, view, "haos_generic-x86-64-16.0.iso", "ISO on the USB stick")
	mustContain(t, view, "Folder: ", "folder breadcrumb")

	// While a module operation is in progress the browser stays closed.
	m2, p2 := newLocalTestModel(t, runner)
	local2 := localfiles.Place{Name: "Local files", Path: localfiles.ImportDir(p2), Source: "local"}
	usb2 := localfiles.Place{Name: "USB: HAOS", Path: usbDir, Source: "usb", Device: "/dev/sdb1"}
	m2.Update(localPlacesMsg{places: []localfiles.Place{local2}, auto: true})
	m2.mod.busy = true
	if cmd := m2.Update(localPlacesMsg{places: []localfiles.Place{local2, usb2}, auto: true}); cmd != nil || m2.local.open {
		t.Errorf("browser opened during a module operation: open=%v cmd=%v", m2.local.open, cmd != nil)
	}
}

func TestModulesScreenViewActionOnlyForVMModules(t *testing.T) {
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if name == "systemctl" && len(args) > 0 && args[0] == "show" {
			return "LoadState=loaded\nActiveState=active\nSubState=running\nUnitFileState=enabled\n", nil
		}
		return "", nil
	}}
	env, p := newTestEnv(t, runner)
	cfg := config.Default()
	cfg.System.Language = config.LanguageEnglish
	writeTestModule(t, p, "file-server", "File Server", "1.0.0", nil, true, true)
	writeTestModule(t, p, "homeassistant", "Home Assistant", "1.0.0", nil, true, true)
	if err := os.WriteFile(filepath.Join(p.ModulesDir(), "homeassistant", "vm.json"), []byte(`{"iso":"image/HomeAssistant.iso","web_port":8123}`), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newMainModel(env, cfg)
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 34})
	m.Update(snapshotMsg{snap: sampleSnapshot()})

	// Open Installed Modules from the main menu.
	modMenuIdx := -1
	for i, it := range m.menuItems() {
		if it.target == targetModules {
			modMenuIdx = i
			break
		}
	}
	if modMenuIdx < 0 {
		t.Fatalf("menu has no Installed Modules entry: %+v", m.menuItems())
	}
	m.menuIdx = modMenuIdx
	cmd := m.Update(keyMsg(tea.KeyEnter))
	if cmd == nil || !m.focusContent || m.activeTarget != targetModules {
		t.Fatalf("Installed Modules did not open: focus=%v target=%v cmd=%v", m.focusContent, m.activeTarget, cmd != nil)
	}
	for _, msg := range collectBatch(t, cmd, 3*time.Second) {
		m.Update(msg)
	}
	if m.mod.busy {
		t.Fatal("module status refresh did not finish")
	}

	// Regular module: six actions, no View row, logs/config/uninstall stay at
	// their usual positions.
	fsIdx := -1
	for i, mod := range m.modules {
		if mod.ID == "file-server" {
			fsIdx = i
		}
	}
	if fsIdx < 0 {
		t.Fatalf("file-server not loaded: %+v", m.modules)
	}
	m.mod.listIdx = fsIdx
	m.Update(keyMsg(tea.KeyEnter))
	if m.mod.view != modViewDetail || m.mod.selectedID != "file-server" {
		t.Fatalf("file-server detail not open: view=%v selected=%q", m.mod.view, m.mod.selectedID)
	}
	fsMod, _ := m.findModule("file-server")
	items := m.moduleActionItems(fsMod)
	wantPlain := []string{"Start service", "Stop service", "Restart service", "View logs", "View configuration", "Uninstall module"}
	if len(items) != len(wantPlain) {
		t.Fatalf("regular module actions = %+v, want %d actions", items, len(wantPlain))
	}
	for i, want := range wantPlain {
		if items[i].label != want {
			t.Errorf("regular action %d = %q, want %q", i, items[i].label, want)
		}
		if items[i].kind == modActView {
			t.Error("regular module has a View action")
		}
		if !items[i].enabled {
			t.Errorf("regular action %d (%s) is disabled although the service is active", i, items[i].label)
		}
	}
	m.mod.detailIdx = 3
	if cmd := m.Update(keyMsg(tea.KeyEnter)); cmd == nil || !m.mod.busy {
		t.Fatalf("index 3 of a regular module is not View logs (busy=%v)", m.mod.busy)
	}
	m.mod.busy = false
	m.mod.detailIdx = 4
	if cmd := m.Update(keyMsg(tea.KeyEnter)); cmd == nil || !m.mod.busy {
		t.Fatalf("index 4 of a regular module is not View configuration (busy=%v)", m.mod.busy)
	}
	m.mod.busy = false
	m.mod.detailIdx = 5
	m.Update(keyMsg(tea.KeyEnter))
	if m.mod.overlay != modOverlayUninstall {
		t.Fatalf("index 5 of a regular module is not Uninstall (overlay=%v)", m.mod.overlay)
	}
	m.mod.overlay = modOverlayNone

	// VM module: seven actions with View (VM console) at index 3.
	haMod, ok := m.findModule("homeassistant")
	if !ok || !haMod.IsVM() {
		t.Fatalf("homeassistant is not a VM module: %+v", haMod)
	}
	vmItems := m.moduleActionItems(haMod)
	wantVM := []string{"Start service", "Stop service", "Restart service", "View (VM console)", "View logs", "View configuration", "Uninstall module"}
	if len(vmItems) != len(wantVM) {
		t.Fatalf("VM module actions = %+v, want %d actions", vmItems, len(wantVM))
	}
	for i, want := range wantVM {
		if vmItems[i].label != want {
			t.Errorf("VM action %d = %q, want %q", i, vmItems[i].label, want)
		}
		if !vmItems[i].enabled {
			t.Errorf("VM action %d (%s) is disabled although the service is active", i, vmItems[i].label)
		}
	}
	if vmItems[3].kind != modActView {
		t.Errorf("VM action 3 kind = %v, want View", vmItems[3].kind)
	}

	// The detail cursor can reach the new last row (Uninstall at index 6).
	m.mod.view = modViewDetail
	m.mod.fromMenu = true
	m.mod.selectedID = "homeassistant"
	m.mod.detailIdx = 0
	m.mod.errMsg = ""
	m.mod.notice = ""
	for i := 0; i < 10; i++ {
		m.Update(keyMsg(tea.KeyDown))
	}
	if m.mod.detailIdx != 6 {
		t.Errorf("detail cursor = %d, want 6 (last action of a VM module)", m.mod.detailIdx)
	}
	view := stripANSI(m.View(110, 34))
	mustContain(t, view, "View (VM console)", "VM action label")
	mustContain(t, view, "ISO image", "VM summary label")
	mustContain(t, view, "HomeAssistant.iso", "ISO name in summary")
	mustContain(t, view, "2048 MB RAM, 2 CPU(s), 16 GB disk", "VM size in summary")

	// Stopped VM: View is disabled and explains why.
	m.mod.statuses = map[string]modules.ServiceState{
		"homeassistant": {LoadState: "loaded", ActiveState: "inactive", SubState: "dead", UnitFileState: "enabled"},
	}
	m.mod.detailIdx = 3
	m.Update(keyMsg(tea.KeyEnter))
	if !strings.Contains(m.mod.errMsg, "Start the module first") {
		t.Errorf("View on a stopped VM error = %q", m.mod.errMsg)
	}
	if vmStopped := m.moduleActionItems(haMod); vmStopped[3].enabled {
		t.Error("View action is enabled while the VM service is stopped")
	}
	m.mod.detailIdx = 0
}
