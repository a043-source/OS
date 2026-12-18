package tui

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/network"
	"oldpc2cloud/internal/onboarding"
	"oldpc2cloud/internal/testutil"
)

func pressKeys(m *MainModel, keys ...tea.KeyType) tea.Cmd {
	var cmd tea.Cmd
	for _, k := range keys {
		cmd = m.Update(tea.KeyMsg{Type: k})
	}
	return cmd
}

func pressRunes(m *MainModel, text string) tea.Cmd {
	return m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
}

func TestDashboardAndMenuScreens(t *testing.T) {
	env, _ := newTestEnv(t, &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		return "", nil
	}})
	m := seedMain(t, env, nil)
	if m.width != 100 || m.height != 30 {
		t.Fatalf("size = %dx%d", m.width, m.height)
	}

	// Feed deterministic system data through the real message path.
	m.Update(snapshotMsg{snap: sampleSnapshot()})
	ifaces := []network.Interface{
		{Device: "eth0", Type: "ethernet", State: "connected", Connection: "Wired connection 1", IPv4: []string{"192.168.1.50/24"}, Gateway: "192.168.1.1"},
	}
	m.Update(ifacesMsg{ifaces: ifaces})

	dash := stripANSI(m.View(100, 30))
	for _, want := range []string{"Dashboard", "oldpc-server", "4 cores", "42%", "25%", "Disk /", "Uptime", "Network", "eth0", "192.168.1.50", "Modules"} {
		mustContain(t, dash, want, "dashboard view")
	}
	mustContain(t, dash, "2.0 GiB / 8.0 GiB", "dashboard memory")
	mustNotContain(t, dash, "CPU --", "dashboard view with data")

	// App Store preview is clearly Coming Soon and lists no fake applications.
	pressKeys(m, tea.KeyDown)
	store := stripANSI(m.View(100, 30))
	mustContain(t, store, "COMING SOON", "App Store preview")
	mustContain(t, store, "No apps are", "App Store preview")
	mustContain(t, store, "Install modules - Coming Soon", "App Store preview")
	for _, fake := range []string{"Minecraft Server", "File Server", "AdBlock DNS", "Download"} {
		mustNotContain(t, store, fake, "App Store preview")
	}
	// Opening and closing the App Store content works.
	pressKeys(m, tea.KeyEnter)
	if !m.focusContent || m.activeTarget != targetAppStore {
		t.Fatalf("App Store not opened: focus=%v target=%v", m.focusContent, m.activeTarget)
	}
	storeFull := stripANSI(m.View(80, 24))
	mustContain(t, storeFull, "COMING SOON", "App Store screen")
	mustContain(t, storeFull, "No apps are", "App Store body")
	// At 80x24 the page scrolls; the disabled action is reachable with PgDn.
	pressKeys(m, tea.KeyPgDown, tea.KeyPgDown, tea.KeyPgDown, tea.KeyPgDown)
	storeScrolled := stripANSI(m.View(80, 24))
	mustContain(t, storeScrolled, "Install modules - Coming Soon", "App Store disabled action")
	pressKeys(m, tea.KeyEsc)
	if m.focusContent {
		t.Fatal("Esc did not close App Store content")
	}

	// Installed Modules preview (empty state).
	pressKeys(m, tea.KeyDown)
	modsPreview := stripANSI(m.View(100, 30))
	mustContain(t, modsPreview, "Installed Modules", "modules preview")
	mustContain(t, modsPreview, "No modules are installed.", "modules preview empty state")

	// Storage screen: real filesystem list; selection moves to /home.
	pressKeys(m, tea.KeyDown, tea.KeyDown) // Storage is index 4
	pressKeys(m, tea.KeyEnter)
	if !m.focusContent || m.activeTarget != targetStorage {
		t.Fatalf("Storage not opened: focus=%v target=%v", m.focusContent, m.activeTarget)
	}
	storage := stripANSI(m.View(100, 30))
	mustContain(t, storage, "/dev/sda1", "storage view")
	mustContain(t, storage, "/home", "storage view")
	mustContain(t, storage, "95%", "storage view")
	mustContain(t, storage, "Mounted: 2", "storage view")
	pressKeys(m, tea.KeyDown)
	if m.sto.sel != 1 {
		t.Fatalf("storage selection = %d, want 1", m.sto.sel)
	}
	home := stripANSI(m.View(100, 30))
	mustContain(t, home, "475 GiB / 500 GiB", "storage detail for /home")
	mustContain(t, home, "Critical", "storage detail warning")
	pressKeys(m, tea.KeyEsc)

	// System Information screen shows snapshot details.
	pressKeys(m, tea.KeyDown, tea.KeyEnter) // index 5
	if !m.focusContent || m.activeTarget != targetSystem {
		t.Fatalf("System Information not opened: focus=%v target=%v", m.focusContent, m.activeTarget)
	}
	sys := stripANSI(m.View(100, 30))
	for _, want := range []string{"Debian GNU/Linux 13 (trixie)", "6.12.0-amd64", "amd64", "Quad Core Test CPU", "8.0 GiB"} {
		mustContain(t, sys, want, "system information view")
	}
	pressKeys(m, tea.KeyEsc)
	if m.focusContent {
		t.Fatal("Esc did not close System Information")
	}

	// Dashboard opens as a scrollable content screen with Esc back.
	pressKeys(m, tea.KeyUp, tea.KeyUp, tea.KeyUp, tea.KeyUp, tea.KeyUp)
	if m.menuIdx != 0 {
		t.Fatalf("menuIdx = %d, want 0", m.menuIdx)
	}
	pressKeys(m, tea.KeyEnter)
	if !m.focusContent || m.activeTarget != targetDashboard {
		t.Fatalf("Dashboard not opened: focus=%v target=%v", m.focusContent, m.activeTarget)
	}
	pressKeys(m, tea.KeyDown)
	if m.dashScroll != 1 {
		t.Errorf("dashboard scroll = %d, want 1", m.dashScroll)
	}
	pressKeys(m, tea.KeyEsc)
	if m.focusContent {
		t.Fatal("Esc did not close Dashboard")
	}
}

func TestSettingsEditSaveDiscardAndReadOnly(t *testing.T) {
	runner := &testutil.FakeRunner{}
	env, p := newTestEnv(t, runner)
	m := seedMain(t, env, nil)

	// Open Settings (index 6).
	pressKeys(m, tea.KeyDown, tea.KeyDown, tea.KeyDown, tea.KeyDown, tea.KeyDown, tea.KeyDown)
	if m.menuIdx != 6 {
		t.Fatalf("menuIdx = %d, want 6", m.menuIdx)
	}
	pressKeys(m, tea.KeyEnter)
	if !m.focusContent || m.activeTarget != targetSettings {
		t.Fatalf("Settings not opened")
	}
	catsView := stripANSI(m.View(100, 30))
	for _, want := range []string{"General", "Appearance", "Sounds", "Boot", "Network", "Storage", "Security", "Updates", "App Store", "Advanced", "[SOON]"} {
		mustContain(t, catsView, want, "settings categories")
	}

	// General -> Language -> Deutsch -> save.
	pressKeys(m, tea.KeyEnter)
	if m.set.mode != setModeFields {
		t.Fatalf("mode = %v, want fields", m.set.mode)
	}
	pressKeys(m, tea.KeyDown, tea.KeyDown, tea.KeyEnter)
	if m.set.overlay != setOverlaySelect {
		t.Fatalf("overlay = %v, want select", m.set.overlay)
	}
	pressKeys(m, tea.KeyDown, tea.KeyEnter)
	if m.set.draft.System.Language != config.LanguageGerman {
		t.Fatalf("draft language = %q", m.set.draft.System.Language)
	}
	if !m.set.dirty {
		t.Fatal("language change should mark settings dirty")
	}
	// Invalid? Language is a select; Save row is last (index 4).
	pressKeys(m, tea.KeyEnd)
	if m.set.fieldIdx != 4 {
		t.Fatalf("fieldIdx = %d, want Save row 4", m.set.fieldIdx)
	}
	cmd := pressKeys(m, tea.KeyEnter)
	if cmd == nil || !m.set.applying {
		t.Fatalf("save did not start applying: cmd=%v applying=%v msg=%q level=%d", cmd != nil, m.set.applying, m.set.message, m.set.msgLevel)
	}
	msg := cmd()
	applied, ok := msg.(settingsAppliedMsg)
	if !ok {
		t.Fatalf("save message = %T", msg)
	}
	m.Update(applied)
	if m.set.applying || m.set.msgLevel != 1 {
		t.Fatalf("after save: applying=%v level=%d msg=%q", m.set.applying, m.set.msgLevel, m.set.message)
	}
	if m.cfg.System.Language != config.LanguageGerman {
		t.Fatalf("runtime language = %q", m.cfg.System.Language)
	}
	if saved, err := config.Load(p.ConfigFile()); err != nil || saved.System.Language != config.LanguageGerman {
		t.Fatalf("saved config language = %v, err=%v", saved, err)
	}
	german := stripANSI(m.View(100, 30))
	mustContain(t, german, "Einstellungen gespeichert", "settings message (German)")
	mustContain(t, german, "Allgemein", "localized settings field view")

	// Appearance -> Background -> White -> Accent -> Amber -> save; runtime styles update.
	pressKeys(m, tea.KeyEsc) // categories
	if m.set.mode != setModeCategories {
		t.Fatalf("Esc from clean fields should return to categories, mode=%v", m.set.mode)
	}
	pressKeys(m, tea.KeyDown, tea.KeyEnter) // Appearance
	if m.set.catIdx != 1 || m.set.mode != setModeFields {
		t.Fatalf("category=%d mode=%v, want Appearance fields", m.set.catIdx, m.set.mode)
	}
	pressKeys(m, tea.KeyEnter) // Background select
	if m.set.overlay != setOverlaySelect {
		t.Fatalf("theme overlay = %v", m.set.overlay)
	}
	pressKeys(m, tea.KeyDown, tea.KeyEnter) // white background
	if m.set.draft.Interface.Theme != "light" || !m.set.dirty {
		t.Fatalf("draft theme = %q dirty=%v", m.set.draft.Interface.Theme, m.set.dirty)
	}
	pressKeys(m, tea.KeyDown, tea.KeyEnter) // Accent color select
	if m.set.overlay != setOverlaySelect {
		t.Fatalf("accent overlay = %v", m.set.overlay)
	}
	pressKeys(m, tea.KeyDown, tea.KeyEnter) // amber
	if m.set.draft.Interface.Accent != "amber" {
		t.Fatalf("draft accent = %q", m.set.draft.Interface.Accent)
	}
	pressKeys(m, tea.KeyEnd)
	if m.set.fieldIdx != 6 {
		t.Fatalf("Appearance fieldIdx = %d, want Save row 6", m.set.fieldIdx)
	}
	cmd = pressKeys(m, tea.KeyEnter)
	if cmd == nil {
		t.Fatalf("theme save failed: %q (level %d)", m.set.message, m.set.msgLevel)
	}
	m.Update(cmd())
	if m.set.msgLevel != 1 || m.set.applying {
		t.Fatalf("theme save result: level=%d applying=%v msg=%q", m.set.msgLevel, m.set.applying, m.set.message)
	}
	if m.cfg.Interface.Theme != "light" || m.cfg.Interface.Accent != "amber" {
		t.Fatalf("runtime theme = %q accent = %q", m.cfg.Interface.Theme, m.cfg.Interface.Accent)
	}
	if m.styles.T.Accent != "#D99A2B" || m.styles.T.Background != "#FFFFFF" {
		t.Fatalf("runtime styles were not updated: accent=%q bg=%q", m.styles.T.Accent, m.styles.T.Background)
	}
	if saved, err := config.Load(p.ConfigFile()); err != nil || saved.Interface.Theme != "light" || saved.Interface.Accent != "amber" || saved.System.Language != config.LanguageGerman {
		t.Fatalf("saved theme config = %+v err=%v", saved, err)
	}

	// Toggle Animations off, then Esc -> discard overlay -> cancel -> still dirty.
	pressKeys(m, tea.KeyHome, tea.KeyDown, tea.KeyEnter)
	if m.set.draft.Interface.Animations {
		t.Fatal("Animations should be toggled off in draft")
	}
	if !m.set.dirty {
		t.Fatal("toggle should make settings dirty")
	}
	pressKeys(m, tea.KeyEsc)
	if m.set.overlay != setOverlayDiscard {
		t.Fatalf("overlay = %v, want discard confirmation", m.set.overlay)
	}
	discardView := stripANSI(m.View(80, 24))
	mustContain(t, discardView, "ungespeicherte Änderungen", "discard overlay context")
	mustContain(t, discardView, "Änderungen verwerfen?", "discard overlay title")
	pressKeys(m, tea.KeyEsc) // cancel discard
	if m.set.overlay != setOverlayNone || !m.set.dirty {
		t.Fatalf("cancel discard: overlay=%v dirty=%v", m.set.overlay, m.set.dirty)
	}
	pressKeys(m, tea.KeyEsc) // reopen discard
	if m.set.overlay != setOverlayDiscard {
		t.Fatalf("overlay = %v, want discard again", m.set.overlay)
	}
	pressKeys(m, tea.KeyRight, tea.KeyEnter) // confirm discard
	if m.set.overlay != setOverlayNone || m.set.dirty || m.set.mode != setModeCategories {
		t.Fatalf("discard result: overlay=%v dirty=%v mode=%v", m.set.overlay, m.set.dirty, m.set.mode)
	}
	if !m.set.draft.Interface.Animations || !m.cfg.Interface.Animations {
		t.Fatal("discarded draft should match saved configuration")
	}

	// General -> Hostname: invalid input is rejected, valid input saves.
	pressKeys(m, tea.KeyUp, tea.KeyEnter) // General fields
	if m.set.catIdx != 0 || m.set.mode != setModeFields {
		t.Fatalf("category=%d mode=%v, want General fields", m.set.catIdx, m.set.mode)
	}
	pressKeys(m, tea.KeyEnter) // hostname input overlay
	if m.set.overlay != setOverlayInput {
		t.Fatalf("overlay = %v, want input", m.set.overlay)
	}
	pressKeys(m, tea.KeyCtrlU)
	pressRunes(m, "BAD HOST")
	pressKeys(m, tea.KeyEnter)
	if m.set.overlay != setOverlayInput || m.set.inputErr == "" {
		t.Fatalf("invalid hostname accepted: overlay=%v err=%q", m.set.overlay, m.set.inputErr)
	}
	if m.set.draft.System.Hostname != "oldpc-server" {
		t.Fatalf("invalid hostname changed draft to %q", m.set.draft.System.Hostname)
	}
	invalidView := stripANSI(m.View(80, 24))
	mustContain(t, invalidView, "Kleinbuchstaben", "hostname validation error (German)")
	pressKeys(m, tea.KeyEsc)
	if m.set.overlay != setOverlayNone || m.set.dirty {
		t.Fatalf("cancel input: overlay=%v dirty=%v", m.set.overlay, m.set.dirty)
	}
	pressKeys(m, tea.KeyEnter)
	pressKeys(m, tea.KeyCtrlU)
	pressRunes(m, "new-host")
	pressKeys(m, tea.KeyEnter)
	if m.set.overlay != setOverlayNone || m.set.draft.System.Hostname != "new-host" || !m.set.dirty {
		t.Fatalf("valid hostname not applied to draft: overlay=%v draft=%q dirty=%v", m.set.overlay, m.set.draft.System.Hostname, m.set.dirty)
	}
	pressKeys(m, tea.KeyEnd)
	cmd = pressKeys(m, tea.KeyEnter)
	if cmd == nil {
		t.Fatalf("hostname save failed: %q (level %d)", m.set.message, m.set.msgLevel)
	}
	m.Update(cmd())
	if m.set.msgLevel != 1 || m.cfg.System.Hostname != "new-host" {
		t.Fatalf("hostname save: level=%d msg=%q cfg=%q", m.set.msgLevel, m.set.message, m.cfg.System.Hostname)
	}
	if saved, err := config.Load(p.ConfigFile()); err != nil || saved.System.Hostname != "new-host" {
		t.Fatalf("saved hostname = %v err=%v", saved, err)
	}
	mustContain(t, stripANSI(m.View(100, 30)), "new-host", "header after hostname save")
	if len(callsByBase(runner, "hostnamectl")) == 0 {
		t.Error("hostnamectl was not called to apply the new hostname")
	}

	// Updates category is read-only and clearly Coming Soon.
	pressKeys(m, tea.KeyEsc) // fields -> categories
	pressKeys(m, tea.KeyDown, tea.KeyDown, tea.KeyDown, tea.KeyDown, tea.KeyDown, tea.KeyDown, tea.KeyDown)
	if m.set.mode != setModeCategories || m.set.catIdx != 7 {
		t.Fatalf("mode=%v catIdx=%d, want Updates category 7", m.set.mode, m.set.catIdx)
	}
	pressKeys(m, tea.KeyEnter)
	if m.set.mode != setModeFields {
		t.Fatalf("Updates did not open: mode=%v", m.set.mode)
	}
	pressKeys(m, tea.KeyEnter)
	if m.set.msgLevel != 2 || !strings.Contains(m.set.message, "Bald verfügbar") {
		t.Fatalf("read-only field message = %q (level %d)", m.set.message, m.set.msgLevel)
	}
	if m.set.dirty {
		t.Fatal("read-only category must not become dirty")
	}
	mustContain(t, stripANSI(m.View(80, 24)), "Bald verfügbar", "read-only settings view")
	// Nothing changed: a fresh load still matches the saved config.
	if saved, _ := config.Load(p.ConfigFile()); saved.Updates.AutoCheck {
		t.Fatal("read-only Updates category changed the saved config")
	}
}

func TestNetworkScreenRealActions(t *testing.T) {
	var hits atomic.Int32
	var nmcliDown atomic.Bool
	var configureCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	handler := func(name string, args []string, input []byte) (string, error) {
		if name != "nmcli" {
			return "", nil
		}
		if nmcliDown.Load() {
			return "", errors.New("NetworkManager is not running")
		}
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "device status"):
			return strings.Join([]string{
				"eth0:ethernet:connected:Wired connection 1",
				"wlan0:wifi:disconnected:",
			}, "\n"), nil
		case strings.Contains(joined, "device show eth0"):
			return "IP4.ADDRESS[1]:192.168.1.50/24\nIP4.GATEWAY:192.168.1.1\n", nil
		case strings.Contains(joined, "device show wlan0"):
			return "IP4.ADDRESS[1]:\nIP4.GATEWAY:\n", nil
		case strings.Contains(joined, "connection add"):
			configureCalls.Add(1)
		}
		return "", nil
	}
	runner := &testutil.FakeRunner{Handler: handler}
	env, _ := newTestEnv(t, runner)
	env.Network.HTTPClient = srv.Client()
	m := seedMain(t, env, func(c *config.Config) {
		c.Network.ConnectivityCheckURL = srv.URL
	})

	// Open Network (index 3) and run the real interface load.
	pressKeys(m, tea.KeyDown, tea.KeyDown, tea.KeyDown)
	cmd := pressKeys(m, tea.KeyEnter)
	if !m.focusContent || m.activeTarget != targetNetwork {
		t.Fatalf("Network not opened")
	}
	if !m.net.busy {
		t.Fatal("loading interfaces should be busy")
	}
	// Keys are ignored while busy.
	pressKeys(m, tea.KeyDown)
	if m.net.actionIdx != 0 {
		t.Fatalf("actionIdx changed while busy: %d", m.net.actionIdx)
	}
	msg := collectOne(t, cmd, 200*time.Millisecond)
	loaded, ok := msg.(netLoadedMsg)
	if !ok {
		t.Fatalf("load message = %T", msg)
	}
	if loaded.err != nil {
		t.Fatalf("load interfaces: %v", loaded.err)
	}
	m.Update(loaded)
	if m.net.busy || len(m.net.ifaces) != 2 {
		t.Fatalf("after load: busy=%v ifaces=%+v", m.net.busy, m.net.ifaces)
	}
	view := stripANSI(m.View(100, 30))
	for _, want := range []string{"eth0", "192.168.1.50", "Wired connection 1", "wlan0", "Wi-Fi - disconnected", "Verify internet connectivity"} {
		mustContain(t, view, want, "network screen")
	}

	// Verify connectivity performs a real HTTP request against the local server.
	pressKeys(m, tea.KeyDown, tea.KeyDown)
	if m.net.actionIdx != 2 {
		t.Fatalf("actionIdx = %d, want 2 (verify connectivity)", m.net.actionIdx)
	}
	cmd = pressKeys(m, tea.KeyEnter)
	if cmd == nil || !m.net.busy {
		t.Fatal("verify connectivity did not start")
	}
	msg = collectOne(t, cmd, 500*time.Millisecond)
	verify, ok := msg.(netVerifyMsg)
	if !ok {
		t.Fatalf("verify message = %T", msg)
	}
	if verify.err != nil {
		t.Fatalf("verify failed: %v", verify.err)
	}
	m.Update(verify)
	if hits.Load() == 0 {
		t.Fatal("verify made no HTTP request")
	}
	if m.net.errMsg != "" || !strings.Contains(m.net.notice, "Connectivity verified") || !strings.Contains(m.net.notice, srv.URL) {
		t.Fatalf("verify result: err=%q notice=%q", m.net.errMsg, m.net.notice)
	}
	mustContain(t, stripANSI(m.View(100, 30)), "Connectivity verified", "network notice")

	// Ethernet DHCP flow: select Ethernet -> DHCP -> apply -> connectivity -> reload.
	pressKeys(m, tea.KeyUp, tea.KeyUp)
	if m.net.actionIdx != 0 {
		t.Fatalf("actionIdx = %d, want 0", m.net.actionIdx)
	}
	pressKeys(m, tea.KeyEnter)
	if m.net.stage != netScreenEthMode || m.net.ethIface != "eth0" {
		t.Fatalf("stage=%v ethIface=%q, want DHCP mode screen", m.net.stage, m.net.ethIface)
	}
	cmd = pressKeys(m, tea.KeyEnter)
	if cmd == nil || !m.net.busy {
		t.Fatal("Ethernet apply did not start")
	}
	msg = collectOne(t, cmd, 500*time.Millisecond)
	ethRes, ok := msg.(netEthResultMsg)
	if !ok {
		t.Fatalf("ethernet result = %T", msg)
	}
	if ethRes.err != nil {
		t.Fatalf("Ethernet apply failed: %v", ethRes.err)
	}
	m.Update(ethRes)
	if m.net.busy || m.net.stage != netScreenMain || m.net.errMsg != "" {
		t.Fatalf("after Ethernet apply: busy=%v stage=%v err=%q", m.net.busy, m.net.stage, m.net.errMsg)
	}
	if !strings.Contains(m.net.notice, "eth0") || !strings.Contains(m.net.notice, "verified") {
		t.Fatalf("Ethernet notice = %q", m.net.notice)
	}
	if configureCalls.Load() == 0 {
		t.Error("nmcli connection add was never called")
	}
	if hits.Load() < 2 {
		t.Errorf("HTTP connectivity hits = %d, want at least 2 (verify + Ethernet apply)", hits.Load())
	}
	var sawAuto, sawUp bool
	for _, c := range callsByBase(runner, "nmcli") {
		joined := strings.Join(c.Args, " ")
		if strings.Contains(joined, "connection add type ethernet ifname eth0") && strings.Contains(joined, "ipv4.method auto") {
			sawAuto = true
		}
		if strings.Contains(joined, "--wait 35 connection up oldpc2cloud-ethernet-eth0") {
			sawUp = true
		}
	}
	if !sawAuto || !sawUp {
		t.Errorf("missing nmcli Ethernet calls: add=%v up=%v; calls=%+v", sawAuto, sawUp, callsByBase(runner, "nmcli"))
	}

	// Refresh failure shows the real error and allows retrying.
	nmcliDown.Store(true)
	pressKeys(m, tea.KeyDown, tea.KeyDown, tea.KeyDown)
	if m.net.actionIdx != 3 {
		t.Fatalf("actionIdx = %d, want 3 (refresh)", m.net.actionIdx)
	}
	cmd = pressKeys(m, tea.KeyEnter)
	msg = collectOne(t, cmd, 200*time.Millisecond)
	loaded, ok = msg.(netLoadedMsg)
	if !ok || loaded.err == nil {
		t.Fatalf("expected failed load message, got %#v", msg)
	}
	m.Update(loaded)
	if m.net.busy || !strings.Contains(m.net.errMsg, "NetworkManager is not running") {
		t.Fatalf("network error state: busy=%v err=%q", m.net.busy, m.net.errMsg)
	}
	mustContain(t, stripANSI(m.View(100, 30)), "NetworkManager is not running", "network error view")
	pressKeys(m, tea.KeyEsc)
	if m.focusContent {
		t.Fatal("Esc did not leave Network screen")
	}
}

func TestEthernetPreferenceSetsDefaultMode(t *testing.T) {
	// Settings -> Network -> Prefer DHCP off makes the Ethernet setup screen
	// start on Manual IPv4.
	env, _ := newTestEnv(t, &testutil.FakeRunner{})
	m := seedMain(t, env, func(c *config.Config) { c.Network.DHCP = false })
	m.focusContent = true
	m.activeTarget = targetNetwork
	m.net.stage = netScreenMain
	m.net.ifaces = []network.Interface{{Device: "eth0", Type: "ethernet", State: "disconnected"}}
	m.net.actionIdx = 0
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.net.stage != netScreenEthMode || m.net.ethMode != 1 {
		t.Fatalf("main network screen: stage=%v ethMode=%d, want manual mode preset", m.net.stage, m.net.ethMode)
	}

	// The onboarding wizard uses the same preference.
	cfg := config.Default()
	cfg.Network.DHCP = false
	st := onboarding.NewState()
	st.Step = onboarding.StepNetwork
	ob := newOnboardingModel(env, cfg, st)
	ob.netLoading = false // device detection already finished
	ob.netStage = netChoose
	ob.netFocus = 0
	ob.ethIfaces = []network.Interface{{Device: "eth0", Type: "ethernet", State: "disconnected"}}
	ob.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if ob.netStage != netEthMode || ob.ethMode != 1 {
		t.Fatalf("onboarding: stage=%v ethMode=%d, want manual mode preset", ob.netStage, ob.ethMode)
	}
}

func TestOnboardingWifiFlow(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	handler := func(name string, args []string, input []byte) (string, error) {
		if name != "nmcli" {
			return "", nil
		}
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "device status"):
			return "wlan0:wifi:disconnected:\n", nil
		case strings.Contains(joined, "device wifi list"):
			return strings.Join([]string{
				"HomeNet:80:WPA2",
				"LegacyNet:40:WEP",
				"OpenCafe:30:",
			}, "\n"), nil
		}
		return "", nil
	}
	runner := &testutil.FakeRunner{Handler: handler}
	env, p := newTestEnv(t, runner)
	env.Network.HTTPClient = srv.Client()
	cfg := config.Default()
	cfg.Network.ConnectivityCheckURL = srv.URL
	st := onboarding.NewState()
	st.Step = onboarding.StepNetwork
	ob := newOnboardingModel(env, cfg.Clone(), st)
	if ob.step != onboarding.StepNetwork {
		t.Fatalf("step = %d, want network", ob.step)
	}
	ob.width, ob.height = 80, 24

	// Device detection on entering the step.
	cmd := ob.Init()
	msg := collectOne(t, cmd, 200*time.Millisecond)
	if _, ok := msg.(obNetDevicesMsg); !ok {
		t.Fatalf("init message = %T", msg)
	}
	ob.Update(msg)
	if len(ob.wifiIfaces) != 1 || ob.wifiIfaces[0].Device != "wlan0" {
		t.Fatalf("wifi ifaces = %+v", ob.wifiIfaces)
	}
	// Choose Wi-Fi and scan real networks.
	ob.Update(tea.KeyMsg{Type: tea.KeyDown})
	cmd = ob.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("choosing Wi-Fi did not start a scan")
	}
	msgs := collectBatch(t, cmd, 300*time.Millisecond)
	var scan obWifiScanResultMsg
	found := false
	for _, m := range msgs {
		if s, ok := m.(obWifiScanResultMsg); ok {
			scan, found = s, true
		}
	}
	if !found {
		t.Fatalf("scan did not return a result: %#v", msgs)
	}
	if scan.err != nil {
		t.Fatalf("scan err: %v", scan.err)
	}
	ob.Update(scan)
	if ob.netStage != netWifiList || len(ob.wifiNets) != 3 {
		t.Fatalf("stage=%v nets=%+v", ob.netStage, ob.wifiNets)
	}
	if ob.wifiNets[0].SSID != "HomeNet" || !ob.wifiNets[1].Supported() {
		// LegacyNet (WEP) must be reported as unsupported.
		if ob.wifiNets[1].SSID != "LegacyNet" || ob.wifiNets[1].Supported() {
			t.Fatalf("unexpected sorted networks: %+v", ob.wifiNets)
		}
	}
	// Unsupported security is rejected before any connection attempt.
	ob.Update(tea.KeyMsg{Type: tea.KeyDown})
	ob.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if ob.netStage != netWifiList || !strings.Contains(ob.netErr, "not supported") {
		t.Fatalf("WEP network should be rejected: stage=%v err=%q", ob.netStage, ob.netErr)
	}
	if calls := callsByBase(runner, "nmcli"); len(calls) != 4 {
		// 2 detection calls, radio on, 1 scan; selecting WEP adds nothing.
		t.Errorf("unsupported network caused unexpected nmcli calls: %+v", calls)
	}
	// Pick HomeNet, try a too-short password, then connect with a valid one.
	ob.Update(tea.KeyMsg{Type: tea.KeyUp})
	ob.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if ob.netStage != netWifiPassword {
		t.Fatalf("stage=%v, want Wi-Fi password", ob.netStage)
	}
	ob.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("short")})
	ob.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if ob.netStage != netWifiPassword || ob.netErr == "" {
		t.Fatalf("short Wi-Fi password should be rejected: stage=%v err=%q", ob.netStage, ob.netErr)
	}
	ob.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
	ob.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("goodpass1")})
	cmd = ob.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil || !ob.netBusy {
		t.Fatalf("Wi-Fi connect did not start: cmd=%v busy=%v", cmd != nil, ob.netBusy)
	}
	msgs = collectBatch(t, cmd, 500*time.Millisecond)
	var applied obNetApplyResultMsg
	found = false
	for _, m := range msgs {
		if a, ok := m.(obNetApplyResultMsg); ok {
			applied, found = a, true
		}
	}
	if !found {
		t.Fatalf("Wi-Fi connect did not return a result: %#v", msgs)
	}
	if applied.err != nil {
		t.Fatalf("Wi-Fi connect failed: %v", applied.err)
	}
	ob.Update(applied)
	if ob.step != onboarding.StepServer || ob.state.NetworkMode != "wifi" {
		t.Fatalf("step=%d state=%+v err=%q", ob.step, ob.state, ob.netErr)
	}
	if hits.Load() == 0 {
		t.Fatal("Wi-Fi connectivity was not verified by HTTP")
	}

	// Password is only in the NetworkManager keyfile (0600), never in argv.
	matches, _ := filepath.Glob(filepath.Join(p.NetworkConnectionsDir(), "oldpc2cloud-wifi-*.nmconnection"))
	if len(matches) != 1 {
		t.Fatalf("wifi keyfiles = %v, want 1", matches)
	}
	info, err := os.Stat(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("keyfile mode = %v, want 0600", info.Mode().Perm())
	}
	keyfile := readFileString(t, matches[0])
	mustContain(t, keyfile, "ssid=HomeNet", "Wi-Fi keyfile")
	mustContain(t, keyfile, "key-mgmt=wpa-psk", "Wi-Fi keyfile")
	mustContain(t, keyfile, "psk=goodpass1", "Wi-Fi keyfile")
	for _, c := range runner.Calls() {
		if strings.Contains(strings.Join(c.Args, " "), "goodpass1") {
			t.Errorf("Wi-Fi password leaked into argv: %s %v", c.Name, c.Args)
		}
	}
}

func TestModulesScreenLifecycle(t *testing.T) {
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if name == "systemctl" && len(args) > 0 && args[0] == "show" {
			return "LoadState=loaded\nActiveState=active\nSubState=running\nUnitFileState=enabled\n", nil
		}
		if name == "journalctl" {
			return "alpha log line 1\nalpha log line 2\n", nil
		}
		return "", nil
	}}
	env, p := newTestEnv(t, runner)
	writeTestModule(t, p, "alpha", "Alpha Server", "1.2.0", nil, true, true)
	writeTestModule(t, p, "gamma", "Gamma Tool", "0.9.0", []string{"ghost"}, true, false)
	m := seedMain(t, env, nil)

	if len(m.modules) != 2 {
		t.Fatalf("scanned modules = %+v", m.modules)
	}
	items := m.menuItems()
	if len(items) != 11 {
		t.Fatalf("menu items = %d, want 11 (9 built-in + 2 modules): %+v", len(items), items)
	}
	if items[7].target != targetModule || items[7].label != "Alpha Server" || items[8].label != "Gamma Tool" {
		t.Fatalf("module menu entries = %+v", items[6:10])
	}

	// Open Installed Modules (index 2).
	pressKeys(m, tea.KeyDown, tea.KeyDown)
	cmd := pressKeys(m, tea.KeyEnter)
	if !m.focusContent || m.activeTarget != targetModules || !m.mod.busy {
		t.Fatalf("modules screen open state wrong: focus=%v target=%v busy=%v", m.focusContent, m.activeTarget, m.mod.busy)
	}
	// Keys ignored while busy.
	pressKeys(m, tea.KeyDown)
	if m.mod.listIdx != 0 {
		t.Fatalf("listIdx changed while busy: %d", m.mod.listIdx)
	}
	msg := collectOne(t, cmd, 200*time.Millisecond)
	statuses, ok := msg.(moduleStatusesMsg)
	if !ok {
		t.Fatalf("status message = %T", msg)
	}
	m.Update(statuses)
	if m.mod.busy {
		t.Fatal("still busy after statuses")
	}
	if m.mod.statuses["alpha"].ActiveState != "active" || m.mod.statuses["gamma"].ActiveState != "active" {
		t.Fatalf("statuses = %+v", m.mod.statuses)
	}
	listView := stripANSI(m.View(100, 30))
	for _, want := range []string{"Alpha Server", "Gamma Tool", "Running", "1.2.0", "Refresh"} {
		mustContain(t, listView, want, "modules list")
	}

	// Open alpha detail (listIdx 0).
	pressKeys(m, tea.KeyEnter)
	if m.mod.view != modViewDetail || m.mod.selectedID != "alpha" || m.mod.fromMenu {
		t.Fatalf("detail state: view=%v id=%q fromMenu=%v", m.mod.view, m.mod.selectedID, m.mod.fromMenu)
	}
	detail := stripANSI(m.View(100, 30))
	for _, want := range []string{"Alpha Server", "Start service", "Stop service", "Restart service", "View logs", "View configuration", "Uninstall module"} {
		mustContain(t, detail, want, "module detail")
	}

	// Start service: real systemctl start, then status refresh.
	cmd = pressKeys(m, tea.KeyEnter)
	if !m.mod.busy {
		t.Fatal("start action should be busy")
	}
	msg = collectOne(t, cmd, 200*time.Millisecond)
	done, ok := msg.(moduleActionDoneMsg)
	if !ok {
		t.Fatalf("action message = %T", msg)
	}
	if done.err != nil || done.action != "start" {
		t.Fatalf("start result = %+v", done)
	}
	cmd = m.Update(done)
	if !m.mod.busy || cmd == nil {
		t.Fatalf("status refresh should start after action: busy=%v cmd=%v", m.mod.busy, cmd != nil)
	}
	msg = collectOne(t, cmd, 200*time.Millisecond)
	if _, ok := msg.(moduleStatusesMsg); !ok {
		t.Fatalf("refresh message = %T", msg)
	}
	m.Update(msg)
	if m.mod.busy || !strings.Contains(m.mod.notice, "start requested") {
		t.Fatalf("after start: busy=%v notice=%q err=%q", m.mod.busy, m.mod.notice, m.mod.errMsg)
	}
	var sawStart bool
	for _, c := range callsByBase(runner, "systemctl") {
		if strings.Join(c.Args, " ") == "start oldpc2cloud-module-alpha.service" {
			sawStart = true
		}
	}
	if !sawStart {
		t.Errorf("systemctl start was not called: %+v", callsByBase(runner, "systemctl"))
	}
	mustContain(t, stripANSI(m.View(100, 30)), "Service start requested.", "module notice")

	// Logs overlay: real journalctl output, scroll and close.
	pressKeys(m, tea.KeyDown, tea.KeyDown, tea.KeyDown) // detailIdx 3 (View logs)
	if m.mod.detailIdx != 3 {
		t.Fatalf("detailIdx = %d, want 3", m.mod.detailIdx)
	}
	cmd = pressKeys(m, tea.KeyEnter)
	msg = collectOne(t, cmd, 200*time.Millisecond)
	logs, ok := msg.(moduleLogsMsg)
	if !ok || logs.err != nil {
		t.Fatalf("logs message = %#v", msg)
	}
	m.Update(logs)
	if m.mod.overlay != modOverlayLogs || !strings.Contains(m.mod.doc, "alpha log line 1") {
		t.Fatalf("logs overlay state: overlay=%v doc=%q", m.mod.overlay, m.mod.doc)
	}
	logsView := stripANSI(m.View(100, 30))
	mustContain(t, logsView, "alpha log line 2", "logs overlay")
	pressKeys(m, tea.KeyDown)
	if m.mod.docScroll != 1 {
		t.Errorf("docScroll = %d, want 1", m.mod.docScroll)
	}
	pressKeys(m, tea.KeyEsc)
	if m.mod.overlay != modOverlayNone || m.mod.view != modViewDetail {
		t.Fatalf("Esc should close logs overlay only: overlay=%v view=%v", m.mod.overlay, m.mod.view)
	}
	var sawJournal bool
	for _, c := range callsByBase(runner, "journalctl") {
		if strings.Contains(strings.Join(c.Args, " "), "-u oldpc2cloud-module-alpha.service") {
			sawJournal = true
		}
	}
	if !sawJournal {
		t.Error("journalctl was not called with the module unit")
	}

	// Configuration overlay: generated from packaged defaults, read-only + Coming Soon.
	pressKeys(m, tea.KeyDown) // detailIdx 4
	cmd = pressKeys(m, tea.KeyEnter)
	msg = collectOne(t, cmd, 200*time.Millisecond)
	cfgMsg, ok := msg.(moduleConfigMsg)
	if !ok || cfgMsg.err != nil {
		t.Fatalf("config message = %#v", msg)
	}
	m.Update(cfgMsg)
	if m.mod.overlay != modOverlayConfig {
		t.Fatalf("overlay = %v, want config", m.mod.overlay)
	}
	cfgView := stripANSI(m.View(100, 30))
	for _, want := range []string{"Configuration file:", "View only - editing module configuration is Coming Soon.", `"share_name": "files"`} {
		mustContain(t, cfgView, want, "module config overlay")
	}
	pressKeys(m, tea.KeyEsc)
	if m.mod.overlay != modOverlayNone {
		t.Fatal("config overlay did not close")
	}
	stateCfg := filepath.Join(p.ModuleStateDir(), "alpha", "config.json")
	if got := readFileString(t, stateCfg); !strings.Contains(got, `"share_name": "files"`) {
		t.Errorf("module config file = %q", got)
	}

	// Uninstall: decline first, then confirm; real removal happens.
	pressKeys(m, tea.KeyDown) // detailIdx 5
	if m.mod.detailIdx != 5 {
		t.Fatalf("detailIdx = %d, want 5", m.mod.detailIdx)
	}
	pressKeys(m, tea.KeyEnter)
	if m.mod.overlay != modOverlayUninstall || m.mod.confirmIdx != 0 {
		t.Fatalf("uninstall overlay: overlay=%v confirm=%d", m.mod.overlay, m.mod.confirmIdx)
	}
	confirmView := stripANSI(m.View(100, 30))
	mustContain(t, confirmView, "Uninstall Alpha Server?", "uninstall confirmation")
	mustContain(t, confirmView, "This cannot be undone.", "uninstall confirmation")
	pressKeys(m, tea.KeyEnter) // decline
	if m.mod.overlay != modOverlayNone {
		t.Fatal("declining uninstall should close the overlay")
	}
	if _, err := os.Stat(filepath.Join(p.ModulesDir(), "alpha")); err != nil {
		t.Fatal("module files removed even though uninstall was declined")
	}
	pressKeys(m, tea.KeyEnter) // reopen
	pressKeys(m, tea.KeyRight) // choose yes
	if m.mod.confirmIdx != 1 {
		t.Fatalf("confirmIdx = %d, want 1", m.mod.confirmIdx)
	}
	cmd = pressKeys(m, tea.KeyEnter)
	if !m.mod.busy {
		t.Fatal("confirmed uninstall should be busy")
	}
	msg = collectOne(t, cmd, 300*time.Millisecond)
	done, ok = msg.(moduleActionDoneMsg)
	if !ok || done.err != nil || done.action != "uninstall" {
		t.Fatalf("uninstall result = %#v", msg)
	}
	m.Update(done)
	if m.mod.busy || m.mod.overlay != modOverlayNone || m.mod.view != modViewList {
		t.Fatalf("after uninstall: busy=%v overlay=%v view=%v", m.mod.busy, m.mod.overlay, m.mod.view)
	}
	if !strings.Contains(m.mod.notice, "uninstalled") {
		t.Fatalf("uninstall notice = %q", m.mod.notice)
	}
	for _, gone := range []string{
		filepath.Join(p.ModulesDir(), "alpha"),
		filepath.Join(p.ModuleStateDir(), "alpha"),
		p.ModuleUnitFile("alpha"),
	} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("uninstall left %s behind (stat err=%v)", gone, err)
		}
	}
	if _, err := os.Stat(filepath.Join(p.ModulesDir(), "gamma")); err != nil {
		t.Errorf("uninstall removed other module gamma: %v", err)
	}
	var sawDisable, sawReload bool
	for _, c := range callsByBase(runner, "systemctl") {
		joined := strings.Join(c.Args, " ")
		if joined == "disable --now oldpc2cloud-module-alpha.service" {
			sawDisable = true
		}
		if joined == "daemon-reload" {
			sawReload = true
		}
	}
	if !sawDisable || !sawReload {
		t.Errorf("uninstall systemctl calls: disable=%v reload=%v calls=%+v", sawDisable, sawReload, callsByBase(runner, "systemctl"))
	}
	afterList := stripANSI(m.View(100, 30))
	mustContain(t, afterList, "Module uninstalled.", "modules list after uninstall")
	mustContain(t, afterList, "Gamma Tool", "modules list after uninstall")
	mustNotContain(t, afterList, "Alpha Server", "modules list after uninstall")
	if items := m.menuItems(); len(items) != 10 {
		t.Fatalf("menu items after uninstall = %d, want 10", len(items))
	}

	// Gamma has a missing dependency: its service actions are refused.
	pressKeys(m, tea.KeyEnter) // open gamma (listIdx 0 after reload)
	if m.mod.selectedID != "gamma" || m.mod.view != modViewDetail {
		t.Fatalf("gamma detail not opened: id=%q view=%v", m.mod.selectedID, m.mod.view)
	}
	before := len(callsByBase(runner, "systemctl"))
	pressKeys(m, tea.KeyEnter) // Start service
	if m.mod.busy {
		t.Fatal("disabled action should not start a system operation")
	}
	if !strings.Contains(m.mod.errMsg, "ghost") {
		t.Fatalf("missing dependency error = %q", m.mod.errMsg)
	}
	if len(callsByBase(runner, "systemctl")) != before {
		t.Errorf("missing-dependency start called systemctl: %+v", callsByBase(runner, "systemctl")[before:])
	}
	mustContain(t, stripANSI(m.View(100, 30)), "ghost", "missing dependency message")

	// Esc returns to list, Esc again closes the modules content.
	pressKeys(m, tea.KeyEsc)
	if m.mod.view != modViewList || !m.focusContent {
		t.Fatalf("first Esc: view=%v focus=%v", m.mod.view, m.focusContent)
	}
	pressKeys(m, tea.KeyEsc)
	if m.focusContent {
		t.Fatal("second Esc should leave Installed Modules")
	}

	// Dynamic sidebar entry opens the module directly from the main menu.
	// Items: Dashboard, App Store, Installed Modules, Network, Storage, System, Settings, Gamma Tool, Restart, Shutdown.
	pressKeys(m, tea.KeyDown, tea.KeyDown, tea.KeyDown, tea.KeyDown, tea.KeyDown)
	if m.menuIdx != 7 || m.selectedItem().target != targetModule || m.selectedItem().moduleID != "gamma" {
		t.Fatalf("sidebar selection: idx=%d item=%+v", m.menuIdx, m.selectedItem())
	}
	cmd = pressKeys(m, tea.KeyEnter)
	if !m.focusContent || m.activeTarget != targetModule || m.activeModuleID != "gamma" || m.mod.view != modViewDetail || !m.mod.fromMenu {
		t.Fatalf("sidebar module open state: focus=%v target=%v active=%q view=%v fromMenu=%v", m.focusContent, m.activeTarget, m.activeModuleID, m.mod.view, m.mod.fromMenu)
	}
	msg = collectOne(t, cmd, 200*time.Millisecond)
	m.Update(msg)
	mustContain(t, stripANSI(m.View(100, 30)), "Gamma Tool", "sidebar module detail")
	pressKeys(m, tea.KeyEsc)
	if m.focusContent || m.menuIdx != 7 {
		t.Fatalf("Esc from sidebar module: focus=%v menuIdx=%d", m.focusContent, m.menuIdx)
	}
	preview := stripANSI(m.View(100, 30))
	mustContain(t, preview, "Gamma Tool", "sidebar preview after returning")
}

func TestRestartAndShutdownConfirmationLocalized(t *testing.T) {
	var rebootFails atomic.Bool
	rebootFails.Store(true)
	var reboots, poweroffs atomic.Int32
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if name == "systemctl" {
			switch {
			case len(args) > 0 && args[0] == "reboot":
				reboots.Add(1)
				if rebootFails.Load() {
					return "", errors.New("systemd refused reboot: access denied")
				}
			case len(args) > 0 && (args[0] == "poweroff" || args[0] == "power-off"):
				poweroffs.Add(1)
			}
		}
		return "", nil
	}}
	env, _ := newTestEnv(t, runner)
	m := seedMain(t, env, func(c *config.Config) { c.System.Language = config.LanguageGerman })
	items := m.menuItems()
	restartIdx := len(items) - 2

	// Navigate to Restart via Up from Dashboard (wrap around Shutdown).
	pressKeys(m, tea.KeyUp)
	if m.menuIdx != len(items)-1 {
		t.Fatalf("menuIdx after Up = %d, want %d", m.menuIdx, len(items)-1)
	}
	pressKeys(m, tea.KeyUp)
	if m.menuIdx != restartIdx {
		t.Fatalf("menuIdx = %d, want restart index %d", m.menuIdx, restartIdx)
	}
	pressKeys(m, tea.KeyEnter)
	if m.confirm == nil || m.confirm.kind != confirmRestart {
		t.Fatalf("restart confirm = %+v", m.confirm)
	}
	overlay := stripANSI(m.View(100, 30))
	mustContain(t, overlay, "Server neu starten?", "restart confirmation")
	mustContain(t, overlay, "Neustart bestätigen", "restart confirmation title")
	mustContain(t, overlay, "Abbrechen", "restart confirmation hint")
	mustNotContain(t, overlay, "Restart the server?", "restart confirmation")
	// Default is No: Enter cancels without touching systemd.
	pressKeys(m, tea.KeyEnter)
	if m.confirm != nil {
		t.Fatal("Enter on default No should close the confirmation")
	}
	if reboots.Load() != 0 {
		t.Fatalf("reboot called without confirmation (%d)", reboots.Load())
	}

	// Reopen, choose Yes, and let systemd report a failure first.
	pressKeys(m, tea.KeyEnter)
	pressKeys(m, tea.KeyRight)
	if !m.confirm.yes {
		t.Fatal("Right should select Yes")
	}
	cmd := pressKeys(m, tea.KeyEnter)
	if cmd == nil || !m.confirm.busy {
		t.Fatalf("confirmed restart should be busy: cmd=%v", cmd != nil)
	}
	// Keys are ignored while busy.
	pressKeys(m, tea.KeyEsc)
	if m.confirm == nil {
		t.Fatal("Esc must not close the confirmation while the request is in flight")
	}
	res, ok := cmd().(powerResultMsg)
	if !ok || res.err == nil {
		t.Fatalf("first reboot result = %#v, want error", res)
	}
	m.Update(res)
	if m.confirm.busy || m.confirm.done || !strings.Contains(m.confirm.err, "access denied") {
		t.Fatalf("failed restart state = %+v", m.confirm)
	}
	mustContain(t, stripANSI(m.View(100, 30)), "access denied", "restart error view")
	if reboots.Load() != 1 {
		t.Fatalf("systemctl reboot calls = %d, want 1", reboots.Load())
	}

	// Retry succeeds: stays in the done state waiting for systemd.
	rebootFails.Store(false)
	cmd = pressKeys(m, tea.KeyEnter)
	if cmd == nil || !m.confirm.busy {
		t.Fatal("retry should start a second request")
	}
	res, ok = cmd().(powerResultMsg)
	if !ok || res.err != nil {
		t.Fatalf("second reboot result = %#v", res)
	}
	m.Update(res)
	if !m.confirm.done || m.confirm.busy || m.confirm.err != "" {
		t.Fatalf("successful restart state = %+v", m.confirm)
	}
	doneView := stripANSI(m.View(100, 30))
	mustContain(t, doneView, "Neustart angefordert. Warte auf systemd...", "restart done view")
	mustContain(t, doneView, "Die Konsole erscheint nach dem Neustart wieder.", "restart done view")
	if reboots.Load() != 2 {
		t.Fatalf("reboot calls = %d, want 2", reboots.Load())
	}
	// Done state ignores keys and does not issue another request.
	pressKeys(m, tea.KeyEnter, tea.KeyEsc)
	if m.confirm == nil || m.confirm.kind != confirmRestart {
		t.Fatal("done confirmation must stay visible")
	}

	// Shutdown confirmation: decline works, confirm calls systemctl poweroff.
	m.confirm = nil
	m.menuIdx = len(m.menuItems()) - 1
	pressKeys(m, tea.KeyEnter)
	if m.confirm == nil || m.confirm.kind != confirmShutdown {
		t.Fatalf("shutdown confirm = %+v", m.confirm)
	}
	shutdownView := stripANSI(m.View(100, 30))
	mustContain(t, shutdownView, "Server herunterfahren?", "shutdown confirmation")
	mustContain(t, shutdownView, "Herunterfahren", "shutdown confirmation title")
	pressKeys(m, tea.KeyEnter) // default No cancels
	if m.confirm != nil || poweroffs.Load() != 0 {
		t.Fatalf("declined shutdown: confirm=%v poweroffs=%d", m.confirm, poweroffs.Load())
	}
	pressKeys(m, tea.KeyEnter)
	pressKeys(m, tea.KeyRight)
	cmd = pressKeys(m, tea.KeyEnter)
	if cmd == nil {
		t.Fatal("confirmed shutdown returned no command")
	}
	res, ok = cmd().(powerResultMsg)
	if !ok || res.err != nil || res.kind != confirmShutdown {
		t.Fatalf("shutdown result = %#v", res)
	}
	m.Update(res)
	if !m.confirm.done || poweroffs.Load() != 1 {
		t.Fatalf("shutdown done state: confirm=%+v poweroffs=%d", m.confirm, poweroffs.Load())
	}
	shutdownDone := stripANSI(m.View(100, 30))
	mustContain(t, shutdownDone, "Herunterfahren angefordert. Warte auf systemd...", "shutdown done view")
}
