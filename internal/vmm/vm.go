package vmm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"oldpc2cloud/internal/fileutil"
	"oldpc2cloud/internal/localfiles"
	"oldpc2cloud/internal/modules"
	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/sysrun"
)

const (
	socketDirPrefix   = "/run/oldpc2cloud-vm-"
	consoleSocketName = "console.sock"
)

// ConsoleSocketDir is the runtime directory of a VM module. systemd creates it
// with RuntimeDirectory=oldpc2cloud-vm-<id>.
func ConsoleSocketDir(p paths.Paths, id string) string {
	return p.Host(socketDirPrefix + id)
}

// ConsoleSocket is the unix socket of the serial console of a VM module.
func ConsoleSocket(p paths.Paths, id string) string {
	return filepath.Join(ConsoleSocketDir(p, id), consoleSocketName)
}

// RuntimeInfo is written to runtime.json while a VM runs. The module screen
// shows the network mode and the web address from it.
type RuntimeInfo struct {
	Mode          string    `json:"mode"`
	Uplink        string    `json:"uplink,omitempty"`
	UplinkKind    string    `json:"uplink_kind,omitempty"`
	BridgeDev     string    `json:"bridge_device,omitempty"`
	HostForwards  []int     `json:"host_forwards,omitempty"`
	WebPort       int       `json:"web_port,omitempty"`
	HostIP        string    `json:"host_ip,omitempty"`
	ConsoleSocket string    `json:"console_socket,omitempty"`
	StartedAt     time.Time `json:"started_at,omitempty"`
}

// RuntimeFile is the runtime information file inside the module state dir.
func RuntimeFile(stateDir string) string { return filepath.Join(stateDir, "runtime.json") }

// ReadRuntime reads runtime.json. A missing file returns nil, nil.
func ReadRuntime(stateDir string) (*RuntimeInfo, error) {
	data, err := os.ReadFile(RuntimeFile(stateDir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if len(data) > 16*1024 {
		return nil, errors.New("runtime information is too large")
	}
	var info RuntimeInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// QEMUArgs is the input of BuildQEMUArgs.
type QEMUArgs struct {
	ID       string
	ISO      string
	Disk     string
	Socket   string
	MemoryMB int
	CPUs     int
	Accel    string // "kvm" or "tcg"
	CPU      string // "host" or "max"; derived from Accel when empty
	Netdev   string
	MAC      string
	OVMFCode string
	OVMFVars string
	// Boot is "cdrom" (or empty) to boot the ISO image, or "disk" to boot
	// the system already installed on the virtual disk.
	Boot string
	// Monitor is the unix socket of the QEMU monitor; empty disables it.
	Monitor string
}

// BuildQEMUArgs renders the QEMU command line of a VM module. The VM runs
// headless; its serial console is a unix socket the View action connects to.
func BuildQEMUArgs(a QEMUArgs) []string {
	cpu := strings.TrimSpace(a.CPU)
	if cpu == "" {
		if a.Accel == "kvm" {
			cpu = "host"
		} else {
			cpu = "max"
		}
	}
	accel := strings.TrimSpace(a.Accel)
	if accel == "" {
		accel = "tcg"
	}
	args := []string{
		"-name", "oldpc2cloud-" + a.ID,
		"-machine", "q35",
		"-accel", accel,
		"-cpu", cpu,
		"-smp", strconv.Itoa(a.CPUs),
		"-m", strconv.Itoa(a.MemoryMB),
	}
	if a.OVMFCode != "" && a.OVMFVars != "" {
		args = append(args,
			"-drive", "if=pflash,format=raw,readonly=on,file="+a.OVMFCode,
			"-drive", "if=pflash,format=raw,file="+a.OVMFVars,
		)
	}
	if a.Boot == "disk" {
		// The disk already holds the installed system (for example the Home
		// Assistant OS image from the installer ISO); no CD-ROM is attached.
		args = append(args,
			"-drive", "file="+a.Disk+",if=virtio,format=qcow2",
			"-boot", "order=c,menu=off",
		)
	} else {
		args = append(args,
			"-drive", "file="+a.ISO+",media=cdrom,readonly=on,format=raw",
			"-drive", "file="+a.Disk+",if=virtio,format=qcow2",
			"-boot", "order=d,menu=off",
		)
	}
	monitor := "none"
	if a.Monitor != "" {
		monitor = "unix:" + a.Monitor + ",server=on,wait=off"
	}
	args = append(args,
		"-netdev", a.Netdev,
		"-device", "virtio-net-pci,netdev=net0,mac="+a.MAC,
		"-display", "none",
		"-vga", "std",
		"-serial", "unix:"+a.Socket+",server=on,wait=off",
		"-monitor", monitor,
	)
	return args
}

// Deps bundles the host services RunVM talks to. The function fields are
// optional overrides for tests.
type Deps struct {
	Paths  paths.Paths
	Runner sysrun.Runner

	HasKVM       func() bool
	FindFirmware func() (code, vars string, ok bool)
	ListUplinks  func() ([]Uplink, error)
	SysNetDir    string
	OpenTap      func(ifindex int) (*os.File, error)
	Exec         func(ctx context.Context, name string, args []string, extra []*os.File, stdout, stderr io.Writer) error
	Stdout       io.Writer
	Stderr       io.Writer
	Now          func() time.Time
}

// RunVM starts the virtual machine of mod and waits until it exits. It is
// called by the hidden "oldpc2cloud vm-run <id>" command from the module's
// systemd unit. The network mode is written to runtime.json while the VM runs.
func RunVM(ctx context.Context, deps Deps, mod modules.Module) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if mod.VM == nil {
		return fmt.Errorf("module %q is not a VM module", mod.ID)
	}
	if deps.Runner == nil {
		deps.Runner = sysrun.ExecRunner{}
	}
	if deps.HasKVM == nil {
		deps.HasKVM = defaultHasKVM
	}
	if deps.FindFirmware == nil {
		deps.FindFirmware = findOVMF
	}
	if deps.ListUplinks == nil {
		deps.ListUplinks = func() ([]Uplink, error) { return ListUplinks(deps.SysNetDir) }
	}
	if deps.Exec == nil {
		deps.Exec = runProcess
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.Stdout == nil {
		deps.Stdout = os.Stdout
	}
	if deps.Stderr == nil {
		deps.Stderr = os.Stderr
	}

	stateDir := filepath.Join(deps.Paths.ModuleStateDir(), mod.ID)
	cfg, err := LoadModuleConfig(filepath.Join(stateDir, "config.json"))
	if err != nil {
		return err
	}
	bootFromDisk := mod.VM.Boot == "disk"
	isoPath := ""
	if !bootFromDisk {
		var err error
		isoPath, err = stateFilePath(stateDir, mod.VM.ISO)
		if err != nil {
			return err
		}
		if _, err := localfiles.ValidateISO(isoPath); err != nil {
			return fmt.Errorf("ISO image: %w", err)
		}
	}

	qemuPath, err := deps.Runner.LookPath("qemu-system-x86_64")
	if err != nil {
		return fmt.Errorf("QEMU is not installed (qemu-system-x86_64): %w", err)
	}

	diskPath := filepath.Join(stateDir, "disk.qcow2")
	if _, statErr := os.Stat(diskPath); errors.Is(statErr, os.ErrNotExist) {
		if bootFromDisk {
			return errors.New("the virtual disk image is missing; reinstall the module")
		}
		if _, err := deps.Runner.Run(ctx, "qemu-img", "create", "-f", "qcow2", diskPath, fmt.Sprintf("%dG", cfg.DiskGB)); err != nil {
			return fmt.Errorf("create VM disk: %w", err)
		}
	} else if statErr != nil {
		return fmt.Errorf("inspect VM disk: %w", statErr)
	}

	socketDir := ConsoleSocketDir(deps.Paths, mod.ID)
	if err := os.MkdirAll(socketDir, 0o755); err != nil {
		return fmt.Errorf("create runtime directory: %w", err)
	}
	socket := filepath.Join(socketDir, consoleSocketName)
	monitorPath := filepath.Join(socketDir, "monitor.sock")
	for _, stale := range []string{socket, monitorPath} {
		if err := os.Remove(stale); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove stale VM socket: %w", err)
		}
	}

	// Use UEFI firmware (OVMF) when it is installed. Each VM keeps its own
	// variable store so boot entries survive restarts.
	ovmfCode, ovmfVars := "", ""
	if code, vars, ok := deps.FindFirmware(); ok && code != "" && vars != "" {
		userVars := filepath.Join(stateDir, "OVMF_VARS.fd")
		if _, err := os.Stat(userVars); errors.Is(err, os.ErrNotExist) {
			if data, rerr := os.ReadFile(vars); rerr == nil {
				if werr := writeFileAtomic(userVars, data, 0o644); werr == nil {
					ovmfCode, ovmfVars = code, userVars
				}
			}
		} else if err == nil {
			ovmfCode, ovmfVars = code, userVars
		}
	}
	if bootFromDisk && ovmfCode == "" {
		return errors.New("UEFI firmware (OVMF) is required to boot the installed disk image; install the ovmf package")
	}

	uplinks, err := deps.ListUplinks()
	if err != nil {
		return err
	}
	plan, err := PlanNetwork(uplinks, cfg, mod.ID)
	if err != nil {
		return err
	}

	var extra []*os.File
	var cleanups []func()
	defer func() {
		for _, fn := range cleanups {
			fn()
		}
		for _, f := range extra {
			_ = f.Close()
		}
	}()

	mac := MACForID(mod.ID)
	netdev := ""
	if plan.Mode == "lan" {
		tap, cleanup, tapErr := setupMacvtap(ctx, deps.Runner, plan, deps.SysNetDir, deps.OpenTap, mac)
		if tapErr == nil {
			extra = append(extra, tap)
			if cleanup != nil {
				cleanups = append(cleanups, cleanup)
			}
			netdev = lanNetdev(3)
		} else {
			// macvtap is not always available (for example on a Wi-Fi bridge
			// or a kernel without the module). The VM still runs and is
			// reachable through NAT and the configured ports.
			plan = NetPlan{Mode: "nat", Uplink: plan.Uplink, UplinkKind: plan.UplinkKind, HostForwards: append([]int(nil), cfg.HostForwards...)}
			netdev = natNetdev(plan.HostForwards)
		}
	} else {
		netdev = natNetdev(plan.HostForwards)
	}

	accel, cpu := "tcg", "max"
	if deps.HasKVM() {
		accel, cpu = "kvm", "host"
	}

	info := RuntimeInfo{
		Mode:          plan.Mode,
		Uplink:        plan.Uplink,
		UplinkKind:    plan.UplinkKind,
		HostForwards:  plan.HostForwards,
		WebPort:       mod.VM.WebPort,
		ConsoleSocket: socket,
		StartedAt:     deps.Now().UTC(),
	}
	if plan.Mode == "lan" {
		info.BridgeDev = plan.MacvtapDev
	} else {
		info.HostIP = hostIPv4(plan.Uplink)
	}
	if err := WriteRuntime(stateDir, info); err != nil {
		return fmt.Errorf("write runtime information: %w", err)
	}
	defer os.Remove(RuntimeFile(stateDir))

	args := BuildQEMUArgs(QEMUArgs{
		ID:       mod.ID,
		ISO:      isoPath,
		Disk:     diskPath,
		Socket:   socket,
		MemoryMB: cfg.MemoryMB,
		CPUs:     cfg.CPUs,
		Accel:    accel,
		CPU:      cpu,
		Netdev:   netdev,
		MAC:      mac,
		OVMFCode: ovmfCode,
		OVMFVars: ovmfVars,
		Boot:     mod.VM.Boot,
		Monitor:  monitorPath,
	})
	err = deps.Exec(ctx, qemuPath, args, extra, deps.Stdout, deps.Stderr)
	if err != nil && ctx.Err() != nil {
		// A stop or shutdown of the service is not a VM failure.
		return nil
	}
	return err
}

func stateFilePath(stateDir, rel string) (string, error) {
	rel = filepath.FromSlash(rel)
	full := filepath.Join(stateDir, rel)
	r, err := filepath.Rel(stateDir, full)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(os.PathSeparator)) || filepath.IsAbs(r) {
		return "", fmt.Errorf("path %q leaves the module state directory", rel)
	}
	return full, nil
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	return fileutil.WriteFile(path, data, mode)
}

// defaultHasKVM reports whether /dev/kvm can be opened for writing.
func defaultHasKVM() bool {
	f, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

// findOVMF returns the OVMF code and variable store files of the first
// installed UEFI firmware.
func findOVMF() (string, string, bool) {
	candidates := [][2]string{
		{"/usr/share/OVMF/OVMF_CODE_4M.fd", "/usr/share/OVMF/OVMF_VARS_4M.fd"},
		{"/usr/share/OVMF/OVMF_CODE.fd", "/usr/share/OVMF/OVMF_VARS.fd"},
		{"/usr/share/edk2/ovmf/OVMF_CODE.fd", "/usr/share/edk2/ovmf/OVMF_VARS.fd"},
		{"/usr/share/edk2/x64/OVMF_CODE.4m.fd", "/usr/share/edk2/x64/OVMF_VARS.4m.fd"},
	}
	for _, c := range candidates {
		if isRegular(c[0]) && isRegular(c[1]) {
			return c[0], c[1], true
		}
	}
	return "", "", false
}

func isRegular(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// runProcess starts QEMU and forwards a cancel of ctx as an ACPI power button
// press (through the QEMU monitor socket) so the guest can shut down cleanly.
// When the guest does not react, QEMU gets SIGTERM and finally SIGKILL.
func runProcess(ctx context.Context, name string, args []string, extra []*os.File, stdout, stderr io.Writer) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.ExtraFiles = extra
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		if !requestPowerdown(monitorSocket(args)) {
			_ = cmd.Process.Signal(syscall.SIGTERM)
		}
		select {
		case <-done:
			return ctx.Err()
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Signal(syscall.SIGTERM)
			select {
			case <-done:
				return ctx.Err()
			case <-time.After(5 * time.Second):
				_ = cmd.Process.Kill()
				<-done
				return ctx.Err()
			}
		}
	}
}

// monitorSocket extracts the unix socket path from a QEMU -monitor argument.
func monitorSocket(args []string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] != "-monitor" {
			continue
		}
		value := args[i+1]
		if !strings.HasPrefix(value, "unix:") {
			return ""
		}
		path := strings.TrimPrefix(value, "unix:")
		if idx := strings.Index(path, ","); idx >= 0 {
			path = path[:idx]
		}
		return path
	}
	return ""
}

// requestPowerdown sends the ACPI power button event to the QEMU monitor.
func requestPowerdown(socket string) bool {
	if strings.TrimSpace(socket) == "" {
		return false
	}
	conn, err := net.DialTimeout("unix", socket, 2*time.Second)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, err = conn.Write([]byte("system_powerdown\n"))
	return err == nil
}
