package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"oldpc2cloud/internal/fileutil"
	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/sysrun"
)

// Runtime describes the running system as seen by the updater.
type Runtime struct {
	// Tag is the release tag of the running image (from release.json).
	Tag string `json:"tag"`
	// Slot is "a" or "b" when OldPC2Cloud runs from an internal disk, and ""
	// when it runs from the live USB stick.
	Slot string `json:"slot"`
	// Installed is true when the system boots from the internal disk.
	Installed bool `json:"installed"`
}

// Mounts are the live-boot mount points the updater works with.
type Mounts struct {
	// MediumDir is the read-only mount of the live medium. In an installed
	// system this is the slot partition that holds /oldpc2cloud and /boot.
	MediumDir string
	// PersistenceBaseDir is where live-boot mounts persistence media.
	PersistenceBaseDir string
}

// DefaultMounts returns the live-boot mount points of a running system.
func DefaultMounts() Mounts {
	return Mounts{MediumDir: "/run/live/medium", PersistenceBaseDir: "/run/live/persistence"}
}

// Apply modes.
const (
	ApplyModeSlot    = "slot"
	ApplyModeInstall = "install"
)

// ApplyResult describes a finished installation or slot update.
type ApplyResult struct {
	Mode           string `json:"mode"`
	Slot           string `json:"slot,omitempty"`
	Tag            string `json:"tag"`
	Disk           string `json:"disk,omitempty"`
	RebootRequired bool   `json:"reboot_required"`
}

// InstallTargets lists the internal disks that can receive a first
// installation. Auto is set when exactly one disk is eligible. A disk that
// already carries an OldPC2Cloud installation is listed first in Candidates
// so the disk chooser preselects it, but it is never repartitioned without
// confirmation.
type InstallTargets struct {
	Candidates []BlockDevice
	Auto       *BlockDevice
	LiveDisk   string
}

// Service coordinates release checks, downloads and applying an update.
type Service struct {
	Paths  paths.Paths
	Runner sysrun.Runner
	Ops    DiskOps
	Client *http.Client
	Logger *slog.Logger
	Mounts Mounts
	Now    func() time.Time
}

// NewService creates the production updater service.
func NewService(p paths.Paths, runner sysrun.Runner, logger *slog.Logger) *Service {
	if runner == nil {
		runner = sysrun.ExecRunner{}
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Service{
		Paths:  p,
		Runner: runner,
		Ops:    NewRealDiskOps(runner),
		Logger: logger,
		Mounts: DefaultMounts(),
		Now:    time.Now,
	}
}

// NewServiceWithOps creates a service with custom disk operations and HTTP
// client. It is used by tests and previews.
func NewServiceWithOps(p paths.Paths, ops DiskOps, client *http.Client, logger *slog.Logger) *Service {
	svc := NewService(p, nil, logger)
	svc.Ops = ops
	svc.Client = client
	return svc
}

// HTTPClient returns the HTTP client for GitHub and the ISO download. The
// download of about 1 GiB has no client timeout; callers use contexts.
func (s *Service) HTTPClient() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return &http.Client{}
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Runtime reads the boot state of the running system.
func (s *Service) Runtime(ctx context.Context) Runtime {
	rt := Runtime{Tag: "dev"}
	cmdline, _ := s.Ops.Cmdline(ctx)
	slot := strings.ToLower(strings.TrimSpace(CmdlineParam(cmdline, "oldpc2cloud.slot")))
	if slot == SlotA || slot == SlotB {
		rt.Slot = slot
		rt.Installed = true
	}
	if info, err := ReadReleaseInfo(s.Paths.ReleaseFile()); err == nil {
		if tag := strings.TrimSpace(info.Tag); tag != "" {
			rt.Tag = tag
		}
	}
	return rt
}

// ReadReleaseInfo reads the build information staged in the image. A missing
// file is an error; callers fall back to "dev".
func ReadReleaseInfo(path string) (ReleaseInfo, error) {
	var info ReleaseInfo
	data, err := os.ReadFile(path)
	if err != nil {
		return info, err
	}
	if err := json.Unmarshal(data, &info); err != nil {
		return ReleaseInfo{}, fmt.Errorf("parse %s: %w", path, err)
	}
	return info, nil
}

// ReadSlotMeta reads slot.json from a slot directory.
func ReadSlotMeta(dir string) (SlotMeta, bool) {
	var meta SlotMeta
	data, err := os.ReadFile(filepath.Join(dir, slotMetaName))
	if err != nil {
		return SlotMeta{}, false
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return SlotMeta{}, false
	}
	return meta, true
}

func slotHasFiles(dir string) bool {
	for _, name := range []string{slotKernelName, slotInitrdName, slotSquashName} {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
			return false
		}
	}
	return true
}

// ReadInstallInfo reads the installation record; a missing file yields a zero
// value.
func ReadInstallInfo(path string) (InstallInfo, error) {
	var info InstallInfo
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return info, nil
		}
		return info, err
	}
	if err := json.Unmarshal(data, &info); err != nil {
		return InstallInfo{}, fmt.Errorf("parse %s: %w", path, err)
	}
	return info, nil
}

func writeJSONFile(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.WriteFile(path, append(data, '\n'), 0o644)
}

// InstallTargets lists the internal disks that can be used for the first
// installation.
func (s *Service) InstallTargets(ctx context.Context) (InstallTargets, error) {
	disks, err := s.Ops.ListDisks(ctx)
	if err != nil {
		return InstallTargets{}, err
	}
	var out InstallTargets
	for _, d := range disks {
		if d.HostsLiveMedium() {
			if d.Type == "disk" {
				out.LiveDisk = d.Path
			}
			continue
		}
		if !EligibleDisk(d) {
			continue
		}
		out.Candidates = append(out.Candidates, d)
	}
	for i := range out.Candidates {
		d := out.Candidates[i]
		if d.HasPartitionLabel(SlotPartitionLabel) || d.HasPartitionLabel(DataPartitionLabel) {
			out.Candidates[0], out.Candidates[i] = out.Candidates[i], out.Candidates[0]
			break
		}
	}
	if len(out.Candidates) == 1 {
		d := out.Candidates[0]
		out.Auto = &d
	}
	return out, nil
}

// Apply installs the downloaded ISO: on a live USB system it partitions the
// internal disk and installs OldPC2Cloud in slot A; on an installed system it
// writes the update into the inactive slot and makes it the next boot target.
// diskPath selects the target disk for the first installation; "" lets the
// service choose when the target is unambiguous.
func (s *Service) Apply(ctx context.Context, dl *Downloaded, rel *Release, diskPath string, progress *Progress) (*ApplyResult, error) {
	if dl == nil || strings.TrimSpace(dl.Path) == "" {
		return nil, errors.New("no ISO image has been downloaded")
	}
	if rel == nil {
		return nil, errors.New("release information is missing")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rt := s.Runtime(ctx)
	if rt.Installed {
		return s.applySlot(ctx, dl, rel, rt, progress)
	}
	targets, err := s.InstallTargets(ctx)
	if err != nil {
		return nil, fmt.Errorf("find internal disks: %w", err)
	}
	diskPath = strings.TrimSpace(diskPath)
	var target *BlockDevice
	if diskPath != "" {
		for i := range targets.Candidates {
			d := targets.Candidates[i]
			if d.Path == diskPath || d.Name == diskPath {
				target = &targets.Candidates[i]
				break
			}
		}
		if target == nil {
			return nil, fmt.Errorf("%s is not a usable internal disk", diskPath)
		}
	} else if targets.Auto != nil {
		target = targets.Auto
	} else if len(targets.Candidates) == 0 {
		return nil, errors.New("no suitable internal disk was found; OldPC2Cloud needs an internal disk with at least 16 GiB")
	} else {
		return nil, errors.New("more than one internal disk was found; choose the target disk")
	}
	return s.installFresh(ctx, dl, rel, *target, progress)
}

// applySlot writes the ISO into the inactive slot of an installed system.
func (s *Service) applySlot(ctx context.Context, dl *Downloaded, rel *Release, rt Runtime, progress *Progress) (*ApplyResult, error) {
	slotRoot := strings.TrimSpace(s.Mounts.MediumDir)
	if slotRoot == "" {
		return nil, errors.New("the system partition mount point is unknown")
	}
	cur := rt.Slot
	next := OtherSlot(cur)
	curDir := SlotDir(slotRoot, cur)
	if !slotHasFiles(curDir) {
		return nil, fmt.Errorf("the running slot %s is incomplete in %s; refusing to update without a fallback", strings.ToUpper(cur), curDir)
	}
	progress.SetPhase(PhasePrepare)
	if err := s.Ops.RemountRW(ctx, slotRoot); err != nil {
		return nil, fmt.Errorf("make the system partition writable: %w", err)
	}
	probe, err := os.CreateTemp(slotRoot, ".oldpc2cloud-write-test-*")
	if err != nil {
		return nil, fmt.Errorf("the system partition is not writable: %w", err)
	}
	_ = probe.Close()
	_ = os.Remove(probe.Name())

	meta, err := s.extractSlot(ctx, slotRoot, next, dl, rel, progress)
	if err != nil {
		return nil, err
	}
	curMeta, ok := ReadSlotMeta(curDir)
	if !ok {
		curMeta = SlotMeta{Tag: rt.Tag}
	}

	// Record the installation. install.json lives in /etc/oldpc2cloud, which
	// is backed by the persistence partition of the installed system.
	now := s.now().UTC().Format(time.RFC3339)
	info, _ := ReadInstallInfo(s.Paths.InstallFile())
	info.Version = 1
	if info.InstalledAt == "" {
		info.InstalledAt = now
	}
	info.UpdatedAt = now
	if next == SlotA {
		m := meta
		info.SlotA = &m
	} else {
		m := meta
		info.SlotB = &m
	}
	// Keep the running slot in the record as well, even when install.json
	// was missing (for example after a reset of the persistence partition).
	if cur == SlotA && info.SlotA == nil {
		m := curMeta
		info.SlotA = &m
	}
	if cur == SlotB && info.SlotB == nil {
		m := curMeta
		info.SlotB = &m
	}
	if err := writeJSONFile(s.Paths.InstallFile(), info); err != nil {
		return nil, fmt.Errorf("save installation record: %w", err)
	}

	// Mark the new slot as pending. If it does not reach the app (which
	// confirms it through CommitBoot), GRUB falls back to the current slot
	// on the next boot.
	grubDir := filepath.Join(slotRoot, "boot", "grub")
	newSlot, empty, okSlot := next, "", cur
	if err := UpdateGrubEnv(filepath.Join(grubDir, "grubenv"), map[string]*string{
		"new_slot":   &newSlot,
		"new_booted": &empty,
		"ok_slot":    &okSlot,
	}); err != nil {
		return nil, fmt.Errorf("update GRUB environment: %w", err)
	}
	cfg := RenderGrubConfig(map[string]SlotMeta{cur: curMeta, next: meta}, next)
	progress.SetPhase(PhaseApply)
	if err := fileutil.WriteFile(filepath.Join(grubDir, "grub.cfg"), []byte(cfg), 0o644); err != nil {
		return nil, fmt.Errorf("write GRUB configuration: %w", err)
	}
	progress.SetPhase(PhaseSync)
	if err := s.Ops.Sync(ctx); err != nil {
		return nil, fmt.Errorf("sync disks: %w", err)
	}
	return &ApplyResult{Mode: ApplyModeSlot, Slot: next, Tag: rel.Tag, RebootRequired: true}, nil
}

// installFresh partitions the internal disk and installs OldPC2Cloud in slot
// A. Existing settings and data of a live persistence partition are copied to
// the new data partition.
func (s *Service) installFresh(ctx context.Context, dl *Downloaded, rel *Release, disk BlockDevice, progress *Progress) (*ApplyResult, error) {
	isoInfo, err := os.Stat(dl.Path)
	if err != nil {
		return nil, fmt.Errorf("open ISO image: %w", err)
	}
	progress.SetPhase(PhasePrepare)
	plan, err := PlanDisk(disk.Size, disk.SectorSize(), isoInfo.Size())
	if err != nil {
		return nil, err
	}
	plan, err = plan.WithUUIDs()
	if err != nil {
		return nil, err
	}
	diskPath := disk.Path
	if diskPath == "" {
		diskPath = "/dev/" + disk.Name
	}

	progress.SetPhase(PhasePartition)
	devs, err := s.Ops.PrepareDisk(ctx, diskPath, plan)
	if err != nil {
		return nil, err
	}
	progress.SetPhase(PhaseFormat)
	if err := s.Ops.FormatESP(ctx, devs.ESP, EFIPartitionLabel); err != nil {
		return nil, err
	}
	if err := s.Ops.FormatExt4(ctx, devs.Slot, SlotPartitionLabel); err != nil {
		return nil, err
	}
	if err := s.Ops.FormatExt4(ctx, devs.Data, DataPartitionLabel); err != nil {
		return nil, err
	}

	work, err := os.MkdirTemp("", "oldpc2cloud-install-")
	if err != nil {
		return nil, fmt.Errorf("create work directory: %w", err)
	}
	defer os.RemoveAll(work)
	espDir := filepath.Join(work, "esp")
	slotRoot := filepath.Join(work, "slot")
	dataRoot := filepath.Join(work, "data")

	progress.SetPhase(PhaseMount)
	var mounted []string
	defer func() {
		for i := len(mounted) - 1; i >= 0; i-- {
			if uerr := s.Ops.Unmount(context.Background(), mounted[i]); uerr != nil {
				s.Logger.Warn("unmount failed", "dir", mounted[i], "error", uerr.Error())
			}
		}
	}()
	for _, m := range []struct{ dev, dir, fstype string }{
		{devs.ESP, espDir, "vfat"},
		{devs.Slot, slotRoot, "ext4"},
		{devs.Data, dataRoot, "ext4"},
	} {
		if err := s.Ops.Mount(ctx, m.dev, m.dir, m.fstype); err != nil {
			return nil, err
		}
		mounted = append(mounted, m.dir)
	}

	meta, err := s.extractSlot(ctx, slotRoot, SlotA, dl, rel, progress)
	if err != nil {
		return nil, err
	}

	// Persistence partition: /etc, /home and all other changes live in rw/.
	if err := os.WriteFile(filepath.Join(dataRoot, "persistence.conf"), []byte(persistenceConf), 0o644); err != nil {
		return nil, fmt.Errorf("write persistence.conf: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(dataRoot, "work"), 0o755); err != nil {
		return nil, fmt.Errorf("create persistence work directory: %w", err)
	}
	rwDir := filepath.Join(dataRoot, "rw")
	if err := os.MkdirAll(rwDir, 0o755); err != nil {
		return nil, fmt.Errorf("create persistence directory: %w", err)
	}
	src, err := s.Ops.PersistenceSource(ctx)
	if err != nil {
		s.Logger.Warn("could not look for live persistence", "error", err.Error())
	}
	if src != "" {
		progress.SetPhase(PhaseCopy)
		rwSrc := filepath.Join(src, "rw")
		if fi, statErr := os.Stat(rwSrc); statErr == nil && fi.IsDir() {
			if err := s.Ops.CopyTree(ctx, rwSrc, rwDir, func(done, total int64) { progress.Set(done, total) }); err != nil {
				return nil, fmt.Errorf("copy saved settings and data: %w", err)
			}
		}
	}

	now := s.now().UTC().Format(time.RFC3339)
	info := InstallInfo{
		Version:           1,
		Disk:              diskPath,
		DiskModel:         strings.TrimSpace(disk.Model),
		DiskSize:          disk.Size,
		ESPPartitionUUID:  plan.ESPUUID,
		SlotPartitionUUID: plan.SlotUUID,
		DataPartitionUUID: plan.DataUUID,
		SlotA:             &meta,
		InstalledAt:       now,
	}
	// The installed system mounts this partition as live persistence whose
	// upper layer is rw/, so the installation record must live in rw/etc.
	if err := writeJSONFile(filepath.Join(rwDir, "etc", "oldpc2cloud", "install.json"), info); err != nil {
		return nil, fmt.Errorf("save installation record: %w", err)
	}

	// Boot configuration and boot loader.
	if err := os.MkdirAll(filepath.Join(slotRoot, "boot", "grub"), 0o755); err != nil {
		return nil, fmt.Errorf("create boot directory: %w", err)
	}
	progress.SetPhase(PhaseBootloader)
	if err := s.Ops.InstallBootloader(ctx, BootloaderInstall{Disk: diskPath, SlotRoot: slotRoot, ESPDir: espDir}); err != nil {
		return nil, err
	}
	if err := s.writeFreshBootConfig(slotRoot, meta); err != nil {
		return nil, err
	}
	progress.SetPhase(PhaseSync)
	if err := s.Ops.Sync(ctx); err != nil {
		return nil, fmt.Errorf("sync disks: %w", err)
	}
	return &ApplyResult{Mode: ApplyModeInstall, Slot: SlotA, Tag: rel.Tag, Disk: diskPath, RebootRequired: true}, nil
}

// writeFreshBootConfig writes grub.cfg and grubenv for a new single-slot
// installation.
func (s *Service) writeFreshBootConfig(slotRoot string, meta SlotMeta) error {
	grubDir := filepath.Join(slotRoot, "boot", "grub")
	okSlot, empty := SlotA, ""
	if err := UpdateGrubEnv(filepath.Join(grubDir, "grubenv"), map[string]*string{
		"ok_slot":    &okSlot,
		"new_slot":   &empty,
		"new_booted": &empty,
	}); err != nil {
		return fmt.Errorf("write GRUB environment: %w", err)
	}
	cfg := RenderGrubConfig(map[string]SlotMeta{SlotA: meta}, "")
	if err := fileutil.WriteFile(filepath.Join(grubDir, "grub.cfg"), []byte(cfg), 0o644); err != nil {
		return fmt.Errorf("write GRUB configuration: %w", err)
	}
	return nil
}

// CommitBoot confirms a freshly booted slot: once the app runs in the new
// slot the pending marker is cleared and the slot becomes the permanent
// default. Without this call (for example when the new kernel never reaches
// the app) GRUB falls back to the previous slot.
func (s *Service) CommitBoot(ctx context.Context) error {
	rt := s.Runtime(ctx)
	if !rt.Installed {
		return nil
	}
	slotRoot := strings.TrimSpace(s.Mounts.MediumDir)
	if slotRoot == "" {
		return nil
	}
	envPath := filepath.Join(slotRoot, "boot", "grub", "grubenv")
	data, err := os.ReadFile(envPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read GRUB environment: %w", err)
	}
	env, err := ParseGrubEnv(data)
	if err != nil {
		return fmt.Errorf("parse GRUB environment: %w", err)
	}
	if env["new_slot"] == "" && env["new_booted"] == "" && env["ok_slot"] == rt.Slot {
		return nil
	}
	if err := s.Ops.RemountRW(ctx, slotRoot); err != nil {
		return fmt.Errorf("make the system partition writable: %w", err)
	}
	empty := ""
	okSlot := rt.Slot
	if err := UpdateGrubEnv(envPath, map[string]*string{
		"new_slot":   &empty,
		"new_booted": &empty,
		"ok_slot":    &okSlot,
	}); err != nil {
		return err
	}
	_ = s.Ops.Sync(ctx)
	return nil
}

// extractSlot unpacks the ISO into <slotRoot>/oldpc2cloud/slots/<slot>.
func (s *Service) extractSlot(ctx context.Context, slotRoot, slot string, dl *Downloaded, rel *Release, progress *Progress) (SlotMeta, error) {
	dir := SlotDir(slotRoot, slot)
	if err := os.RemoveAll(dir); err != nil {
		return SlotMeta{}, fmt.Errorf("clear slot %s: %w", strings.ToUpper(slot), err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return SlotMeta{}, fmt.Errorf("create slot %s: %w", strings.ToUpper(slot), err)
	}
	progress.SetPhase(PhaseExtract)
	contents, err := ExtractISO(ctx, dl.Path, dir, progress)
	if err != nil {
		return SlotMeta{}, err
	}
	tag := strings.TrimSpace(rel.Tag)
	if tag == "" {
		tag = strings.TrimSpace(dl.Tag)
	}
	if tag == "" {
		tag = "installed"
	}
	meta := SlotMeta{
		Tag:       tag,
		Name:      rel.Name,
		SHA256:    dl.SHA256,
		Size:      dl.Size,
		Kernel:    contents.Kernel.Size,
		Initrd:    contents.Initrd.Size,
		SquashFS:  contents.SquashFS.Size,
		AppliedAt: s.now().UTC().Format(time.RFC3339),
	}
	if err := writeJSONFile(filepath.Join(dir, slotMetaName), meta); err != nil {
		return SlotMeta{}, fmt.Errorf("write slot metadata: %w", err)
	}
	return meta, nil
}
