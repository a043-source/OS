package updater

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/testutil"
	"oldpc2cloud/internal/updater/isotest"
)

var testISOFiles = isotest.SampleFiles()

// fakeOps is an in-memory DiskOps for service tests. Mounted directories are
// plain directories; Unmount stores a snapshot of the small text files inside
// so the test can inspect the installed layout after the work directory is
// removed.
type fakeOps struct {
	mu           sync.Mutex
	disks        []BlockDevice
	cmdline      string
	persistence  string
	devs         PartitionDevices
	prepareErr   error
	remountErr   error
	bootErr      error
	prepared     []PartitionPlan
	preparedDisk []string
	formatted    []string
	remounts     []string
	bootloaders  []BootloaderInstall
	syncs        int
	copied       [][2]string
	snapshot     map[string]map[string]string
}

func newFakeOps() *fakeOps {
	return &fakeOps{
		devs:     PartitionDevices{ESP: "/dev/fake-esp", Slot: "/dev/fake-slot", Data: "/dev/fake-data"},
		snapshot: map[string]map[string]string{},
	}
}

func (f *fakeOps) ListDisks(ctx context.Context) ([]BlockDevice, error) { return f.disks, nil }
func (f *fakeOps) Cmdline(ctx context.Context) (string, error)          { return f.cmdline, nil }

func (f *fakeOps) PrepareDisk(ctx context.Context, disk string, plan PartitionPlan) (PartitionDevices, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prepared = append(f.prepared, plan)
	f.preparedDisk = append(f.preparedDisk, disk)
	if f.prepareErr != nil {
		return PartitionDevices{}, f.prepareErr
	}
	return f.devs, nil
}

func (f *fakeOps) FormatESP(ctx context.Context, dev, label string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.formatted = append(f.formatted, "esp:"+label+":"+dev)
	return nil
}

func (f *fakeOps) FormatExt4(ctx context.Context, dev, label string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.formatted = append(f.formatted, "ext4:"+label+":"+dev)
	return nil
}

func (f *fakeOps) Mount(ctx context.Context, dev, dir, fstype string) error {
	return os.MkdirAll(dir, 0o755)
}

func (f *fakeOps) Unmount(ctx context.Context, dir string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snapshot[dir] = snapshotTree(dir)
	return nil
}

func (f *fakeOps) RemountRW(ctx context.Context, dir string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.remounts = append(f.remounts, dir)
	return f.remountErr
}

func (f *fakeOps) InstallBootloader(ctx context.Context, in BootloaderInstall) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bootloaders = append(f.bootloaders, in)
	return f.bootErr
}

func (f *fakeOps) Sync(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncs++
	return nil
}

func (f *fakeOps) CopyTree(ctx context.Context, src, dst string, progress func(done, total int64)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.copied = append(f.copied, [2]string{src, dst})
	if progress != nil {
		progress(1, 1)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dst, "copied.flag"), []byte("from "+src), 0o644)
}

func (f *fakeOps) PersistenceSource(ctx context.Context) (string, error) { return f.persistence, nil }

// snapshotTree records small regular files below dir (first 4 KiB each).
func snapshotTree(dir string) map[string]string {
	out := map[string]string{}
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		rel, rerr := filepath.Rel(dir, path)
		if rerr != nil {
			return nil
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil
		}
		if len(data) > 4096 {
			data = data[:4096]
		}
		out[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	return out
}

// buildTestISO writes a synthetic OldPC2Cloud ISO into dir and returns its
// path and size.
func buildTestISO(t *testing.T, dir string) (string, int64) {
	t.Helper()
	isoPath := filepath.Join(dir, "oldpc2cloud-build-13.iso")
	if err := isotest.WriteISO(isoPath, testISOFiles); err != nil {
		t.Fatalf("build test ISO: %v", err)
	}
	fi, err := os.Stat(isoPath)
	if err != nil {
		t.Fatal(err)
	}
	return isoPath, fi.Size()
}

// installedSlotFixture creates the files of an installed system that boots
// from slot A inside slotRoot.
func installedSlotFixture(t *testing.T, p paths.Paths, slotRoot string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(slotRoot, "boot", "grub"), 0o755); err != nil {
		t.Fatal(err)
	}
	slotA := SlotDir(slotRoot, SlotA)
	if err := os.MkdirAll(slotA, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"vmlinuz", "initrd.img", "filesystem.squashfs"} {
		if err := os.WriteFile(filepath.Join(slotA, name), []byte("old-"+name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeJSONFile(filepath.Join(slotA, slotMetaName), SlotMeta{Tag: "build-12"}); err != nil {
		t.Fatal(err)
	}
	okA, empty := SlotA, ""
	if err := UpdateGrubEnv(filepath.Join(slotRoot, "boot", "grub", "grubenv"), map[string]*string{"ok_slot": &okA, "new_slot": &empty, "new_booted": &empty}); err != nil {
		t.Fatal(err)
	}
	cfg := RenderGrubConfig(map[string]SlotMeta{SlotA: {Tag: "build-12"}}, "")
	if err := os.WriteFile(filepath.Join(slotRoot, "boot", "grub", "grub.cfg"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	// Build information staged in the running image.
	if err := os.MkdirAll(filepath.Dir(p.ReleaseFile()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.ReleaseFile(), []byte(`{"tag":"build-12"}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestApplySlotThenCommitBoot(t *testing.T) {
	isoDir := t.TempDir()
	isoPath, isoSize := buildTestISO(t, isoDir)
	p := paths.New(t.TempDir())
	ops := newFakeOps()
	ops.cmdline = "BOOT_IMAGE=/boot/vmlinuz boot=live quiet oldpc2cloud.slot=a panic=10"
	slotRoot := t.TempDir()
	installedSlotFixture(t, p, slotRoot)

	svc := NewServiceWithOps(p, ops, nil, nil)
	svc.Mounts.MediumDir = slotRoot
	rt := svc.Runtime(context.Background())
	if !rt.Installed || rt.Slot != "a" || rt.Tag != "build-12" {
		t.Fatalf("runtime = %+v", rt)
	}
	dl := &Downloaded{Path: isoPath, SHA256: strings.Repeat("ab", 32), Size: isoSize, Tag: "build-13"}
	rel := &Release{Tag: "build-13", Name: "V13"}
	prog := &Progress{}
	res, err := svc.Apply(context.Background(), dl, rel, "", prog)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if res.Mode != ApplyModeSlot || res.Slot != SlotB || res.Tag != "build-13" || !res.RebootRequired {
		t.Errorf("result = %+v", res)
	}
	if len(ops.remounts) != 1 || ops.remounts[0] != slotRoot {
		t.Errorf("remounts = %v", ops.remounts)
	}
	if ops.syncs == 0 {
		t.Error("Sync was not called")
	}
	// The new files are in slot B, slot A is untouched.
	for _, name := range []string{"vmlinuz", "initrd.img", "filesystem.squashfs"} {
		got, err := os.ReadFile(filepath.Join(SlotDir(slotRoot, SlotB), name))
		if err != nil || string(got) != string(testISOFiles[name]) {
			t.Errorf("slot b %s not extracted correctly (err=%v)", name, err)
		}
		old, err := os.ReadFile(filepath.Join(SlotDir(slotRoot, SlotA), name))
		if err != nil || string(old) != "old-"+name {
			t.Errorf("slot a %s changed (err=%v)", name, err)
		}
	}
	metaB, ok := ReadSlotMeta(SlotDir(slotRoot, SlotB))
	if !ok || metaB.Tag != "build-13" || metaB.SHA256 != dl.SHA256 || metaB.SquashFS != int64(len(testISOFiles["filesystem.squashfs"])) {
		t.Errorf("slot b meta = %+v ok=%v", metaB, ok)
	}
	// GRUB configuration: both slots listed, slot B pending.
	cfg, _ := os.ReadFile(filepath.Join(slotRoot, "boot", "grub", "grub.cfg"))
	for _, want := range []string{`--id oldpc2cloud-a`, `--id oldpc2cloud-b`, `--id oldpc2cloud-b`, `if [ "${new_slot}" = "b" ]; then`, "set default=1", "set default=0", "linux /oldpc2cloud/slots/b/vmlinuz", "oldpc2cloud.slot=b"} {
		if !strings.Contains(string(cfg), want) {
			t.Errorf("grub.cfg lacks %q:\n%s", want, cfg)
		}
	}
	envData, _ := os.ReadFile(filepath.Join(slotRoot, "boot", "grub", "grubenv"))
	env, err := ParseGrubEnv(envData)
	if err != nil {
		t.Fatalf("parse grubenv: %v", err)
	}
	if env["new_slot"] != "b" || env["new_booted"] != "" || env["ok_slot"] != "a" {
		t.Errorf("grubenv after apply = %+v", env)
	}
	// install.json records slot B and lives on the persistence path.
	info, _ := ReadInstallInfo(p.InstallFile())
	if info.SlotB == nil || info.SlotB.Tag != "build-13" || info.SlotA == nil || info.SlotA.Tag != "build-12" || info.UpdatedAt == "" {
		t.Errorf("install info = %+v", info)
	}
	if prog.Phase() != PhaseSync {
		t.Errorf("progress phase = %q", prog.Phase())
	}

	// The new slot boots: the app confirms it through CommitBoot.
	ops.cmdline = "BOOT_IMAGE=/boot/vmlinuz boot=live oldpc2cloud.slot=b panic=10"
	if err := svc.CommitBoot(context.Background()); err != nil {
		t.Fatalf("CommitBoot: %v", err)
	}
	envData, _ = os.ReadFile(filepath.Join(slotRoot, "boot", "grub", "grubenv"))
	env, _ = ParseGrubEnv(envData)
	if env["ok_slot"] != "b" || env["new_slot"] != "" || env["new_booted"] != "" {
		t.Errorf("grubenv after commit = %+v", env)
	}
	if len(ops.remounts) != 2 {
		t.Errorf("CommitBoot remounts = %v", ops.remounts)
	}
	// A second CommitBoot with the confirmed state is a no-op.
	if err := svc.CommitBoot(context.Background()); err != nil {
		t.Fatalf("second CommitBoot: %v", err)
	}
	if len(ops.remounts) != 2 {
		t.Errorf("second CommitBoot touched the disk: %v", ops.remounts)
	}
	// Next update goes back to slot A.
	res, err = svc.Apply(context.Background(), dl, &Release{Tag: "build-14"}, "", nil)
	if err != nil {
		t.Fatalf("second Apply: %v", err)
	}
	if res.Slot != SlotA {
		t.Errorf("second update slot = %q, want a", res.Slot)
	}
}

func TestApplySlotRefusesBrokenCurrentSlotAndKeepsConfig(t *testing.T) {
	isoPath, isoSize := buildTestISO(t, t.TempDir())
	p := paths.New(t.TempDir())
	ops := newFakeOps()
	ops.cmdline = "boot=live oldpc2cloud.slot=a"
	slotRoot := t.TempDir()
	installedSlotFixture(t, p, slotRoot)
	// Remove the kernel of the running slot: no fallback would exist.
	if err := os.Remove(filepath.Join(SlotDir(slotRoot, SlotA), "vmlinuz")); err != nil {
		t.Fatal(err)
	}
	beforeCfg, _ := os.ReadFile(filepath.Join(slotRoot, "boot", "grub", "grub.cfg"))
	svc := NewServiceWithOps(p, ops, nil, nil)
	svc.Mounts.MediumDir = slotRoot
	dl := &Downloaded{Path: isoPath, SHA256: strings.Repeat("cd", 32), Size: isoSize, Tag: "build-13"}
	if _, err := svc.Apply(context.Background(), dl, &Release{Tag: "build-13"}, "", nil); err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("error = %v, want incomplete slot error", err)
	}
	afterCfg, _ := os.ReadFile(filepath.Join(slotRoot, "boot", "grub", "grub.cfg"))
	if string(beforeCfg) != string(afterCfg) {
		t.Error("grub.cfg changed after refused update")
	}
	if len(ops.remounts) != 0 {
		t.Errorf("refused update remounted the disk: %v", ops.remounts)
	}
}

func TestApplySlotRemountFailureStopsUpdate(t *testing.T) {
	isoPath, isoSize := buildTestISO(t, t.TempDir())
	p := paths.New(t.TempDir())
	ops := newFakeOps()
	ops.cmdline = "boot=live oldpc2cloud.slot=a"
	ops.remountErr = errors.New("read-only file system")
	slotRoot := t.TempDir()
	installedSlotFixture(t, p, slotRoot)
	svc := NewServiceWithOps(p, ops, nil, nil)
	svc.Mounts.MediumDir = slotRoot
	dl := &Downloaded{Path: isoPath, Size: isoSize, Tag: "build-13"}
	if _, err := svc.Apply(context.Background(), dl, &Release{Tag: "build-13"}, "", nil); err == nil || !strings.Contains(err.Error(), "writable") {
		t.Fatalf("error = %v, want writable error", err)
	}
	if _, err := os.Stat(SlotDir(slotRoot, SlotB)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("slot b was created although the disk is read-only: %v", err)
	}
}

func TestInstallTargetsSelection(t *testing.T) {
	live := BlockDevice{Name: "sdb", Path: "/dev/sdb", Type: "disk", Size: 32 * GiB, Tran: "usb", Removable: true, Children: []BlockDevice{
		{Name: "sdb1", Path: "/dev/sdb1", Type: "part", Mountpoints: []string{"/run/live/medium"}},
	}}
	internal := func(name string, size uint64) BlockDevice {
		return BlockDevice{Name: name, Path: "/dev/" + name, Type: "disk", Size: size, Tran: "sata"}
	}
	ctx := context.Background()
	p := paths.New(t.TempDir())

	// One internal disk and the live USB stick: the internal disk is chosen.
	ops := newFakeOps()
	ops.disks = []BlockDevice{live, internal("sda", 32*GiB)}
	svc := NewServiceWithOps(p, ops, nil, nil)
	targets, err := svc.InstallTargets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(targets.Candidates) != 1 || targets.Candidates[0].Name != "sda" || targets.Auto == nil || targets.Auto.Name != "sda" {
		t.Errorf("targets = %+v", targets)
	}
	if targets.LiveDisk != "/dev/sdb" {
		t.Errorf("live disk = %q", targets.LiveDisk)
	}

	// Two internal disks: no automatic choice until one already carries
	// OldPC2Cloud.
	ops.disks = []BlockDevice{live, internal("sda", 32*GiB), internal("sdc", 64*GiB)}
	targets, _ = svc.InstallTargets(ctx)
	if len(targets.Candidates) != 2 || targets.Auto != nil {
		t.Fatalf("ambiguous targets = %+v", targets)
	}
	if _, err := svc.Apply(ctx, &Downloaded{Path: "x.iso"}, &Release{Tag: "build-1"}, "", nil); err == nil || !strings.Contains(err.Error(), "more than one") {
		t.Errorf("ambiguous Apply error = %v", err)
	}
	// An explicit disk is accepted.
	if _, err := svc.Apply(ctx, &Downloaded{Path: filepath.Join(t.TempDir(), "missing.iso")}, &Release{Tag: "build-1"}, "/dev/sdc", nil); err == nil || strings.Contains(err.Error(), "more than one") {
		t.Errorf("explicit disk was rejected: %v", err)
	}
	// A disk with an existing installation is listed first (so the chooser
	// preselects it) but is not chosen automatically while other disks
	// exist, because repartitioning it erases its data.
	sdc := internal("sdc", 64*GiB)
	sdc.Children = []BlockDevice{{Name: "sdc3", Type: "part", Label: "oldpc2slot"}}
	ops.disks = []BlockDevice{live, internal("sda", 32*GiB), sdc}
	targets, _ = svc.InstallTargets(ctx)
	if targets.Auto != nil || len(targets.Candidates) != 2 || targets.Candidates[0].Name != "sdc" {
		t.Errorf("disk with OldPC2Cloud not listed first or chosen automatically: %+v", targets)
	}

	// Only the live USB stick: no candidate.
	ops.disks = []BlockDevice{live}
	targets, _ = svc.InstallTargets(ctx)
	if len(targets.Candidates) != 0 || targets.Auto != nil {
		t.Errorf("USB-only targets = %+v", targets)
	}
	if _, err := svc.Apply(ctx, &Downloaded{Path: "x.iso"}, &Release{Tag: "build-1"}, "", nil); err == nil || !strings.Contains(err.Error(), "no suitable internal disk") {
		t.Errorf("no-disk Apply error = %v", err)
	}
}

func TestInstallFreshWritesDiskAndPersistence(t *testing.T) {
	p := paths.New(t.TempDir())
	isoPath, isoSize := buildTestISO(t, t.TempDir())
	ops := newFakeOps()
	liveUSB := BlockDevice{Name: "sdb", Path: "/dev/sdb", Type: "disk", Size: 16 * GiB, Tran: "usb", Removable: true, Children: []BlockDevice{
		{Name: "sdb1", Path: "/dev/sdb1", Type: "part", Mountpoints: []string{"/run/live/medium"}},
	}}
	disk := BlockDevice{Name: "sda", Path: "/dev/sda", Type: "disk", Size: 32 * GiB, Model: "Test Disk", Tran: "sata", LogSec: 512}
	ops.disks = []BlockDevice{liveUSB, disk}
	persist := t.TempDir()
	if err := os.MkdirAll(filepath.Join(persist, "rw"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(persist, "persistence.conf"), []byte("/ union\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ops.persistence = persist

	svc := NewServiceWithOps(p, ops, nil, nil)
	dl := &Downloaded{Path: isoPath, SHA256: strings.Repeat("ef", 32), Size: isoSize, Tag: "build-13"}
	rel := &Release{Tag: "build-13", Name: "V13"}
	prog := &Progress{}
	res, err := svc.Apply(context.Background(), dl, rel, "", prog)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if res.Mode != ApplyModeInstall || res.Slot != SlotA || res.Tag != "build-13" || res.Disk != "/dev/sda" || !res.RebootRequired {
		t.Errorf("result = %+v", res)
	}
	if len(ops.prepared) != 1 || ops.preparedDisk[0] != "/dev/sda" {
		t.Fatalf("prepared = %+v disks=%v", ops.prepared, ops.preparedDisk)
	}
	plan := ops.prepared[0]
	if plan.ESPUUID == "" || plan.SlotUUID == "" || plan.DataUUID == "" || plan.SlotSize != 6*GiB || plan.DataStart != SlotStart+6*GiB {
		t.Errorf("plan = %+v", plan)
	}
	wantFormats := []string{"esp:OLDPC2EFI:/dev/fake-esp", "ext4:oldpc2slot:/dev/fake-slot", "ext4:oldpc2data:/dev/fake-data"}
	if strings.Join(ops.formatted, "|") != strings.Join(wantFormats, "|") {
		t.Errorf("formats = %v, want %v", ops.formatted, wantFormats)
	}
	if len(ops.bootloaders) != 1 {
		t.Fatalf("bootloader calls = %d", len(ops.bootloaders))
	}
	bl := ops.bootloaders[0]
	if bl.Disk != "/dev/sda" || bl.ESPDir == "" || bl.SlotRoot == "" || bl.ESPDir == bl.SlotRoot {
		t.Errorf("bootloader install = %+v", bl)
	}
	if len(ops.copied) != 1 || ops.copied[0][0] != filepath.Join(persist, "rw") {
		t.Errorf("persistence copy = %v", ops.copied)
	}
	if ops.syncs == 0 {
		t.Error("Sync was not called")
	}
	// Inspect the snapshots taken when the partitions were unmounted.
	slotSnap := ops.snapshot[bl.SlotRoot]
	for _, name := range []string{"oldpc2cloud/slots/a/vmlinuz", "oldpc2cloud/slots/a/initrd.img", "oldpc2cloud/slots/a/filesystem.squashfs", "boot/grub/grub.cfg", "boot/grub/grubenv"} {
		if _, ok := slotSnap[name]; !ok {
			t.Errorf("slot partition lacks %s (have %v)", name, keysOf(slotSnap))
		}
	}
	if !strings.Contains(slotSnap["oldpc2cloud/slots/a/slot.json"], `"tag": "build-13"`) {
		t.Errorf("slot.json = %q", slotSnap["oldpc2cloud/slots/a/slot.json"])
	}
	cfg := slotSnap["boot/grub/grub.cfg"]
	for _, want := range []string{"set default=0", `menuentry "OldPC2Cloud build-13 (slot a)" --id oldpc2cloud-a`, "linux /oldpc2cloud/slots/a/vmlinuz", "oldpc2cloud.slot=a"} {
		if !strings.Contains(cfg, want) {
			t.Errorf("fresh grub.cfg lacks %q:\n%s", want, cfg)
		}
	}
	if strings.Contains(cfg, "oldpc2cloud-b") {
		t.Errorf("fresh grub.cfg mentions slot b:\n%s", cfg)
	}
	env, err := ParseGrubEnv([]byte(slotSnap["boot/grub/grubenv"]))
	if err != nil {
		t.Fatalf("parse fresh grubenv: %v", err)
	}
	if env["ok_slot"] != "a" || env["new_slot"] != "" || env["new_booted"] != "" || len(slotSnap["boot/grub/grubenv"]) != 1024 {
		t.Errorf("fresh grubenv = %+v (len %d)", env, len(slotSnap["boot/grub/grubenv"]))
	}
	espSnap := ops.snapshot[bl.ESPDir]
	_ = espSnap
	dataSnap := ops.snapshot[filepath.Join(filepath.Dir(bl.SlotRoot), "data")]
	if dataSnap["persistence.conf"] != "/ union\n" {
		t.Errorf("persistence.conf = %q", dataSnap["persistence.conf"])
	}
	installJSON := dataSnap["rw/etc/oldpc2cloud/install.json"]
	for _, want := range []string{`"disk": "/dev/sda"`, `"disk_model": "Test Disk"`, `"tag": "build-13"`, `"slot_partition_uuid": "` + plan.SlotUUID + `"`} {
		if !strings.Contains(installJSON, want) {
			t.Errorf("install.json lacks %q:\n%s", want, installJSON)
		}
	}
	if _, ok := dataSnap["rw/copied.flag"]; !ok {
		t.Errorf("saved data was not copied: %v", keysOf(dataSnap))
	}
	// The temporary work directory is gone after Apply.
	if _, err := os.Stat(filepath.Dir(bl.SlotRoot)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("work directory still exists after Apply: %v", err)
	}
	// On a live system CommitBoot does nothing.
	ops.cmdline = "boot=live quiet"
	if err := svc.CommitBoot(context.Background()); err != nil {
		t.Errorf("CommitBoot on live system: %v", err)
	}
}

func TestInstallFreshStopsWhenBootloaderFails(t *testing.T) {
	p := paths.New(t.TempDir())
	isoPath, isoSize := buildTestISO(t, t.TempDir())
	ops := newFakeOps()
	ops.disks = []BlockDevice{{Name: "sda", Path: "/dev/sda", Type: "disk", Size: 32 * GiB, Tran: "sata"}}
	ops.bootErr = errors.New("grub-install: error: cannot find EFI directory")
	svc := NewServiceWithOps(p, ops, nil, nil)
	dl := &Downloaded{Path: isoPath, Size: isoSize, Tag: "build-13"}
	if _, err := svc.Apply(context.Background(), dl, &Release{Tag: "build-13"}, "", nil); err == nil || !strings.Contains(err.Error(), "cannot find EFI directory") {
		t.Fatalf("error = %v, want bootloader error", err)
	}
	// Unmounts still ran (deferred cleanup).
	if len(ops.snapshot) != 3 {
		t.Errorf("unmounted partitions = %d, want 3", len(ops.snapshot))
	}
}

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// ---- RealDiskOps command tests ----

func TestRealDiskOpsInstallBootloaderEFIAndBIOS(t *testing.T) {
	runner := &testutil.FakeRunner{}
	ops := NewRealDiskOps(runner)
	fw := t.TempDir()
	ops.FirmwareDir = fw
	if err := os.MkdirAll(filepath.Join(fw, "efi"), 0o755); err != nil {
		t.Fatal(err)
	}
	slotRoot := t.TempDir()
	espDir := t.TempDir()
	err := ops.InstallBootloader(context.Background(), BootloaderInstall{Disk: "/dev/sda", SlotRoot: slotRoot, ESPDir: espDir})
	if err != nil {
		t.Fatalf("InstallBootloader: %v", err)
	}
	calls := runner.CallsNamed("grub-install")
	if len(calls) != 3 {
		t.Fatalf("grub-install calls = %d, want 3: %+v", len(calls), calls)
	}
	if !hasArg(calls[0].Args, "--target=x86_64-efi") || hasArg(calls[0].Args, "--no-nvram") || !hasArg(calls[0].Args, "--bootloader-id=oldpc2cloud") || !hasArg(calls[0].Args, "--efi-directory="+espDir) || !hasArg(calls[0].Args, "--boot-directory="+filepath.Join(slotRoot, "boot")) {
		t.Errorf("EFI install args = %v", calls[0].Args)
	}
	if !hasArg(calls[1].Args, "--removable") || !hasArg(calls[1].Args, "--no-nvram") || !hasArg(calls[1].Args, "--target=x86_64-efi") {
		t.Errorf("removable install args = %v", calls[1].Args)
	}
	if !hasArg(calls[2].Args, "--target=i386-pc") || calls[2].Args[len(calls[2].Args)-1] != "/dev/sda" || !hasArg(calls[2].Args, "--boot-directory="+filepath.Join(slotRoot, "boot")) {
		t.Errorf("BIOS install args = %v", calls[2].Args)
	}
	for _, c := range calls {
		if !hasArgPrefix(c.Args, "--modules=") {
			t.Errorf("grub-install without --modules: %v", c.Args)
		}
	}
}

func TestRealDiskOpsBootloaderWithoutEFIFirmwareAndNVRAMFallback(t *testing.T) {
	// No /sys/firmware/efi: the first EFI call must already skip NVRAM.
	runner := &testutil.FakeRunner{}
	ops := NewRealDiskOps(runner)
	ops.FirmwareDir = t.TempDir()
	if err := ops.InstallBootloader(context.Background(), BootloaderInstall{Disk: "/dev/sda", SlotRoot: t.TempDir(), ESPDir: t.TempDir()}); err != nil {
		t.Fatalf("InstallBootloader: %v", err)
	}
	calls := runner.CallsNamed("grub-install")
	if !hasArg(calls[0].Args, "--no-nvram") {
		t.Errorf("first EFI call without firmware must use --no-nvram: %v", calls[0].Args)
	}

	// EFI firmware present but efibootmgr fails: retry with --no-nvram and
	// still succeed.
	runner2 := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if name == "grub-install" && hasArg(args, "--target=x86_64-efi") && !hasArg(args, "--removable") && !hasArg(args, "--no-nvram") {
			return "", errors.New("efibootmgr: failed to register boot entry")
		}
		return "", nil
	}}
	ops2 := NewRealDiskOps(runner2)
	fw := t.TempDir()
	ops2.FirmwareDir = fw
	if err := os.MkdirAll(filepath.Join(fw, "efi"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ops2.InstallBootloader(context.Background(), BootloaderInstall{Disk: "/dev/sda", SlotRoot: t.TempDir(), ESPDir: t.TempDir()}); err != nil {
		t.Fatalf("InstallBootloader with NVRAM fallback: %v", err)
	}
	efiCalls := 0
	for _, c := range runner2.CallsNamed("grub-install") {
		if hasArg(c.Args, "--target=x86_64-efi") && !hasArg(c.Args, "--removable") {
			efiCalls++
		}
	}
	if efiCalls != 2 {
		t.Errorf("EFI install attempts = %d, want 2 (initial + --no-nvram retry)", efiCalls)
	}
}

func TestRealDiskOpsFormatFallbackAndPersistenceSource(t *testing.T) {
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if name == "mkfs.ext4" && hasArg(args, "-O") {
			return "", errors.New("mkfs.ext4: Unknown extended option")
		}
		return "", nil
	}}
	ops := NewRealDiskOps(runner)
	if err := ops.FormatExt4(context.Background(), "/dev/fake-slot", "oldpc2slot"); err != nil {
		t.Fatalf("FormatExt4: %v", err)
	}
	calls := runner.CallsNamed("mkfs.ext4")
	if len(calls) != 2 {
		t.Fatalf("mkfs.ext4 calls = %d, want 2", len(calls))
	}
	if !hasArg(calls[1].Args, "-L") || calls[1].Args[len(calls[1].Args)-1] != "/dev/fake-slot" || hasArg(calls[1].Args, "-O") {
		t.Errorf("fallback mkfs.ext4 args = %v", calls[1].Args)
	}
	if err := ops.FormatESP(context.Background(), "/dev/fake-esp", "OLDPC2EFI"); err != nil {
		t.Fatalf("FormatESP: %v", err)
	}
	if got := runner.CallsNamed("mkfs.vfat"); len(got) != 1 || !hasArg(got[0].Args, "-F") || !hasArg(got[0].Args, "32") {
		t.Errorf("mkfs.vfat calls = %+v", got)
	}

	// PersistenceSource picks the directory that carries persistence.conf
	// and rw/; the device name is arbitrary.
	base := t.TempDir()
	ops.PersistenceBaseDir = base
	if src, err := ops.PersistenceSource(context.Background()); err != nil || src != "" {
		t.Errorf("empty persistence = %q, %v", src, err)
	}
	if err := os.MkdirAll(filepath.Join(base, "sdb1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "sdb1", "persistence.conf"), []byte("/ union\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "sdb1", "rw"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "sdb2"), 0o755); err != nil {
		t.Fatal(err)
	}
	src, err := ops.PersistenceSource(context.Background())
	if err != nil || src != filepath.Join(base, "sdb1") {
		t.Errorf("PersistenceSource = %q, %v", src, err)
	}
}

func TestRealDiskOpsCopyTree(t *testing.T) {
	src := t.TempDir()
	dst := filepath.Join(t.TempDir(), "copy")
	if err := os.MkdirAll(filepath.Join(src, "etc", "oldpc2cloud"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "etc", "oldpc2cloud", "settings.json"), []byte(`{"config_version":3}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "home.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(src, "var", "lib", "oldpc2cloud", "updates"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "var", "lib", "oldpc2cloud", "updates", "oldpc2cloud-build-13.iso"), []byte("iso"), 0o644); err != nil {
		t.Fatal(err)
	}
	ops := NewRealDiskOps(&testutil.FakeRunner{})
	var lastDone, lastTotal int64
	err := ops.CopyTree(context.Background(), src, dst, func(done, total int64) { lastDone, lastTotal = done, total })
	if err != nil {
		t.Fatalf("CopyTree: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "etc", "oldpc2cloud", "settings.json"))
	if err != nil || string(got) != `{"config_version":3}` {
		t.Errorf("copied settings = %q, %v", got, err)
	}
	got, err = os.ReadFile(filepath.Join(dst, "home.txt"))
	if err != nil || string(got) != "hello" {
		t.Errorf("copied home.txt = %q, %v", got, err)
	}
	if lastDone == 0 || lastDone != lastTotal {
		t.Errorf("copy progress done=%d total=%d", lastDone, lastTotal)
	}
	// Downloaded update images are about 1 GiB and must not be copied into
	// the installed system.
	if _, err := os.Stat(filepath.Join(dst, "var", "lib", "oldpc2cloud", "updates")); !os.IsNotExist(err) {
		t.Errorf("downloaded update images were copied (stat err=%v)", err)
	}
}

func TestRealDiskOpsListDisks(t *testing.T) {
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if name != "lsblk" {
			return "", errors.New("unexpected command " + name)
		}
		return `{"blockdevices":[{"name":"sda","path":"/dev/sda","type":"disk","size":256060514304,"tran":"sata","children":[{"name":"sda3","type":"part","label":"oldpc2slot"}]}]}`, nil
	}}
	ops := NewRealDiskOps(runner)
	disks, err := ops.ListDisks(context.Background())
	if err != nil || len(disks) != 1 || disks[0].Name != "sda" || !disks[0].HasPartitionLabel("oldpc2slot") {
		t.Errorf("ListDisks = %+v, %v", disks, err)
	}
	call := runner.CallsNamed("lsblk")[0]
	if !hasArg(call.Args, "-J") || !hasArg(call.Args, "-b") {
		t.Errorf("lsblk args = %v", call.Args)
	}
}

func hasArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

func hasArgPrefix(args []string, prefix string) bool {
	for _, a := range args {
		if strings.HasPrefix(a, prefix) {
			return true
		}
	}
	return false
}
