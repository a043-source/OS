package updater

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"oldpc2cloud/internal/sysrun"
)

// Disk layout constants. The first installation creates a GPT with a 1 MiB
// BIOS boot partition, a 512 MiB EFI system partition, an ext4 slot partition
// (both A/B system slots) and an ext4 data partition (live-boot persistence)
// that uses the rest of the disk.
const (
	MiB = uint64(1) << 20
	GiB = uint64(1) << 30

	MinDiskBytes  = 16 * GiB
	MinDataBytes  = 4 * GiB
	BiosBootStart = 1 * MiB
	BiosBootBytes = 1 * MiB
	ESPStart      = 2 * MiB
	ESPBytes      = 512 * MiB
	SlotStart     = ESPStart + ESPBytes
)

// GPT partition type GUIDs.
const (
	gptTypeBiosBoot = "21686148-6449-6E6F-744E-656564454649"
	gptTypeESP      = "C12A7328-F81F-11D2-BA4B-00A0C93EC93B"
	gptTypeLinuxFS  = "0FC63DAF-8483-4772-8E79-3D69D8477DE4"
)

// BlockDevice is one disk or partition as reported by lsblk.
type BlockDevice struct {
	Name        string        `json:"name"`
	Path        string        `json:"path"`
	Type        string        `json:"type"`
	Size        uint64        `json:"size"`
	Model       string        `json:"model"`
	Removable   bool          `json:"rm"`
	Tran        string        `json:"tran"`
	Label       string        `json:"label"`
	FSType      string        `json:"fstype"`
	Mountpoints []string      `json:"mountpoints"`
	LogSec      uint64        `json:"log-sec"`
	Children    []BlockDevice `json:"children"`
}

// SectorSize returns the logical sector size of the disk.
func (d BlockDevice) SectorSize() uint64 {
	switch d.LogSec {
	case 512, 1024, 2048, 4096:
		return d.LogSec
	}
	return 512
}

// HasPartitionLabel reports whether a direct child partition carries label.
func (d BlockDevice) HasPartitionLabel(label string) bool {
	for _, c := range d.Children {
		if strings.EqualFold(strings.TrimSpace(c.Label), label) {
			return true
		}
	}
	return false
}

// HostsLiveMedium reports whether the disk or one of its partitions is
// mounted below /run/live (the running live system).
func (d BlockDevice) HostsLiveMedium() bool {
	if d.hasLiveMount() {
		return true
	}
	for _, c := range d.Children {
		if c.hasLiveMount() {
			return true
		}
	}
	return false
}

func (d BlockDevice) hasLiveMount() bool {
	for _, mp := range d.Mountpoints {
		if strings.HasPrefix(strings.TrimSpace(mp), "/run/live") {
			return true
		}
	}
	return false
}

// EligibleDisk reports whether d can be used as the OldPC2Cloud system disk.
func EligibleDisk(d BlockDevice) bool {
	if d.Type != "disk" || d.Size < MinDiskBytes || d.Removable {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(d.Tran), "usb") {
		return false
	}
	for _, prefix := range []string{"loop", "ram", "zram", "sr", "fd", "dm-", "md", "nbd", "rbd"} {
		if strings.HasPrefix(d.Name, prefix) {
			return false
		}
	}
	return true
}

// ParseLsblk parses the JSON output of lsblk -J -b.
func ParseLsblk(data []byte) ([]BlockDevice, error) {
	var out struct {
		Blockdevices []BlockDevice `json:"blockdevices"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("parse lsblk output: %w", err)
	}
	return out.Blockdevices, nil
}

// PartitionPlan describes the GPT layout in bytes. All values are aligned to
// MiB, which is also a multiple of common sector sizes.
type PartitionPlan struct {
	SectorSize uint64
	BiosStart  uint64
	BiosSize   uint64
	ESPStart   uint64
	ESPSize    uint64
	SlotStart  uint64
	SlotSize   uint64
	DataStart  uint64
	BiosUUID   string
	ESPUUID    string
	SlotUUID   string
	DataUUID   string
}

func roundDown(v, align uint64) uint64 { return v - v%align }
func roundUp(v, align uint64) uint64   { return ((v + align - 1) / align) * align }

// PlanDisk computes the partition layout for a disk. isoBytes is the size of
// the ISO image, which is unpacked into both slots over time.
func PlanDisk(diskBytes, sectorSize uint64, isoBytes int64) (PartitionPlan, error) {
	switch sectorSize {
	case 512, 1024, 2048, 4096:
	default:
		sectorSize = 512
	}
	if diskBytes < MinDiskBytes {
		return PartitionPlan{}, fmt.Errorf("the disk is too small (%s). OldPC2Cloud needs an internal disk with at least %s", formatSize(diskBytes), formatSize(MinDiskBytes))
	}
	var iso uint64
	if isoBytes > 0 {
		iso = uint64(isoBytes)
	}
	// Both slots together hold two copies of the ISO contents during an
	// update, plus headroom for larger images.
	minSlot := 2*iso + 512*MiB
	wantSlot := roundUp(2*iso+1*GiB, GiB)
	if wantSlot < 6*GiB {
		wantSlot = 6 * GiB
	}
	if diskBytes >= 48*GiB && wantSlot < 8*GiB {
		wantSlot = 8 * GiB
	}
	available := diskBytes - SlotStart - MinDataBytes
	if available < minSlot || available < 4*GiB {
		return PartitionPlan{}, fmt.Errorf("the disk is too small for the update (%s free for the system slots, at least %s needed)", formatSize(available), formatSize(minSlot+MinDataBytes))
	}
	slotSize := wantSlot
	if slotSize > available {
		slotSize = roundDown(available, GiB)
		if slotSize < minSlot {
			slotSize = roundUp(minSlot, MiB)
		}
	}
	if slotSize < minSlot {
		return PartitionPlan{}, errors.New("the disk is too small for the system slots")
	}
	plan := PartitionPlan{
		SectorSize: sectorSize,
		BiosStart:  BiosBootStart,
		BiosSize:   BiosBootBytes,
		ESPStart:   ESPStart,
		ESPSize:    ESPBytes,
		SlotStart:  SlotStart,
		SlotSize:   slotSize,
		DataStart:  SlotStart + slotSize,
	}
	return plan, nil
}

// Script renders the sfdisk script for the plan.
func (p PartitionPlan) Script() string {
	sectors := func(bytes uint64) uint64 { return bytes / p.SectorSize }
	var b strings.Builder
	b.WriteString("label: gpt\n")
	b.WriteString("unit: sectors\n\n")
	fmt.Fprintf(&b, "start=%d, size=%d, type=%s, name=\"oldpc2cloud-bios\", uuid=%s\n", sectors(p.BiosStart), sectors(p.BiosSize), gptTypeBiosBoot, p.BiosUUID)
	fmt.Fprintf(&b, "start=%d, size=%d, type=%s, name=\"oldpc2cloud-efi\", uuid=%s\n", sectors(p.ESPStart), sectors(p.ESPSize), gptTypeESP, p.ESPUUID)
	fmt.Fprintf(&b, "start=%d, size=%d, type=%s, name=\"oldpc2cloud-slot\", uuid=%s\n", sectors(p.SlotStart), sectors(p.SlotSize), gptTypeLinuxFS, p.SlotUUID)
	fmt.Fprintf(&b, "start=%d, type=%s, name=\"oldpc2cloud-data\", uuid=%s\n", sectors(p.DataStart), gptTypeLinuxFS, p.DataUUID)
	return b.String()
}

// WithUUIDs fills the partition UUIDs of the plan with random UUIDs.
func (p PartitionPlan) WithUUIDs() (PartitionPlan, error) {
	for _, dst := range []*string{&p.BiosUUID, &p.ESPUUID, &p.SlotUUID, &p.DataUUID} {
		id, err := newUUID()
		if err != nil {
			return p, fmt.Errorf("generate partition UUID: %w", err)
		}
		*dst = id
	}
	return p, nil
}

func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// PartitionDevices are the device nodes of a prepared disk.
type PartitionDevices struct {
	ESP  string
	Slot string
	Data string
}

// BootloaderInstall describes where GRUB must be installed.
type BootloaderInstall struct {
	// Disk is the whole disk that receives the BIOS boot loader (boot.img
	// and core.img).
	Disk string
	// SlotRoot is the mounted slot partition (contains the /boot directory
	// of the installed system).
	SlotRoot string
	// ESPDir is the mounted EFI system partition.
	ESPDir string
}

// DiskOps runs the privileged disk operations. Tests replace it with a fake.
type DiskOps interface {
	ListDisks(ctx context.Context) ([]BlockDevice, error)
	Cmdline(ctx context.Context) (string, error)
	PrepareDisk(ctx context.Context, disk string, plan PartitionPlan) (PartitionDevices, error)
	FormatESP(ctx context.Context, dev, label string) error
	FormatExt4(ctx context.Context, dev, label string) error
	Mount(ctx context.Context, dev, dir, fstype string) error
	Unmount(ctx context.Context, dir string) error
	RemountRW(ctx context.Context, dir string) error
	InstallBootloader(ctx context.Context, in BootloaderInstall) error
	Sync(ctx context.Context) error
	CopyTree(ctx context.Context, src, dst string, progress func(done, total int64)) error
	PersistenceSource(ctx context.Context) (string, error)
}

// RealDiskOps executes the disk operations with lsblk, sfdisk, mkfs,
// mount, grub-install and sync.
type RealDiskOps struct {
	Runner sysrun.Runner
	// PersistenceBaseDir and FirmwareDir are overridable for tests.
	PersistenceBaseDir string
	FirmwareDir        string
}

// NewRealDiskOps creates disk operations that use runner.
func NewRealDiskOps(runner sysrun.Runner) *RealDiskOps {
	if runner == nil {
		runner = sysrun.ExecRunner{}
	}
	return &RealDiskOps{
		Runner:             runner,
		PersistenceBaseDir: "/run/live/persistence",
		FirmwareDir:        "/sys/firmware",
	}
}

func (o *RealDiskOps) runner() sysrun.Runner {
	if o.Runner == nil {
		return sysrun.ExecRunner{}
	}
	return o.Runner
}

func (o *RealDiskOps) firmwareDir() string {
	if o.FirmwareDir != "" {
		return o.FirmwareDir
	}
	return "/sys/firmware"
}

// ListDisks returns all block devices with their partitions. The JSON output
// is much longer than 600 characters on a real PC, so it must be read raw:
// Runner.Run collapses whitespace and truncates the output.
func (o *RealDiskOps) ListDisks(ctx context.Context) ([]BlockDevice, error) {
	out, err := sysrun.RunRawOutput(ctx, o.runner(), "lsblk", "-J", "-b", "-o", "NAME,KNAME,PATH,SIZE,MODEL,RM,TRAN,TYPE,LABEL,FSTYPE,MOUNTPOINTS,PARTUUID,LOG-SEC")
	if err != nil {
		return nil, fmt.Errorf("list disks: %w", err)
	}
	return ParseLsblk([]byte(out))
}

// Cmdline returns the kernel command line of the running system.
func (o *RealDiskOps) Cmdline(ctx context.Context) (string, error) {
	data, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		return "", fmt.Errorf("read /proc/cmdline: %w", err)
	}
	return string(data), nil
}

// unmountDiskPartitions unmounts the mounted partitions of disk. An earlier
// installation may have left partitions mounted (for example after the USB
// stick was plugged in again). They must be unmounted before the partition
// table can be replaced.
func (o *RealDiskOps) unmountDiskPartitions(ctx context.Context, disk string) error {
	// Read the JSON raw: Runner.Run truncates long output, which would break
	// the parser and let PrepareDisk wipe a disk with mounted partitions.
	out, err := sysrun.RunRawOutput(ctx, o.runner(), "lsblk", "-J", "-b", "-o", "NAME,PATH,TYPE,MOUNTPOINTS", disk)
	if err != nil {
		return fmt.Errorf("check mounted partitions of %s: %w", disk, err)
	}
	disks, err := ParseLsblk([]byte(out))
	if err != nil {
		return fmt.Errorf("check mounted partitions of %s: %w", disk, err)
	}
	for _, dev := range disks {
		for _, child := range dev.Children {
			for _, mp := range child.Mountpoints {
				mp = strings.TrimSpace(mp)
				if mp == "" {
					continue
				}
				path := child.Path
				if path == "" {
					path = "/dev/" + child.Name
				}
				if _, err := o.runner().Run(ctx, "umount", mp); err != nil {
					return fmt.Errorf("%s is in use (%s): unmount it first: %w", path, mp, err)
				}
			}
		}
	}
	return nil
}

// PrepareDisk unmounts old partitions of the disk, writes a new GPT partition
// table with sfdisk and waits for the partition device nodes.
func (o *RealDiskOps) PrepareDisk(ctx context.Context, disk string, plan PartitionPlan) (PartitionDevices, error) {
	if _, err := os.Stat(disk); err != nil {
		return PartitionDevices{}, fmt.Errorf("disk %s is not available: %w", disk, err)
	}
	if err := o.unmountDiskPartitions(ctx, disk); err != nil {
		return PartitionDevices{}, err
	}
	if _, err := o.runner().RunWithInput(ctx, []byte(plan.Script()), "sfdisk", "--wipe", "always", "--wipe-partitions", "always", disk); err != nil {
		return PartitionDevices{}, fmt.Errorf("partition %s: %w", disk, err)
	}
	// Make the kernel re-read the partition table.
	if _, err := o.runner().Run(ctx, "partx", "-u", disk); err != nil {
		_, _ = o.runner().Run(ctx, "blockdev", "--rereadpt", disk)
	}
	_, _ = o.runner().Run(ctx, "udevadm", "settle", "--timeout=20")
	devs := PartitionDevices{
		ESP:  "/dev/disk/by-partuuid/" + plan.ESPUUID,
		Slot: "/dev/disk/by-partuuid/" + plan.SlotUUID,
		Data: "/dev/disk/by-partuuid/" + plan.DataUUID,
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		if pathExists(devs.ESP) && pathExists(devs.Slot) && pathExists(devs.Data) {
			return devs, nil
		}
		if time.Now().After(deadline) {
			return PartitionDevices{}, fmt.Errorf("the new partitions on %s did not appear", disk)
		}
		select {
		case <-ctx.Done():
			return PartitionDevices{}, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// FormatESP creates a FAT32 filesystem on the EFI system partition.
func (o *RealDiskOps) FormatESP(ctx context.Context, dev, label string) error {
	if _, err := o.runner().Run(ctx, "mkfs.vfat", "-F", "32", "-n", label, dev); err != nil {
		if _, err2 := o.runner().Run(ctx, "mkfs.fat", "-F", "32", "-n", label, dev); err2 != nil {
			return fmt.Errorf("format EFI system partition %s: %w", dev, err)
		}
	}
	return nil
}

// FormatExt4 creates an ext4 filesystem that GRUB can read and write.
func (o *RealDiskOps) FormatExt4(ctx context.Context, dev, label string) error {
	if _, err := o.runner().Run(ctx, "mkfs.ext4", "-F", "-L", label, "-m", "1", "-O", "^metadata_csum_seed,^orphan_file", dev); err != nil {
		// Older e2fsprogs releases may not know these features.
		if _, err2 := o.runner().Run(ctx, "mkfs.ext4", "-F", "-L", label, "-m", "1", dev); err2 != nil {
			return fmt.Errorf("format %s: %w", dev, err2)
		}
	}
	return nil
}

// Mount mounts dev at dir.
func (o *RealDiskOps) Mount(ctx context.Context, dev, dir, fstype string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create mount point %s: %w", dir, err)
	}
	if _, err := o.runner().Run(ctx, "mount", "-t", fstype, "-o", "noatime", dev, dir); err != nil {
		return fmt.Errorf("mount %s on %s: %w", dev, dir, err)
	}
	return nil
}

// Unmount unmounts dir.
func (o *RealDiskOps) Unmount(ctx context.Context, dir string) error {
	if _, err := o.runner().Run(ctx, "umount", dir); err != nil {
		// A busy mount point can become free shortly after the last write.
		time.Sleep(300 * time.Millisecond)
		if _, err2 := o.runner().Run(ctx, "umount", dir); err2 != nil {
			return fmt.Errorf("unmount %s: %w", dir, err2)
		}
	}
	return nil
}

// RemountRW remounts a read-only mount point read-write.
func (o *RealDiskOps) RemountRW(ctx context.Context, dir string) error {
	if _, err := o.runner().Run(ctx, "mount", "-o", "remount,rw", dir); err != nil {
		return fmt.Errorf("remount %s read-write: %w", dir, err)
	}
	return nil
}

var grubModules = "part_gpt part_msdos ext2 search search_label search_fs_uuid search_fs_file loadenv test echo linux normal boot configfile"

// InstallBootloader installs GRUB for UEFI (normal and removable path) and
// for legacy BIOS boot.
func (o *RealDiskOps) InstallBootloader(ctx context.Context, in BootloaderInstall) error {
	if in.SlotRoot == "" {
		return errors.New("slot partition mount point is missing")
	}
	bootDir := filepath.Join(in.SlotRoot, "boot")
	efiFirmware := pathExists(filepath.Join(o.firmwareDir(), "efi"))
	if in.ESPDir != "" {
		efiArgs := []string{
			"--target=x86_64-efi",
			"--efi-directory=" + in.ESPDir,
			"--boot-directory=" + bootDir,
			"--bootloader-id=oldpc2cloud",
			"--modules=" + grubModules,
		}
		if !efiFirmware {
			efiArgs = append(efiArgs, "--no-nvram")
		}
		if _, err := o.runner().Run(ctx, "grub-install", efiArgs...); err != nil {
			if !efiFirmware {
				return fmt.Errorf("install UEFI boot loader: %w", err)
			}
			// Some firmware refuses efibootmgr changes while booted in BIOS
			// mode or with read-only variables. The removable path below
			// still makes the disk bootable.
			if _, err2 := o.runner().Run(ctx, "grub-install", append(efiArgs, "--no-nvram")...); err2 != nil {
				return fmt.Errorf("install UEFI boot loader: %w", err)
			}
		}
		removableArgs := []string{
			"--target=x86_64-efi",
			"--efi-directory=" + in.ESPDir,
			"--boot-directory=" + bootDir,
			"--removable",
			"--no-nvram",
			"--modules=" + grubModules,
		}
		if _, err := o.runner().Run(ctx, "grub-install", removableArgs...); err != nil {
			return fmt.Errorf("install removable UEFI boot loader: %w", err)
		}
	}
	if in.Disk != "" {
		biosArgs := []string{
			"--target=i386-pc",
			"--boot-directory=" + bootDir,
			"--modules=" + grubModules,
			in.Disk,
		}
		if _, err := o.runner().Run(ctx, "grub-install", biosArgs...); err != nil {
			return fmt.Errorf("install BIOS boot loader on %s: %w", in.Disk, err)
		}
	}
	return nil
}

// Sync flushes all filesystem buffers.
func (o *RealDiskOps) Sync(ctx context.Context) error {
	if _, err := o.runner().Run(ctx, "sync"); err != nil {
		return fmt.Errorf("sync: %w", err)
	}
	return nil
}

// CopyTree copies src to dst, preserving modes, symlinks, ownership and
// overlay whiteout devices. progress receives the copied bytes.
func (o *RealDiskOps) CopyTree(ctx context.Context, src, dst string, progress func(done, total int64)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := os.Stat(src); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var total int64
	_ = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if rel, rerr := filepath.Rel(src, path); rerr == nil && skipPersistencePath(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			if info, ierr := d.Info(); ierr == nil {
				total += info.Size()
			}
		}
		return nil
	})
	var done int64
	if progress != nil {
		progress(0, total)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if skipPersistencePath(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := info.Mode()
		uid, gid, hasOwner := fileOwner(info)
		switch {
		case d.IsDir():
			if err := os.MkdirAll(target, mode.Perm()|0o700); err != nil {
				return err
			}
			applyOwner(target, uid, gid, hasOwner)
		case mode&os.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			_ = os.Remove(target)
			if err := os.Symlink(link, target); err != nil {
				return err
			}
			applyLchown(target, uid, gid, hasOwner)
		case mode.IsRegular():
			if err := copyRegularFile(ctx, path, target, mode.Perm(), &done, total, progress); err != nil {
				return err
			}
			applyOwner(target, uid, gid, hasOwner)
			_ = os.Chtimes(target, info.ModTime(), info.ModTime())
		case mode&os.ModeDevice != 0:
			// Overlayfs stores whiteouts as 0/0 character devices. Keep them
			// so deleted files stay deleted on the new system.
			_ = recreateSpecial(target, mode)
		default:
			// Sockets, FIFOs and other special files are not copied.
		}
		return nil
	})
}

func copyRegularFile(ctx context.Context, src, dst string, perm fs.FileMode, done *int64, total int64, progress func(done, total int64)) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm|0o600)
	if err != nil {
		return err
	}
	buf := make([]byte, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			_ = out.Close()
			return err
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				_ = out.Close()
				return werr
			}
			*done += int64(n)
			if progress != nil {
				progress(*done, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = out.Close()
			return rerr
		}
	}
	if err := out.Chmod(perm); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// skipPersistencePath reports whether a path relative to the persistence
// upper (rw/) is left out when saved settings and data are copied to the
// installed system. Downloaded update images are about 1 GiB and are not
// part of the user's data.
func skipPersistencePath(rel string) bool {
	rel = filepath.ToSlash(rel)
	return rel == "var/lib/oldpc2cloud/updates" || strings.HasPrefix(rel, "var/lib/oldpc2cloud/updates/")
}

// PersistenceSource returns the directory of the live persistence medium that
// holds persistence.conf, or "" when the live system has no persistence.
func (o *RealDiskOps) PersistenceSource(ctx context.Context) (string, error) {
	base := o.PersistenceBaseDir
	if base == "" {
		base = "/run/live/persistence"
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("read persistence directory: %w", err)
	}
	fallback := ""
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(base, e.Name())
		if fi, err := os.Stat(filepath.Join(dir, "persistence.conf")); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if fi, err := os.Stat(filepath.Join(dir, "rw")); err == nil && fi.IsDir() {
			return dir, nil
		}
		if fallback == "" {
			fallback = dir
		}
	}
	return fallback, nil
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func formatSize(bytes uint64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := unit, 0
	for v := bytes / unit; v >= unit && exp < 5; v /= unit {
		div *= unit
		exp++
	}
	units := []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	value := float64(bytes) / float64(div)
	if value >= 100 {
		return fmt.Sprintf("%.0f %s", value, units[exp])
	}
	return fmt.Sprintf("%.1f %s", value, units[exp])
}
