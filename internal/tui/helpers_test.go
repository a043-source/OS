package tui

import (
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/modules"
	"oldpc2cloud/internal/network"
	"oldpc2cloud/internal/onboarding"
	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/sound"
	"oldpc2cloud/internal/sysrun"
	"oldpc2cloud/internal/system"
	"oldpc2cloud/internal/testutil"
)

// newTestEnv builds a fully wired Env whose files live under a temp root and
// whose host commands go to a FakeRunner.
func newTestEnv(t *testing.T, runner sysrun.Runner) (Env, paths.Paths) {
	t.Helper()
	p := paths.New(t.TempDir())
	if runner == nil {
		runner = &testutil.FakeRunner{}
	}
	level := new(slog.LevelVar)
	env := Env{
		Paths:     p,
		Runner:    runner,
		Collector: system.NewCollector(),
		System:    system.NewManager(runner, p, 5),
		Network:   network.NewService(runner, p, 5),
		Sound:     sound.NewPlayer(runner),
		Modules:   modules.NewManager(runner, p, "0.1.0", 5),
		Logger:    slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: level})),
		LogLevel:  level,
		Version:   "0.1.0",
	}
	env.Network.VerifyRetryDelay = time.Millisecond
	env.Network.VerifyAttempts = 1
	return env, p
}

// stripANSI removes terminal styling so tests can assert on visible text.
func stripANSI(s string) string {
	return ansi.Strip(s)
}

type appHarness struct {
	t   *testing.T
	app *App
}

func newHarness(t *testing.T, app *App) *appHarness {
	t.Helper()
	if app == nil {
		app = NewApp(Env{})
	}
	return &appHarness{t: t, app: app}
}

// startHarness creates an App, finishes the splash phase and returns it.
func startHarness(t *testing.T, env Env) *appHarness {
	t.Helper()
	app := NewApp(env)
	if app.phase == phaseError {
		t.Fatalf("NewApp entered error phase: %v", app.err)
	}
	h := &appHarness{t: t, app: app}
	h.send(splashDoneMsg{})
	return h
}

func (h *appHarness) send(msg tea.Msg) tea.Cmd {
	h.t.Helper()
	model, cmd := h.app.Update(msg)
	next, ok := model.(*App)
	if !ok {
		h.t.Fatalf("Update returned %T, want *App", model)
	}
	h.app = next
	return cmd
}

func (h *appHarness) key(k tea.KeyType) tea.Cmd {
	return h.send(tea.KeyMsg{Type: k})
}

func (h *appHarness) runes(text string) tea.Cmd {
	return h.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
}

func (h *appHarness) view(w, hgt int) string {
	h.send(tea.WindowSizeMsg{Width: w, Height: hgt})
	return stripANSI(h.app.View())
}

func keyMsg(k tea.KeyType) tea.KeyMsg { return tea.KeyMsg{Type: k} }

// collectBatch starts cmd and collects messages that complete quickly,
// ignoring long-running timer ticks. The long tick goroutines finish
// harmlessly after the test helper returns.
func collectBatch(t *testing.T, cmd tea.Cmd, wait time.Duration) []tea.Msg {
	t.Helper()
	if cmd == nil {
		return nil
	}
	first := cmd()
	if first == nil {
		return nil
	}
	// Batches may be nested (withBusy, Init) and may contain timer ticks;
	// flatten them and drop ticks so only real messages are collected.
	isTick := func(msg tea.Msg) bool {
		switch msg.(type) {
		case obTickMsg, obIdleTickMsg, idleTickMsg, busyTickMsg, netTickMsg, modTickMsg, tickMsg, splashTickMsg:
			return true
		}
		return false
	}
	ch := make(chan tea.Msg, 64)
	var run func(c tea.Cmd, depth int)
	run = func(c tea.Cmd, depth int) {
		if c == nil || depth > 4 {
			return
		}
		go func() {
			defer func() { _ = recover() }()
			msg := c()
			if batch, ok := msg.(tea.BatchMsg); ok {
				for _, sub := range batch {
					run(sub, depth+1)
				}
				return
			}
			ch <- msg
		}()
	}
	var out []tea.Msg
	timer := time.NewTimer(wait)
	defer timer.Stop()
	batch, ok := first.(tea.BatchMsg)
	if !ok {
		if isTick(first) {
			return nil
		}
		return []tea.Msg{first}
	}
	for _, c := range batch {
		run(c, 0)
	}
	for {
		select {
		case msg := <-ch:
			if msg == nil || isTick(msg) {
				continue
			}
			out = append(out, msg)
		case <-timer.C:
			return out
		}
	}
}

// collectOne asserts that exactly one non-tick message arrives quickly.
func collectOne(t *testing.T, cmd tea.Cmd, wait time.Duration) tea.Msg {
	t.Helper()
	msgs := collectBatch(t, cmd, wait)
	if len(msgs) == 0 {
		t.Fatal("command did not produce a message in time")
	}
	if len(msgs) > 1 {
		t.Fatalf("command produced %d messages, want 1: %#v", len(msgs), msgs)
	}
	return msgs[0]
}

// writeAccountFiles creates minimal passwd/group files in the alt root.
func writeAccountFiles(t *testing.T, p paths.Paths) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p.Host("/etc/passwd")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Host("/etc/passwd"), []byte("root:x:0:0:root:/root:/bin/bash\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Host("/etc/group"), []byte("root:x:0:\nsudo:x:27:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// seedMain writes a valid config and completed onboarding state, then starts
// the App directly in the main interface.
func seedMain(t *testing.T, env Env, mutate func(*config.Config)) *MainModel {
	t.Helper()
	cfg := config.Default()
	if mutate != nil {
		mutate(cfg)
	}
	if err := config.Save(env.Paths.ConfigFile(), cfg); err != nil {
		t.Fatalf("seed config: %v", err)
	}
	st := onboarding.NewState()
	st.Step = onboarding.StepComplete
	st.AdminUsername = "alice"
	st.AdminCreated = true
	st.MarkCompleted(time.Now())
	if err := onboarding.Save(env.Paths.OnboardingFile(), st); err != nil {
		t.Fatalf("seed onboarding: %v", err)
	}
	h := startHarness(t, env)
	if h.app.phase != phaseMain || h.app.main == nil {
		t.Fatalf("app did not enter main phase: phase=%v", h.app.phase)
	}
	h.send(tea.WindowSizeMsg{Width: 100, Height: 30})
	return h.app.main
}

func sampleSnapshot() *system.Snapshot {
	now := time.Date(2026, 12, 17, 12, 34, 56, 0, time.UTC)
	root := system.Filesystem{
		Device: "/dev/sda1", Mount: "/", Type: "ext4", TotalBytes: 100 << 30, UsedBytes: 42 << 30,
		FreeBytes: 58 << 30, UsedPercent: 42,
	}
	home := system.Filesystem{
		Device: "/dev/sda2", Mount: "/home", Type: "ext4", TotalBytes: 500 << 30, UsedBytes: 475 << 30,
		FreeBytes: 25 << 30, UsedPercent: 95,
	}
	return &system.Snapshot{
		Hostname: "oldpc-server", OSName: "Debian GNU/Linux 13 (trixie)", KernelVersion: "6.12.0-amd64",
		Architecture: "amd64", CPUModel: "Quad Core Test CPU", CPUCores: 4, CPUPercent: 42,
		Load1: 0.5, Load5: 0.4, Load15: 0.3,
		Memory:         system.MemoryStats{TotalBytes: 8 << 30, UsedBytes: 2 << 30, AvailableBytes: 6 << 30, UsedPercent: 25, SwapTotalBytes: 1 << 30, SwapUsedBytes: 1 << 28},
		RootFilesystem: root, Filesystems: []system.Filesystem{root, home},
		Uptime: 50*time.Hour + 3*time.Minute + 4*time.Second, BootTime: now.Add(-(50*time.Hour + 3*time.Minute + 4*time.Second)), CollectedAt: now,
	}
}

// writeTestModule installs a complete module directory in the alt root.
func writeTestModule(t *testing.T, p paths.Paths, id, name, version string, deps []string, withUnit, withConfig bool) {
	t.Helper()
	dir := filepath.Join(p.ModulesDir(), id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	m := map[string]any{
		"schema_version": 1,
		"id":             id,
		"name":           name,
		"version":        version,
		"description":    "A real module directory used by interface tests.",
		"compatibility":  map[string]any{"architectures": []string{"any"}, "min_oldpc2cloud": "0.1.0"},
		"dependencies":   deps,
	}
	if withConfig {
		m["config_defaults"] = "defaults.json"
		if err := os.WriteFile(filepath.Join(dir, "defaults.json"), []byte("{\n  \"share_name\": \"files\"\n}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "module.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if withUnit {
		if err := os.MkdirAll(filepath.Dir(p.ModuleUnitFile(id)), 0o755); err != nil {
			t.Fatal(err)
		}
		unit := "[Unit]\nDescription=" + name + "\n[Service]\nExecStart=/bin/true\n"
		if err := os.WriteFile(p.ModuleUnitFile(id), []byte(unit), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// callsByBase finds recorded commands by base executable name, because some
// callers resolve tools through PATH before running them.
func callsByBase(runner *testutil.FakeRunner, name string) []testutil.Call {
	var out []testutil.Call
	for _, c := range runner.Calls() {
		if c.Name == name || filepath.Base(c.Name) == name {
			out = append(out, c)
		}
	}
	return out
}

func writeRaw(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func globBackups(path string) ([]string, error) {
	return filepath.Glob(path + ".invalid-*")
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func mustContain(t *testing.T, haystack, needle, label string) {
	t.Helper()
	if !strings.Contains(haystack, needle) {
		t.Errorf("%s does not contain %q:\n%s", label, needle, haystack)
	}
}

func mustNotContain(t *testing.T, haystack, needle, label string) {
	t.Helper()
	if strings.Contains(haystack, needle) {
		t.Errorf("%s unexpectedly contains %q:\n%s", label, needle, haystack)
	}
}
