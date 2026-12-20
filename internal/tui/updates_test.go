package tui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/testutil"
	"oldpc2cloud/internal/updater"
	"oldpc2cloud/internal/updater/isotest"
)

// tuiFakeOps is a minimal in-memory DiskOps implementation for the update
// screen tests. Directories are created in a temp root and mount points are
// recorded, so the real apply logic runs without touching any disk.
type tuiFakeOps struct {
	mu          sync.Mutex
	disks       []updater.BlockDevice
	cmdline     string
	persistence string
	prepared    []string
	bootloaders []updater.BootloaderInstall
	copied      [][2]string
	// files holds snapshots of the mounted target filesystems taken on
	// Unmount, keyed by path relative to the mount point (slash separated).
	files map[string][]byte
}

func (f *tuiFakeOps) ListDisks(ctx context.Context) ([]updater.BlockDevice, error) {
	return f.disks, nil
}

func (f *tuiFakeOps) Cmdline(ctx context.Context) (string, error) { return f.cmdline, nil }

func (f *tuiFakeOps) PrepareDisk(ctx context.Context, disk string, plan updater.PartitionPlan) (updater.PartitionDevices, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prepared = append(f.prepared, disk)
	return updater.PartitionDevices{ESP: "/dev/fake1", Slot: "/dev/fake2", Data: "/dev/fake3"}, nil
}

func (f *tuiFakeOps) FormatESP(ctx context.Context, dev, label string) error  { return nil }
func (f *tuiFakeOps) FormatExt4(ctx context.Context, dev, label string) error { return nil }
func (f *tuiFakeOps) Mount(ctx context.Context, dev, dir, fstype string) error {
	return os.MkdirAll(dir, 0o755)
}
func (f *tuiFakeOps) Unmount(ctx context.Context, dir string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.files == nil {
		f.files = map[string][]byte{}
	}
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			return nil
		}
		rel, rerr := filepath.Rel(dir, p)
		if rerr != nil {
			return nil
		}
		f.files[filepath.ToSlash(rel)] = data
		return nil
	})
	return nil
}
func (f *tuiFakeOps) RemountRW(ctx context.Context, dir string) error { return nil }
func (f *tuiFakeOps) InstallBootloader(ctx context.Context, in updater.BootloaderInstall) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bootloaders = append(f.bootloaders, in)
	return nil
}
func (f *tuiFakeOps) Sync(ctx context.Context) error { return nil }
func (f *tuiFakeOps) CopyTree(ctx context.Context, src, dst string, progress func(done, total int64)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.copied = append(f.copied, [2]string{src, dst})
	return os.MkdirAll(dst, 0o755)
}
func (f *tuiFakeOps) PersistenceSource(ctx context.Context) (string, error) {
	return f.persistence, nil
}

// newUpdateServer serves a GitHub releases list with one ISO release plus the
// ISO and its checksum from a local test server.
func newUpdateServer(t *testing.T, tag string) *httptest.Server {
	t.Helper()
	isoPath := filepath.Join(t.TempDir(), "oldpc2cloud.iso")
	if err := isotest.WriteISO(isoPath, isotest.SampleFiles()); err != nil {
		t.Fatal(err)
	}
	isoBytes, err := os.ReadFile(isoPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(isoBytes)
	hexSum := hex.EncodeToString(sum[:])
	checksum := hexSum + "  oldpc2cloud.iso\n"

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/a043-source/OS/releases":
			rel := []map[string]any{{
				"tag_name":     tag,
				"name":         "OldPC2Cloud " + tag,
				"published_at": "2026-12-19T10:00:00Z",
				"draft":        false,
				"prerelease":   false,
				"html_url":     "https://github.com/a043-source/OS/releases/tag/" + tag,
				"assets": []map[string]any{
					{"name": "oldpc2cloud.iso", "browser_download_url": srv.URL + "/oldpc2cloud.iso", "size": len(isoBytes), "state": "uploaded", "digest": "sha256:" + hexSum},
					{"name": "oldpc2cloud.iso.sha256", "browser_download_url": srv.URL + "/oldpc2cloud.iso.sha256", "size": len(checksum), "state": "uploaded"},
				},
			}}
			_ = json.NewEncoder(w).Encode(rel)
		case "/oldpc2cloud.iso":
			_, _ = w.Write(isoBytes)
		case "/oldpc2cloud.iso.sha256":
			_, _ = w.Write([]byte(checksum))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	old := updater.GitHubAPI
	updater.GitHubAPI = srv.URL
	t.Cleanup(func() { updater.GitHubAPI = old })
	return srv
}

// seedInstalledSlot writes the on-disk state of an installed PC that boots
// slot A with release build-12.
func seedInstalledSlot(t *testing.T, p paths.Paths, slotRoot string) {
	t.Helper()
	grubDir := filepath.Join(slotRoot, "boot", "grub")
	slotA := updater.SlotDir(slotRoot, updater.SlotA)
	if err := os.MkdirAll(slotA, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"vmlinuz", "initrd.img", "filesystem.squashfs"} {
		if err := os.WriteFile(filepath.Join(slotA, name), []byte("old-"+name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	meta, err := json.Marshal(updater.SlotMeta{Tag: "build-12"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(slotA, "slot.json"), meta, 0o644); err != nil {
		t.Fatal(err)
	}
	okA, empty := updater.SlotA, ""
	if err := updater.UpdateGrubEnv(filepath.Join(grubDir, "grubenv"), map[string]*string{
		"ok_slot": &okA, "new_slot": &empty, "new_booted": &empty,
	}); err != nil {
		t.Fatal(err)
	}
	cfg := updater.RenderGrubConfig(map[string]updater.SlotMeta{updater.SlotA: {Tag: "build-12"}}, "")
	if err := os.WriteFile(filepath.Join(grubDir, "grub.cfg"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p.ReleaseFile()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.ReleaseFile(), []byte(`{"tag":"build-12"}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

// openUpdatesTab moves the menu cursor to the Updates entry, opens it and
// returns the command of the automatic GitHub check.
func openUpdatesTab(t *testing.T, m *MainModel) tea.Cmd {
	t.Helper()
	items := m.menuItems()
	idx := -1
	for i, it := range items {
		if it.target == targetUpdates {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatal("menu has no Updates entry")
	}
	if idx+1 >= len(items) || items[idx+1].target != targetRestart {
		t.Fatalf("Updates entry must be right before Restart: %+v", items)
	}
	keys := make([]tea.KeyType, 0, idx+1)
	for i := 0; i < idx; i++ {
		keys = append(keys, tea.KeyDown)
	}
	keys = append(keys, tea.KeyEnter)
	cmd := pressKeys(m, keys...)
	if !m.focusContent || m.activeTarget != targetUpdates {
		t.Fatalf("Updates tab not open: focus=%v target=%v", m.focusContent, m.activeTarget)
	}
	return cmd
}

func TestUpdatesTabInstalledAutoFlow(t *testing.T) {
	srv := newUpdateServer(t, "build-13")
	var reboots int
	var mu sync.Mutex
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if filepath.Base(name) == "systemctl" && len(args) > 0 && args[0] == "reboot" {
			mu.Lock()
			reboots++
			mu.Unlock()
		}
		return "", nil
	}}
	env, p := newTestEnv(t, runner)
	slotRoot := filepath.Join(t.TempDir(), "medium")
	seedInstalledSlot(t, p, slotRoot)
	ops := &tuiFakeOps{cmdline: "BOOT_IMAGE=/live/vmlinuz oldpc2cloud.slot=a quiet"}
	svc := updater.NewServiceWithOps(p, ops, srv.Client(), nil)
	svc.Mounts.MediumDir = slotRoot
	env.Updater = svc
	m := seedMain(t, env, func(c *config.Config) {
		c.System.Language = "de-DE"
	})

	// Opening the tab checks GitHub automatically.
	cmd := openUpdatesTab(t, m)
	if !m.upd.checking {
		t.Fatal("opening the Updates tab did not start a GitHub check")
	}
	mustContain(t, stripANSI(m.View(100, 30)), "GitHub wird nach einem neuen Release durchsucht", "checking view")

	checkMsg := collectOne(t, cmd, 5*time.Second).(updateCheckMsg)
	if checkMsg.err != nil || checkMsg.release == nil || checkMsg.release.Tag != "build-13" {
		t.Fatalf("check result = %+v", checkMsg)
	}
	// Automatic updates are on by default: the download starts at once.
	cmd = m.Update(checkMsg)
	if cmd == nil || !m.upd.busy || m.upd.jobKind != updJobDownload || !m.upd.applyWhenDone {
		t.Fatalf("auto download not started: busy=%v kind=%q applyWhenDone=%v", m.upd.busy, m.upd.jobKind, m.upd.applyWhenDone)
	}
	if !m.upd.runtime.Installed || m.upd.runtime.Slot != updater.SlotA || m.upd.runtime.Tag != "build-12" {
		t.Fatalf("runtime = %+v", m.upd.runtime)
	}
	view := stripANSI(m.View(100, 30))
	mustContain(t, view, "ISO-Abbild wird heruntergeladen und geprüft", "download view")
	mustContain(t, view, "automatisch angewendet", "download view")
	mustContain(t, view, "build-12", "installed version")
	mustContain(t, view, "build-13", "newest release")

	dlMsg := collectOne(t, cmd, 10*time.Second).(updateDownloadMsg)
	if dlMsg.err != nil || dlMsg.dl == nil || dlMsg.dl.Tag != "build-13" {
		t.Fatalf("download result = %+v", dlMsg)
	}
	// The verified download is applied into the inactive slot.
	cmd = m.Update(dlMsg)
	if cmd == nil || !m.upd.busy || m.upd.jobKind != updJobApply {
		t.Fatalf("apply not started: busy=%v kind=%q", m.upd.busy, m.upd.jobKind)
	}
	mustContain(t, stripANSI(m.View(100, 30)), "Update wird in den freien Slot geschrieben", "apply view")

	applyMsg := collectOne(t, cmd, 10*time.Second).(updateApplyMsg)
	if applyMsg.err != nil || applyMsg.res == nil {
		t.Fatalf("apply failed: %v", applyMsg.err)
	}
	if applyMsg.res.Mode != updater.ApplyModeSlot || applyMsg.res.Slot != updater.SlotB || applyMsg.res.Tag != "build-13" || !applyMsg.res.RebootRequired {
		t.Fatalf("apply result = %+v", applyMsg.res)
	}
	cmd = m.Update(applyMsg)
	if cmd != nil {
		t.Fatal("apply result must not start the reboot immediately")
	}
	view = stripANSI(m.View(100, 30))
	mustContain(t, view, "build-13 wurde erfolgreich installiert", "success view")
	mustContain(t, view, "startet in", "restart countdown")
	if m.upd.rebootAt.IsZero() {
		t.Fatal("restart countdown was not scheduled")
	}
	if cmd := m.updatesTick(); cmd != nil {
		t.Fatal("restart started before the countdown ended")
	}

	// The boot configuration now points to slot B, slot A stays the fallback.
	envPath := filepath.Join(slotRoot, "boot", "grub", "grubenv")
	data, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	grubEnv, err := updater.ParseGrubEnv(data)
	if err != nil {
		t.Fatalf("parse grubenv: %v", err)
	}
	if grubEnv["ok_slot"] != "a" || grubEnv["new_slot"] != "b" || grubEnv["new_booted"] != "" {
		t.Fatalf("grubenv after apply = %+v", grubEnv)
	}
	metaB, ok := updater.ReadSlotMeta(updater.SlotDir(slotRoot, updater.SlotB))
	if !ok || metaB.Tag != "build-13" {
		t.Fatalf("slot B metadata = %+v (ok=%v)", metaB, ok)
	}
	cfgData, err := os.ReadFile(filepath.Join(slotRoot, "boot", "grub", "grub.cfg"))
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, string(cfgData), "build-13", "grub.cfg")

	// Once the pause is over, the screen asks systemd to reboot.
	m.upd.rebootAt = time.Now().Add(-time.Millisecond)
	cmd = m.updatesTick()
	if cmd == nil {
		t.Fatal("countdown did not start the restart")
	}
	rebootMsg := collectOne(t, cmd, 5*time.Second).(updateRebootMsg)
	if rebootMsg.err != nil {
		t.Fatalf("reboot failed: %v", rebootMsg.err)
	}
	m.Update(rebootMsg)
	if !m.upd.rebootSent || m.upd.busy {
		t.Fatalf("reboot state: sent=%v busy=%v", m.upd.rebootSent, m.upd.busy)
	}
	mu.Lock()
	gotReboots := reboots
	mu.Unlock()
	if gotReboots != 1 {
		t.Fatalf("systemctl reboot calls = %d, want 1", gotReboots)
	}
	mustContain(t, stripANSI(m.View(100, 30)), "Neustart angefordert", "restart requested view")
}

func TestUpdatesTabUpToDateAndCheckAgain(t *testing.T) {
	srv := newUpdateServer(t, "build-12")
	env, p := newTestEnv(t, &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		return "", nil
	}})
	slotRoot := filepath.Join(t.TempDir(), "medium")
	seedInstalledSlot(t, p, slotRoot)
	ops := &tuiFakeOps{cmdline: "oldpc2cloud.slot=a"}
	svc := updater.NewServiceWithOps(p, ops, srv.Client(), nil)
	svc.Mounts.MediumDir = slotRoot
	env.Updater = svc
	m := seedMain(t, env, nil)

	cmd := openUpdatesTab(t, m)
	checkMsg := collectOne(t, cmd, 5*time.Second).(updateCheckMsg)
	if checkMsg.err != nil || checkMsg.release == nil || checkMsg.release.Tag != "build-12" {
		t.Fatalf("check result = %+v", checkMsg)
	}
	// Nothing newer: no download, no apply.
	if cmd := m.Update(checkMsg); cmd != nil {
		t.Fatal("up-to-date system started a download")
	}
	if m.upd.busy {
		t.Fatal("up-to-date system became busy")
	}
	view := stripANSI(m.View(100, 30))
	mustContain(t, view, "OldPC2Cloud is up to date.", "up-to-date view")
	mustContain(t, view, "Press R to check GitHub again.", "up-to-date view")
	mustContain(t, view, "build-12", "release row")

	// R checks GitHub again.
	cmd = pressRunes(m, "r")
	if cmd == nil || !m.upd.checking {
		t.Fatalf("R did not start a new check: cmd=%v checking=%v", cmd == nil, m.upd.checking)
	}
	checkMsg = collectOne(t, cmd, 5*time.Second).(updateCheckMsg)
	if checkMsg.err != nil || checkMsg.release == nil {
		t.Fatalf("second check result = %+v", checkMsg)
	}
	if cmd := m.Update(checkMsg); cmd != nil {
		t.Fatal("second check started a job")
	}

	// Esc leaves the tab when no job is running.
	pressKeys(m, tea.KeyEsc)
	if m.focusContent {
		t.Fatal("Esc did not leave the Updates tab")
	}
}

func TestUpdatesTabManualCheckAndCancelDownload(t *testing.T) {
	srv := newUpdateServer(t, "build-13")
	env, p := newTestEnv(t, &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		return "", nil
	}})
	slotRoot := filepath.Join(t.TempDir(), "medium")
	seedInstalledSlot(t, p, slotRoot)
	ops := &tuiFakeOps{cmdline: "oldpc2cloud.slot=a"}
	svc := updater.NewServiceWithOps(p, ops, srv.Client(), nil)
	svc.Mounts.MediumDir = slotRoot
	env.Updater = svc
	m := seedMain(t, env, func(c *config.Config) {
		c.System.Language = "de-DE"
		c.Updates.AutoCheck = false
	})

	cmd := openUpdatesTab(t, m)
	checkMsg := collectOne(t, cmd, 5*time.Second).(updateCheckMsg)
	if checkMsg.err != nil || checkMsg.release == nil || checkMsg.release.Tag != "build-13" {
		t.Fatalf("check result = %+v", checkMsg)
	}
	// Automatic updates are off: the check must not start a download.
	if cmd := m.Update(checkMsg); cmd != nil {
		t.Fatal("automatic updates are off, but a download started")
	}
	if m.upd.busy {
		t.Fatal("automatic updates are off, but the screen is busy")
	}
	view := stripANSI(m.View(100, 30))
	mustContain(t, view, "Enter: build-13 installieren und den PC neu starten", "manual action hint")

	// Enter starts download, apply and restart.
	cmd = pressKeys(m, tea.KeyEnter)
	if cmd == nil || !m.upd.busy || m.upd.jobKind != updJobDownload || !m.upd.applyWhenDone {
		t.Fatalf("Enter did not start the full update: busy=%v kind=%q", m.upd.busy, m.upd.jobKind)
	}
	// While the download runs, other keys are ignored and Esc cancels it.
	if c := pressKeys(m, tea.KeyDown); c != nil {
		t.Fatal("Down returned a command during the download")
	}
	pressKeys(m, tea.KeyEsc)
	dlMsg := collectOne(t, cmd, 5*time.Second).(updateDownloadMsg)
	if dlMsg.err == nil || dlMsg.dl != nil {
		t.Fatalf("canceled download returned %+v", dlMsg)
	}
	if cmd := m.Update(dlMsg); cmd != nil {
		t.Fatal("canceled download continued with another job")
	}
	if m.upd.busy || m.upd.applyWhenDone {
		t.Fatalf("canceled download state: busy=%v applyWhenDone=%v", m.upd.busy, m.upd.applyWhenDone)
	}
	view = stripANSI(m.View(100, 30))
	mustContain(t, view, "Der Download wurde abgebrochen.", "cancel notice")
	if _, err := os.Stat(filepath.Join(updater.SlotDir(slotRoot, updater.SlotB), "slot.json")); !os.IsNotExist(err) {
		t.Errorf("canceled download changed slot B: %v", err)
	}
}

func TestUpdatesTabFirstInstallDiskChoice(t *testing.T) {
	srv := newUpdateServer(t, "build-13")
	var mu sync.Mutex
	var rebootArgs [][]string
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if filepath.Base(name) == "systemctl" && len(args) > 0 && args[0] == "reboot" {
			mu.Lock()
			rebootArgs = append(rebootArgs, append([]string(nil), args...))
			mu.Unlock()
		}
		return "", nil
	}}
	env, p := newTestEnv(t, runner)
	ops := &tuiFakeOps{disks: []updater.BlockDevice{
		{Name: "sda", Path: "/dev/sda", Type: "disk", Size: 120 << 30, Model: "Disk One", Tran: "sata", Children: []updater.BlockDevice{
			{Name: "sda1", Path: "/dev/sda1", Type: "part", FSType: "ext4", Mountpoints: []string{"/mnt/data"}},
		}},
		{Name: "sdb", Path: "/dev/sdb", Type: "disk", Size: 64 << 30, Model: "Disk Two", Tran: "sata"},
	}}
	slotRoot := filepath.Join(t.TempDir(), "medium")
	svc := updater.NewServiceWithOps(p, ops, srv.Client(), nil)
	svc.Mounts.MediumDir = slotRoot
	env.Updater = svc
	m := seedMain(t, env, nil)

	cmd := openUpdatesTab(t, m)
	checkMsg := collectOne(t, cmd, 5*time.Second).(updateCheckMsg)
	if checkMsg.err != nil || checkMsg.release == nil {
		t.Fatalf("check result = %+v", checkMsg)
	}
	if checkMsg.runtime.Installed {
		t.Fatalf("live system detected as installed: %+v", checkMsg.runtime)
	}
	if checkMsg.targets == nil || checkMsg.targets.Auto != nil || len(checkMsg.targets.Candidates) != 2 {
		t.Fatalf("targets = %+v", checkMsg.targets)
	}
	// Two internal disks: the screen asks which disk to use instead of
	// downloading right away.
	cmd = m.Update(checkMsg)
	if cmd != nil || m.upd.busy {
		t.Fatal("download started before the disk was chosen")
	}
	if !m.upd.choosingDisk || len(m.upd.disks) != 2 {
		t.Fatalf("disk choice not shown: choosing=%v disks=%+v", m.upd.choosingDisk, m.upd.disks)
	}
	view := stripANSI(m.View(100, 30))
	mustContain(t, view, "Choose the internal disk", "disk choice view")
	mustContain(t, view, "/dev/sda", "disk choice view")
	mustContain(t, view, "/dev/sdb", "disk choice view")
	mustContain(t, view, "Disk Two", "disk choice view")
	mustContain(t, view, "live USB stick, not installed", "live runtime line")

	// Select the second disk and confirm: install, apply and restart run
	// automatically from here.
	cmd = pressKeys(m, tea.KeyDown, tea.KeyEnter)
	if cmd == nil || !m.upd.busy || m.upd.jobKind != updJobDownload || !m.upd.applyWhenDone {
		t.Fatalf("confirming the disk did not start the download: busy=%v kind=%q", m.upd.busy, m.upd.jobKind)
	}
	if m.upd.choosingDisk || m.upd.diskChoice == nil || m.upd.diskChoice.Path != "/dev/sdb" {
		t.Fatalf("disk choice = %+v (choosing=%v)", m.upd.diskChoice, m.upd.choosingDisk)
	}
	dlMsg := collectOne(t, cmd, 10*time.Second).(updateDownloadMsg)
	if dlMsg.err != nil || dlMsg.dl == nil {
		t.Fatalf("download result = %+v", dlMsg)
	}
	cmd = m.Update(dlMsg)
	if cmd == nil || m.upd.jobKind != updJobApply {
		t.Fatalf("apply not started: kind=%q", m.upd.jobKind)
	}
	mustContain(t, stripANSI(m.View(100, 30)), "Installing OldPC2Cloud on the internal disk", "install view")

	applyMsg := collectOne(t, cmd, 10*time.Second).(updateApplyMsg)
	if applyMsg.err != nil || applyMsg.res == nil {
		t.Fatalf("first installation failed: %v", applyMsg.err)
	}
	if applyMsg.res.Mode != updater.ApplyModeInstall || applyMsg.res.Slot != updater.SlotA || applyMsg.res.Disk != "/dev/sdb" || applyMsg.res.Tag != "build-13" {
		t.Fatalf("install result = %+v", applyMsg.res)
	}
	ops.mu.Lock()
	prepared := append([]string(nil), ops.prepared...)
	bootloaders := append([]updater.BootloaderInstall(nil), ops.bootloaders...)
	ops.mu.Unlock()
	if len(prepared) != 1 || prepared[0] != "/dev/sdb" {
		t.Fatalf("partitioned disks = %v, want [/dev/sdb]", prepared)
	}
	if len(bootloaders) != 1 || bootloaders[0].Disk != "/dev/sdb" || bootloaders[0].SlotRoot == "" || bootloaders[0].ESPDir == "" {
		t.Fatalf("bootloader installs = %+v", bootloaders)
	}
	// The target partitions were unmounted after writing: inspect their
	// snapshots. install.json lives on the data partition, the boot
	// configuration on the slot partition.
	ops.mu.Lock()
	installData := append([]byte(nil), ops.files["rw/etc/oldpc2cloud/install.json"]...)
	grubData := append([]byte(nil), ops.files["boot/grub/grubenv"]...)
	persistConf := string(ops.files["persistence.conf"])
	slotMeta := string(ops.files["oldpc2cloud/slots/a/slot.json"])
	ops.mu.Unlock()
	var install updater.InstallInfo
	if err := json.Unmarshal(installData, &install); err != nil {
		t.Fatalf("install.json missing or invalid in data snapshot: %v\n%q", err, installData)
	}
	if install.SlotA == nil || install.SlotA.Tag != "build-13" || install.Disk != "/dev/sdb" || install.Version != 1 {
		t.Fatalf("install.json = %+v", install)
	}
	grubEnv, err := updater.ParseGrubEnv(grubData)
	if err != nil || grubEnv["ok_slot"] != "a" || grubEnv["new_slot"] != "" {
		t.Fatalf("grubenv after first install = %+v (err=%v) raw=%q", grubEnv, err, grubData)
	}
	if persistConf != "/ union\n" {
		t.Fatalf("persistence.conf = %q", persistConf)
	}
	mustContain(t, slotMeta, `"build-13"`, "slot A metadata")

	cmd = m.Update(applyMsg)
	if cmd != nil {
		t.Fatal("apply result must not start a command directly")
	}
	view = stripANSI(m.View(100, 30))
	mustContain(t, view, "build-13 was installed successfully.", "install success view")
	mustContain(t, view, "Remove the USB stick", "usb stick hint")
	mustContain(t, view, "press Enter to restart", "restart hint")
	// The first installation waits: restarting with the live USB stick still
	// attached could boot the stick again.
	if !m.upd.rebootAt.IsZero() {
		t.Fatalf("first installation must not auto-restart, rebootAt=%v", m.upd.rebootAt)
	}
	if c := m.updatesTick(); c != nil {
		t.Fatal("tick started the restart after the first installation")
	}
	// Enter restarts the PC from the internal disk.
	cmd = pressKeys(m, tea.KeyEnter)
	if cmd == nil {
		t.Fatal("Enter did not start the restart after the first installation")
	}
	rebootMsg := collectOne(t, cmd, 5*time.Second).(updateRebootMsg)
	if rebootMsg.err != nil {
		t.Fatalf("reboot failed: %v", rebootMsg.err)
	}
	m.Update(rebootMsg)
	mu.Lock()
	got := len(rebootArgs)
	mu.Unlock()
	if got != 1 {
		t.Fatalf("systemctl reboot calls = %d, want 1", got)
	}
}

func TestUpdatesTabWithoutService(t *testing.T) {
	env, _ := newTestEnv(t, nil)
	env.Updater = nil
	m := seedMain(t, env, nil)
	// Without a service the screen reports that updates are disabled.
	cmd := openUpdatesTab(t, m)
	if cmd != nil || !m.upd.checked || m.upd.checkErr == "" {
		t.Fatalf("expected disabled state: cmd=%v checked=%v err=%q", cmd == nil, m.upd.checked, m.upd.checkErr)
	}
	mustContain(t, stripANSI(m.View(100, 30)), "GitHub check failed", "disabled view")
	if strings.TrimSpace(m.upd.checkErr) == "" {
		t.Fatal("missing explanation for the disabled update check")
	}
	// Enter retries the check and stays on the screen without a service.
	if c := pressKeys(m, tea.KeyEnter); c != nil {
		t.Fatal("Enter returned a command without an updater service")
	}
	pressKeys(m, tea.KeyEsc)
	if m.focusContent {
		t.Fatal("Esc did not leave the Updates tab")
	}
}
