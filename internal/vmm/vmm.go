// Package vmm turns ISO images into OldPC2Cloud modules and runs them in a
// virtual machine with QEMU. A module created here is a normal module: it has
// module.json, defaults.json, vm.json, a systemd unit and a writable
// config.json. The unit starts the VM; the module screen can attach to its
// serial console with the View action.
package vmm

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"oldpc2cloud/internal/fileutil"
	"oldpc2cloud/internal/localfiles"
	"oldpc2cloud/internal/modules"
	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/sysrun"
)

const (
	// Default values written to defaults.json of a new ISO module.
	DefaultMemoryMB = 2048
	DefaultCPUs     = 2
	DefaultDiskGB   = 16
	DefaultWebPort  = 8123

	MinMemoryMB = 512
	MaxMemoryMB = 65536
	MinCPUs     = 1
	MaxCPUs     = 16
	MinDiskGB   = 4
	MaxDiskGB   = 512

	// MaxHostForwards limits the NAT port forwarding rules per VM.
	MaxHostForwards = 8

	// installReserveBytes is kept free on top of the ISO size so the module
	// config, logs and a growing qcow2 disk still fit.
	installReserveBytes = 256 << 20
)

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,31}$`)

// ModuleConfig is the content of defaults.json and config.json of an ISO
// module. It is read when the VM starts; changes take effect after a restart
// of the module service.
type ModuleConfig struct {
	MemoryMB     int   `json:"memory_mb"`
	CPUs         int   `json:"cpus"`
	DiskGB       int   `json:"disk_gb"`
	HostForwards []int `json:"host_forwards"`
}

// DefaultModuleConfig returns the standard VM settings.
func DefaultModuleConfig() ModuleConfig {
	return ModuleConfig{
		MemoryMB:     DefaultMemoryMB,
		CPUs:         DefaultCPUs,
		DiskGB:       DefaultDiskGB,
		HostForwards: []int{DefaultWebPort},
	}
}

// Normalized clamps the settings into safe ranges and removes duplicate or
// invalid port forwards. A missing value falls back to its default; an empty
// host_forwards list disables port forwarding.
func (c ModuleConfig) Normalized() ModuleConfig {
	out := c
	if out.MemoryMB <= 0 {
		out.MemoryMB = DefaultMemoryMB
	}
	if out.MemoryMB < MinMemoryMB {
		out.MemoryMB = MinMemoryMB
	}
	if out.MemoryMB > MaxMemoryMB {
		out.MemoryMB = MaxMemoryMB
	}
	if out.CPUs <= 0 {
		out.CPUs = DefaultCPUs
	}
	if out.CPUs < MinCPUs {
		out.CPUs = MinCPUs
	}
	if out.CPUs > MaxCPUs {
		out.CPUs = MaxCPUs
	}
	if out.DiskGB <= 0 {
		out.DiskGB = DefaultDiskGB
	}
	if out.DiskGB < MinDiskGB {
		out.DiskGB = MinDiskGB
	}
	if out.DiskGB > MaxDiskGB {
		out.DiskGB = MaxDiskGB
	}
	if out.HostForwards == nil {
		out.HostForwards = []int{DefaultWebPort}
	}
	seen := map[int]bool{}
	ports := make([]int, 0, len(out.HostForwards))
	for _, p := range out.HostForwards {
		if p < 1 || p > 65535 || seen[p] {
			continue
		}
		seen[p] = true
		ports = append(ports, p)
		if len(ports) >= MaxHostForwards {
			break
		}
	}
	out.HostForwards = ports
	return out
}

// LoadModuleConfig reads config.json. A missing file returns the defaults so
// a fresh module can still start. Values out of range are clamped.
func LoadModuleConfig(path string) (ModuleConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DefaultModuleConfig(), nil
		}
		return ModuleConfig{}, fmt.Errorf("read VM configuration: %w", err)
	}
	if len(data) > 64*1024 {
		return ModuleConfig{}, errors.New("VM configuration is larger than 64 KiB")
	}
	var cfg ModuleConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return ModuleConfig{}, fmt.Errorf("parse VM configuration: %w", err)
	}
	return cfg.Normalized(), nil
}

// NameToID converts a module display name into a module id: lowercase
// letters, digits and single hyphens, 2 to 32 characters long. "Home
// Assistant" becomes "home-assistant", "HomeAssistant" becomes
// "homeassistant".
func NameToID(name string) (string, error) {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		default:
			if b.Len() > 0 && !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	id := strings.Trim(b.String(), "-")
	if len(id) > 32 {
		id = strings.TrimRight(id[:32], "-")
	}
	if len(id) < 2 {
		return "", errors.New("the module name must contain at least 2 letters or digits")
	}
	if !idPattern.MatchString(id) {
		return "", fmt.Errorf("cannot make a module id from %q", name)
	}
	return id, nil
}

// DefaultName returns a module name suggestion for an ISO file, for example
// "HomeAssistant" for "HomeAssistant.iso" or "Homeassistant Os 16" for
// "homeassistant-os_16.iso".
func DefaultName(isoPath string) string {
	base := filepath.Base(strings.TrimSpace(isoPath))
	if strings.HasSuffix(strings.ToLower(base), ".iso") {
		base = base[:len(base)-4]
	}
	base = strings.ReplaceAll(base, "_", " ")
	base = strings.Join(strings.Fields(base), " ")
	runes := []rune(base)
	upperNext := true
	for i, r := range runes {
		if unicode.IsSpace(r) {
			upperNext = true
			continue
		}
		if upperNext && r >= 'a' && r <= 'z' {
			runes[i] = r - 'a' + 'A'
		}
		upperNext = false
	}
	name := strings.TrimSpace(string(runes))
	if name == "" {
		name = "ISO module"
	}
	if len([]rune(name)) > 60 {
		name = string([]rune(name)[:60])
	}
	return name
}

// Installer creates image modules. Its fields are exported so tests can
// replace the disk space check.
type Installer struct {
	Runner     sysrun.Runner
	Paths      paths.Paths
	Modules    *modules.Manager
	AppVersion string
	// FreeBytes reports the free bytes on the filesystem of dir. Nil uses the
	// platform helper (Linux statfs, unknown elsewhere).
	FreeBytes func(dir string) (uint64, bool)
	// Pipe runs a command with streamed stdin/stdout (used to unpack the Home
	// Assistant OS image from an installer ISO). Nil uses os/exec.
	Pipe PipeRunner
}

// InstallISO copies the ISO image into the module state directory and installs
// a VM module for it. The service is enabled for the next boot but not
// started: the user starts it from the module screen.
func (in *Installer) InstallISO(ctx context.Context, isoPath, name string) (*modules.Module, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if in.Modules == nil {
		return nil, errors.New("module manager is not available")
	}
	if in.Runner == nil {
		in.Runner = sysrun.ExecRunner{}
	}
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 60 {
		return nil, errors.New("the module name must contain 1 to 60 characters")
	}
	id, err := NameToID(name)
	if err != nil {
		return nil, err
	}
	iso, err := localfiles.ValidateISO(isoPath)
	if err != nil {
		return nil, err
	}
	mods, _ := in.Modules.Scan()
	for _, mod := range mods {
		if mod.ID == id {
			return nil, fmt.Errorf("a module with the name %q already exists (id %s)", mod.Name, id)
		}
	}
	modDir := filepath.Join(in.Paths.ModulesDir(), id)
	if _, err := os.Lstat(modDir); err == nil {
		return nil, fmt.Errorf("a module with the id %q already exists", id)
	}
	stateDir := filepath.Join(in.Paths.ModuleStateDir(), id)
	if _, err := os.Lstat(stateDir); err == nil {
		return nil, fmt.Errorf("a module with the id %q already exists", id)
	}
	if err := os.MkdirAll(in.Paths.ModuleStateDir(), 0o755); err != nil {
		return nil, fmt.Errorf("create module state directory: %w", err)
	}
	// The Home Assistant Installer ISO bundles a compressed HAOS disk image
	// (haos_*.img.xz) that its text installer would write to the disk. The
	// installer UI only draws on the VGA console, so the module writes the
	// image to disk.qcow2 right away and boots from it.
	haFile, isHA := FindHAOSImage(isoPath)
	need := uint64(iso.Size) + installReserveBytes
	if isHA {
		// The working copy, the decompressed raw image and the converted
		// qcow2 disk exist at the same time, so reserve the image size twice.
		if rawSize, ok := XZUncompressedSize(isoPath, haFile.Offset, haFile.Size); ok {
			need += 2 * rawSize
		}
	}
	freeCheck := in.FreeBytes
	if freeCheck == nil {
		freeCheck = freeDiskBytes
	}
	if free, ok := freeCheck(in.Paths.ModuleStateDir()); ok {
		if free < need {
			return nil, fmt.Errorf("not enough free disk space: the ISO needs %s plus %s working space, but only %s is free",
				humanSize(uint64(iso.Size)), humanSize(need-uint64(iso.Size)), humanSize(free))
		}
	}

	base := safeISOFileName(isoPath)
	relISO := "image/" + base
	imageDir := filepath.Join(stateDir, "image")
	if err := os.MkdirAll(imageDir, 0o755); err != nil {
		return nil, fmt.Errorf("create image directory: %w", err)
	}
	cleanupState := true
	defer func() {
		if cleanupState {
			_ = os.RemoveAll(stateDir)
		}
	}()
	if err := copyFileAtomic(ctx, isoPath, filepath.Join(imageDir, base)); err != nil {
		return nil, fmt.Errorf("copy ISO image: %w", err)
	}

	boot := ""
	if isHA {
		if err := in.provisionHAOS(ctx, isoPath, haFile, stateDir, DefaultDiskGB); err != nil {
			return nil, fmt.Errorf("unpack Home Assistant OS image from the ISO: %w", err)
		}
		boot = "disk"
	}

	files, err := moduleFiles(id, name, iso, relISO, boot)
	if err != nil {
		return nil, err
	}
	archive, err := buildArchive(files)
	if err != nil {
		return nil, err
	}
	tmpDir, err := os.MkdirTemp("", "oldpc2cloud-vm-*")
	if err != nil {
		return nil, fmt.Errorf("create temporary directory: %w", err)
	}
	defer os.RemoveAll(tmpDir)
	archivePath := filepath.Join(tmpDir, id+".tar.gz")
	if err := os.WriteFile(archivePath, archive, 0o600); err != nil {
		return nil, fmt.Errorf("write module package: %w", err)
	}

	mod, err := in.Modules.Install(ctx, archivePath, id, false)
	if err != nil {
		return nil, err
	}
	cleanupState = false
	if err := in.Modules.Enable(ctx, *mod); err != nil {
		// Roll the install back so a failed enable does not leave a module
		// that does not start at boot.
		_ = in.Modules.Uninstall(ctx, *mod)
		_ = os.RemoveAll(stateDir)
		return nil, fmt.Errorf("enable VM module: %w", err)
	}
	return mod, nil
}

// safeISOFileName keeps the original ISO file name for the copy inside the
// state directory but removes every character that is unsafe in a path or in
// a QEMU option.
func safeISOFileName(isoPath string) string {
	base := filepath.Base(strings.TrimSpace(isoPath))
	if base == "" || base == "." || base == ".." {
		base = "image.iso"
	}
	var b strings.Builder
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.TrimLeft(b.String(), ".")
	if out == "" {
		out = "image.iso"
	}
	if !strings.HasSuffix(strings.ToLower(out), ".iso") {
		out += ".iso"
	}
	if len(out) > 96 {
		out = out[:92] + ".iso"
	}
	return out
}

func copyFileAtomic(ctx context.Context, src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, ".iso-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		tmp.Close()
		os.Remove(tmpName)
	}()
	buf := make([]byte, 1<<20)
	for {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, werr := tmp.Write(buf[:n]); werr != nil {
				return werr
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if err := tmp.Chmod(0o644); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, dst)
}

func moduleFiles(id, name string, iso localfiles.ISORecord, relISO, boot string) (map[string][]byte, error) {
	displayName := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, name)), " ")
	desc := fmt.Sprintf("Runs %s in a virtual machine.", iso.Name)
	if runes := []rune(desc); len(runes) > 400 {
		desc = string(runes[:400])
	}
	manifest := modules.Manifest{
		SchemaVersion:  1,
		ID:             id,
		Name:           displayName,
		Version:        "1.0.0",
		Description:    desc,
		Compatibility:  modules.Compatibility{Architectures: []string{"amd64"}, MinOldPC2Cloud: "0.1.0"},
		Dependencies:   []string{},
		ConfigDefaults: "defaults.json",
	}
	manifestData, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	defaultsData, err := json.MarshalIndent(DefaultModuleConfig(), "", "  ")
	if err != nil {
		return nil, err
	}
	vmData, err := json.MarshalIndent(modules.VMInfo{ISO: relISO, WebPort: DefaultWebPort, Boot: boot}, "", "  ")
	if err != nil {
		return nil, err
	}
	unit := fmt.Sprintf(`[Unit]
Description=OldPC2Cloud VM module %s
After=network-online.target local-fs.target
Wants=network-online.target
StartLimitIntervalSec=0

[Service]
Type=simple
ExecStart=/usr/bin/oldpc2cloud vm-run %s
WorkingDirectory=/var/lib/oldpc2cloud/modules/%s
RuntimeDirectory=oldpc2cloud-vm-%s
RuntimeDirectoryMode=0755
Restart=on-failure
RestartSec=5
TimeoutStopSec=30
KillMode=mixed
SyslogIdentifier=oldpc2cloud-vm-%s

[Install]
WantedBy=multi-user.target
`, displayName, id, id, id, id)
	readme := fmt.Sprintf(`%s - OldPC2Cloud ISO module

This module boots the ISO image %s in a virtual machine (QEMU).

  - Start service boots the virtual machine.
  - View (VM console) attaches the text console of the virtual machine.
    Leave the console with Ctrl+].
  - Stop service powers the virtual machine off.
  - View configuration shows config.json. Edit
    /var/lib/oldpc2cloud/modules/%s/config.json and restart the module to
    change memory_mb, cpus, disk_gb and host_forwards.

Network:
  - With an Ethernet connection the VM is bridged into the local network and
    gets its own IP address from the router (broadcast and mDNS work, so
    devices in the network can be discovered).
  - With Wi-Fi only, the VM uses NAT through the server. Services are reachable
    from the network on the server IP and the ports in host_forwards
    (default: %d). The web interface is at http://<server-ip>:%d.
`, name, iso.Name, id, DefaultWebPort, DefaultWebPort)

	if boot == "disk" {
		readme += "\nThe system image bundled in the ISO was written to disk.qcow2 when the\nmodule was created. The virtual machine boots from this disk directly.\n"
	}

	unitName := "oldpc2cloud-module-" + id + ".service"
	return map[string][]byte{
		"module.json":   append(manifestData, '\n'),
		"defaults.json": append(defaultsData, '\n'),
		"vm.json":       append(vmData, '\n'),
		unitName:        []byte(unit),
		"README.txt":    []byte(readme),
	}, nil
}

func buildArchive(files map[string][]byte) ([]byte, error) {
	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	tw := tar.NewWriter(gz)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	// Deterministic order keeps the archive reproducible.
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	for _, name := range names {
		data := files[name]
		mode := int64(0o644)
		if strings.HasSuffix(name, ".sh") {
			mode = 0o755
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(data)), ModTime: time.Unix(0, 0)}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func humanSize(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for v := n / unit; v >= unit && exp < 5; v /= unit {
		div *= unit
		exp++
	}
	units := []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	value := float64(n) / float64(div)
	if value >= 100 {
		return fmt.Sprintf("%.0f %s", value, units[exp])
	}
	return fmt.Sprintf("%.1f %s", value, units[exp])
}

// WriteRuntime stores the runtime information of a running VM. The UI reads it
// to show the network mode and the web address.
func WriteRuntime(stateDir string, info RuntimeInfo) error {
	data, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.WriteFile(RuntimeFile(stateDir), append(data, '\n'), 0o644)
}
