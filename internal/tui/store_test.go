package tui

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/store"
	"oldpc2cloud/internal/testutil"
)

func testModulePackage(t *testing.T) []byte {
	t.Helper()
	files := map[string]string{
		"module.json":                            `{"schema_version":1,"id":"file-server","name":"File Server","version":"1.2.0","description":"Shares files","compatibility":{"architectures":["any"],"min_oldpc2cloud":"0.1.0"},"dependencies":[]}`,
		"oldpc2cloud-module-file-server.service": "[Unit]\nDescription=File Server\n[Service]\nExecStart=/usr/bin/true\n",
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// TestAppStoreListsAndInstallsFromRelease runs the real store flow against a
// local server that plays GitHub: the 30-second check fills the App Store,
// Enter downloads the newest release, verifies the checksum and installs the
// module through the module manager.
func TestAppStoreListsAndInstallsFromRelease(t *testing.T) {
	pkg := testModulePackage(t)
	sum := sha256.Sum256(pkg)
	sumHex := hex.EncodeToString(sum[:])
	var downloads, manifestHits int

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/users/a043-source/repos"):
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"name": "File-Server", "full_name": "a043-source/File-Server", "description": "Shares files", "topics": []string{"module-os"}},
				{"name": "Other", "full_name": "a043-source/Other", "topics": []string{"random"}},
			})
		case r.URL.Path == "/repos/a043-source/File-Server/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.2.0", "name": "build-7", "assets_url": srv.URL + "/repos/a043-source/File-Server/releases/7/assets",
				"assets": []map[string]any{
					{"name": "file-server-1.2.0.tar.gz", "browser_download_url": srv.URL + "/dl/file-server-1.2.0.tar.gz", "size": len(pkg), "state": "uploaded"},
					{"name": "file-server-1.2.0.tar.gz.sha256", "browser_download_url": srv.URL + "/dl/file-server-1.2.0.tar.gz.sha256", "size": 80, "state": "uploaded"},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/repos/a043-source/File-Server/"):
			http.Error(w, "not found", http.StatusNotFound)
		case r.URL.Path == "/dl/file-server-1.2.0.tar.gz":
			downloads++
			_, _ = w.Write(pkg)
		case r.URL.Path == "/dl/file-server-1.2.0.tar.gz.sha256":
			_, _ = w.Write([]byte(sumHex + "  file-server-1.2.0.tar.gz\n"))
		case r.URL.Path == "/manifest/module.json":
			manifestHits++
			_, _ = w.Write([]byte(`{"schema_version":1,"id":"file-server","name":"File Server","version":"1.2.0","description":"Shares files","compatibility":{"architectures":["any"],"min_oldpc2cloud":"0.1.0"},"dependencies":[]}`))
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Route the GitHub API and the manifest URL to the local server.
	oldAPI := store.GitHubAPI
	store.GitHubAPI = srv.URL
	defer func() { store.GitHubAPI = oldAPI }()
	client := srv.Client()
	client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		clone := req.Clone(req.Context())
		if clone.URL.Host == "raw.githubusercontent.com" && strings.HasSuffix(clone.URL.Path, "/HEAD/module.json") {
			clone.URL.Host = strings.TrimPrefix(srv.URL, "http://")
			clone.URL.Scheme = "http"
			clone.URL.Path = "/manifest/module.json"
		} else if !strings.HasPrefix(clone.URL.String(), srv.URL) {
			return &http.Response{StatusCode: 404, Body: http.NoBody, Header: make(http.Header), Request: req}, nil
		}
		return http.DefaultTransport.RoundTrip(clone)
	})

	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if name == "systemctl" && len(args) > 0 && args[0] == "show" {
			return "LoadState=loaded\nActiveState=active\nSubState=running\nUnitFileState=enabled\n", nil
		}
		return "", nil
	}}
	env, p := newTestEnv(t, runner)
	env.StoreHTTP = client
	cfg := config.Default()
	cfg.System.Language = config.LanguageEnglish
	m := newMainModel(env, cfg)
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 34})
	m.Update(snapshotMsg{snap: sampleSnapshot()})

	// The first Init starts the GitHub check; collect the store result.
	msgs := collectBatch(t, m.storeCheckCmd(), 400*time.Millisecond)
	var check storeCheckMsg
	found := false
	for _, msg := range msgs {
		if c, ok := msg.(storeCheckMsg); ok {
			check, found = c, true
		}
	}
	if !found {
		t.Fatalf("store check did not return a result: %#v", msgs)
	}
	m.Update(check)
	if len(m.st.repos) != 1 || m.st.repos[0].Name != "File-Server" {
		t.Fatalf("store repos = %+v", m.st.repos)
	}
	repo := m.st.repos[0]
	if repo.ModuleID != "file-server" || repo.Release == nil || repo.Asset == nil {
		t.Fatalf("catalog entry incomplete: %+v (manifest hits=%d)", repo, manifestHits)
	}

	// Open the App Store from the menu (second item).
	m.menuIdx = 1
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.focusContent || m.activeTarget != targetAppStore {
		t.Fatalf("App Store not open: focus=%v target=%v", m.focusContent, m.activeTarget)
	}
	view := stripANSI(m.View(110, 34))
	mustContain(t, view, "File-Server", "App Store list")
	mustContain(t, view, "v1.2.0", "App Store release tag")
	mustContain(t, view, "File Server", "App Store detail")
	mustNotContain(t, view, "Other", "App Store list (no topic)")
	for _, want := range []string{"Enter  Install / Update", ""} {
		if want != "" {
			mustContain(t, view, want, "App Store footer")
		}
	}

	// Enter installs from the newest release.
	cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil || !m.st.busy {
		t.Fatalf("Enter did not start install: cmd=%v busy=%v", cmd != nil, m.st.busy)
	}
	msgs = collectBatch(t, cmd, 2*time.Second)
	var result storeInstallMsg
	found = false
	for _, msg := range msgs {
		if r, ok := msg.(storeInstallMsg); ok {
			result, found = r, true
		}
	}
	if !found {
		t.Fatalf("install did not return a result: %#v", msgs)
	}
	if result.err != nil {
		t.Fatalf("install failed: %v", result.err)
	}
	if downloads != 1 {
		t.Errorf("downloads = %d, want 1", downloads)
	}
	m.Update(result)
	if len(m.modules) != 1 || m.modules[0].ID != "file-server" || m.modules[0].Version != "1.2.0" {
		t.Fatalf("modules after install = %+v", m.modules)
	}
	if _, err := os.Stat(filepath.Join(p.ModulesDir(), "file-server", "module.json")); err != nil {
		t.Errorf("module files missing: %v", err)
	}
	if _, err := os.Stat(p.ModuleUnitFile("file-server")); err != nil {
		t.Errorf("module unit missing: %v", err)
	}
	// No downloaded archive stays on the live system.
	if left, _ := filepath.Glob(filepath.Join(p.StateDir(), "store", "downloads", "*")); len(left) != 0 {
		t.Errorf("downloads left behind: %v", left)
	}
	// The module was enabled and started through systemctl.
	var sys []string
	for _, c := range runner.CallsNamed("systemctl") {
		sys = append(sys, strings.Join(c.Args, " "))
	}
	joined := strings.Join(sys, ";")
	for _, want := range []string{"daemon-reload", "enable oldpc2cloud-module-file-server.service", "start oldpc2cloud-module-file-server.service"} {
		if !strings.Contains(joined, want) {
			t.Errorf("systemctl calls %q missing %q", joined, want)
		}
	}
	// The list now shows the module as installed and the menu has it.
	view = stripANSI(m.View(110, 34))
	mustContain(t, view, "installed", "App Store after install")
	found = false
	for _, it := range m.menuItems() {
		if it.target == targetModule && it.moduleID == "file-server" {
			found = true
		}
	}
	if !found {
		t.Error("installed module is missing from the main menu")
	}
}

// TestStoreCheckIntervalIsThirtySeconds verifies the 30 second check timing
// used by the one-second tick loop.
func TestStoreCheckIntervalIsThirtySeconds(t *testing.T) {
	env, _ := newTestEnv(t, &testutil.FakeRunner{})
	m := newMainModel(env, config.Default())
	if got := m.storeCheckInterval(); got != 30*time.Second {
		t.Fatalf("store check interval = %v, want 30s", got)
	}
	if !m.storeDue() {
		t.Fatal("first store check should be due right away")
	}
	m.st.lastCheck = time.Now()
	if m.storeDue() {
		t.Fatal("store check should not be due 29 seconds before the interval")
	}
	m.st.lastCheck = time.Now().Add(-31 * time.Second)
	if !m.storeDue() {
		t.Fatal("store check should be due after 30 seconds")
	}
}

// roundTripFunc adapts a function to http.RoundTripper.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
