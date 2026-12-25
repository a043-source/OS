package vmm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"oldpc2cloud/internal/modules"
	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/testutil"
)

const testISOSignatureOffset = 32769

func writeTestISO(t *testing.T, path string, size int) {
	t.Helper()
	if size <= 0 {
		size = 128 << 10
	}
	data := make([]byte, size)
	copy(data[testISOSignatureOffset:], "CD001")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func installTestModule(t *testing.T, runner *testutil.FakeRunner) (*Installer, modules.Module, paths.Paths) {
	t.Helper()
	p := paths.New(t.TempDir())
	iso := filepath.Join(p.StateDir(), "import", "HomeAssistant.iso")
	writeTestISO(t, iso, 128<<10)
	mgr := modules.NewManager(runner, p, "0.1.0", 5)
	in := &Installer{
		Runner: runner, Paths: p, Modules: mgr, AppVersion: "0.1.0",
		FreeBytes: func(string) (uint64, bool) { return 1 << 40, true },
	}
	mod, err := in.InstallISO(context.Background(), iso, "HomeAssistant")
	if err != nil {
		t.Fatalf("InstallISO: %v", err)
	}
	return in, *mod, p
}

func argAfter(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

func callArgsContains(calls []testutil.Call, prefix string) bool {
	for _, c := range calls {
		if strings.HasPrefix(strings.Join(c.Args, " "), prefix) {
			return true
		}
	}
	return false
}

func TestNameToIDAndDefaultName(t *testing.T) {
	cases := map[string]string{
		"HomeAssistant":      "homeassistant",
		"Home Assistant":     "home-assistant",
		"  home  assistant ": "home-assistant",
		"My_HA -- 16":        "my-ha-16",
		"AB":                 "ab",
	}
	for name, want := range cases {
		got, err := NameToID(name)
		if err != nil || got != want {
			t.Errorf("NameToID(%q) = %q, %v; want %q, nil", name, got, err, want)
		}
	}
	for _, bad := range []string{"", " ", "a", "!", "---"} {
		if got, err := NameToID(bad); err == nil {
			t.Errorf("NameToID(%q) = %q, want error", bad, got)
		}
	}
	if got, _ := NameToID(strings.Repeat("a", 60)); len(got) != 32 {
		t.Errorf("long name id length = %d, want 32", len(got))
	}
	if got := DefaultName("/media/usb/HomeAssistant.iso"); got != "HomeAssistant" {
		t.Errorf("DefaultName = %q, want HomeAssistant", got)
	}
	if got := DefaultName("/media/usb/home_assistant-os 16.iso"); got != "Home Assistant-os 16" {
		t.Errorf("DefaultName = %q, want %q", got, "Home Assistant-os 16")
	}
}

func TestModuleConfigNormalized(t *testing.T) {
	cfg := DefaultModuleConfig()
	if cfg.MemoryMB != 2048 || cfg.CPUs != 2 || cfg.DiskGB != 16 {
		t.Fatalf("default config = %+v", cfg)
	}
	if len(cfg.HostForwards) != 1 || cfg.HostForwards[0] != 8123 {
		t.Fatalf("default host forwards = %v, want [8123]", cfg.HostForwards)
	}
	norm := ModuleConfig{MemoryMB: 1, CPUs: 99, DiskGB: 1, HostForwards: []int{0, 8123, 8123, 70000, 22}}.Normalized()
	if norm.MemoryMB != MinMemoryMB || norm.CPUs != MaxCPUs || norm.DiskGB != MinDiskGB {
		t.Errorf("clamped config = %+v", norm)
	}
	if got := norm.HostForwards; len(got) != 2 || got[0] != 8123 || got[1] != 22 {
		t.Errorf("normalized forwards = %v, want [8123 22]", got)
	}
	empty := ModuleConfig{HostForwards: []int{}}.Normalized()
	if len(empty.HostForwards) != 0 {
		t.Errorf("explicit empty forwards = %v, want none", empty.HostForwards)
	}
}

func TestBuildQEMUArgs(t *testing.T) {
	args := BuildQEMUArgs(QEMUArgs{
		ID: "homeassistant", ISO: "/state/image/HomeAssistant.iso", Disk: "/state/disk.qcow2",
		Socket: "/run/oldpc2cloud-vm-homeassistant/console.sock", MemoryMB: 2048, CPUs: 2,
		Accel: "kvm", Netdev: "user,id=net0,hostfwd=tcp:0.0.0.0:8123-:8123", MAC: "02:4f:43:01:02:03",
		OVMFCode: "/usr/share/OVMF/OVMF_CODE_4M.fd", OVMFVars: "/state/OVMF_VARS.fd",
	})
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"-machine q35", "-accel kvm", "-cpu host", "-smp 2", "-m 2048",
		"-drive if=pflash,format=raw,readonly=on,file=/usr/share/OVMF/OVMF_CODE_4M.fd",
		"-drive if=pflash,format=raw,file=/state/OVMF_VARS.fd",
		"-drive file=/state/image/HomeAssistant.iso,media=cdrom,readonly=on,format=raw",
		"-drive file=/state/disk.qcow2,if=virtio,format=qcow2",
		"-boot order=d,menu=off",
		"-netdev user,id=net0,hostfwd=tcp:0.0.0.0:8123-:8123",
		"-device virtio-net-pci,netdev=net0,mac=02:4f:43:01:02:03",
		"-display none", "-vga std",
		"-serial unix:/run/oldpc2cloud-vm-homeassistant/console.sock,server=on,wait=off",
		"-monitor none",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("QEMU args missing %q:\n%s", want, joined)
		}
	}
	if argAfter(args, "-cpu") != "host" {
		t.Errorf("-cpu = %q, want host for kvm", argAfter(args, "-cpu"))
	}
	tcg := BuildQEMUArgs(QEMUArgs{ID: "x", Accel: "tcg", CPUs: 1, MemoryMB: 512, Netdev: "user,id=net0"})
	if argAfter(tcg, "-cpu") != "max" || argAfter(tcg, "-accel") != "tcg" {
		t.Errorf("tcg args = %v", tcg)
	}
	if strings.Contains(strings.Join(tcg, " "), "pflash") {
		t.Errorf("tcg args without firmware contain pflash: %v", tcg)
	}
}

func writeSysNet(t *testing.T, dir, name, kind, operstate, carrier string) {
	t.Helper()
	iface := filepath.Join(dir, name)
	if err := os.MkdirAll(iface, 0o755); err != nil {
		t.Fatal(err)
	}
	switch kind {
	case "wifi":
		if err := os.MkdirAll(filepath.Join(iface, "wireless"), 0o755); err != nil {
			t.Fatal(err)
		}
	case "bridge":
		if err := os.MkdirAll(filepath.Join(iface, "bridge"), 0o755); err != nil {
			t.Fatal(err)
		}
	case "ethernet":
		if err := os.WriteFile(filepath.Join(iface, "type"), []byte("1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(iface, "operstate"), []byte(operstate+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(iface, "carrier"), []byte(carrier+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestListUplinksAndPlanNetwork(t *testing.T) {
	cfg := DefaultModuleConfig()

	// Ethernet and Wi-Fi connected: Ethernet is preferred and bridged (LAN).
	dir := t.TempDir()
	writeSysNet(t, dir, "lo", "", "unknown", "1")
	writeSysNet(t, dir, "eth0", "ethernet", "up", "1")
	writeSysNet(t, dir, "wlan0", "wifi", "up", "1")
	writeSysNet(t, dir, "docker0", "bridge", "up", "1")
	uplinks, err := ListUplinks(dir)
	if err != nil {
		t.Fatalf("ListUplinks: %v", err)
	}
	if len(uplinks) != 2 || uplinks[0].Name != "eth0" || uplinks[1].Name != "wlan0" {
		t.Fatalf("uplinks = %+v, want eth0 and wlan0", uplinks)
	}
	plan, err := PlanNetwork(uplinks, cfg, "homeassistant")
	if err != nil {
		t.Fatalf("PlanNetwork(eth+wifi): %v", err)
	}
	if plan.Mode != "lan" || plan.Uplink != "eth0" || plan.UplinkKind != "ethernet" || plan.MacvtapDev != MacvtapName("homeassistant") {
		t.Errorf("LAN plan = %+v", plan)
	}
	if len(plan.MacvtapDev) > 15 || !strings.HasPrefix(plan.MacvtapDev, "mvt") {
		t.Errorf("macvtap name %q is invalid", plan.MacvtapDev)
	}
	if mac := MACForID("homeassistant"); !strings.HasPrefix(mac, "02:4f:43:") || mac != MACForID("homeassistant") {
		t.Errorf("MACForID = %q, want stable local 02:4f:43 address", mac)
	}

	// A bridge is preferred over Ethernet.
	bridgePlan, err := PlanNetwork([]Uplink{
		{Name: "eth0", Kind: "ethernet", Up: true, Carrier: true},
		{Name: "br0", Kind: "bridge", Up: true, Carrier: true},
	}, cfg, "ha")
	if err != nil || bridgePlan.Mode != "lan" || bridgePlan.Uplink != "br0" {
		t.Errorf("bridge plan = %+v, err %v", bridgePlan, err)
	}

	// Only Wi-Fi: NAT with the configured host forwards.
	wifiDir := t.TempDir()
	writeSysNet(t, wifiDir, "wlan0", "wifi", "up", "1")
	writeSysNet(t, wifiDir, "eth0", "ethernet", "down", "0")
	wifiUplinks, err := ListUplinks(wifiDir)
	if err != nil {
		t.Fatal(err)
	}
	natPlan, err := PlanNetwork(wifiUplinks, cfg, "homeassistant")
	if err != nil {
		t.Fatalf("PlanNetwork(wifi): %v", err)
	}
	if natPlan.Mode != "nat" || natPlan.Uplink != "wlan0" || natPlan.UplinkKind != "wifi" {
		t.Errorf("NAT plan = %+v", natPlan)
	}
	if got := natPlan.HostForwards; len(got) != 1 || got[0] != 8123 {
		t.Errorf("NAT forwards = %v, want [8123]", got)
	}
	if got := natNetdev([]int{8123, 22, 8123}); got != "user,id=net0,hostfwd=tcp:0.0.0.0:8123-:8123,hostfwd=tcp:0.0.0.0:22-:22" {
		t.Errorf("natNetdev = %q", got)
	}

	// Nothing connected: the VM cannot be started.
	if _, err := PlanNetwork([]Uplink{{Name: "eth0", Kind: "ethernet", Up: false, Carrier: false}}, cfg, "ha"); err == nil {
		t.Error("PlanNetwork without a connection did not fail")
	}
	if _, err := PlanNetwork(nil, cfg, "ha"); err == nil {
		t.Error("PlanNetwork with no uplinks did not fail")
	}
}

func TestInstallISOCreatesVMModuleAndEnablesIt(t *testing.T) {
	runner := &testutil.FakeRunner{}
	in, mod, p := installTestModule(t, runner)
	_ = in
	if mod.ID != "homeassistant" || mod.Name != "HomeAssistant" {
		t.Errorf("module = %s / %s, want homeassistant / HomeAssistant", mod.ID, mod.Name)
	}
	if !mod.IsVM() || mod.VM.ISO != "image/HomeAssistant.iso" || mod.VM.WebPort != 8123 {
		t.Fatalf("VM info = %+v", mod.VM)
	}
	if !mod.UnitInstalled || mod.Unit != "oldpc2cloud-module-homeassistant.service" {
		t.Errorf("unit = %q, installed=%v", mod.Unit, mod.UnitInstalled)
	}
	stateDir := filepath.Join(p.ModuleStateDir(), "homeassistant")
	for _, path := range []string{
		filepath.Join(p.ModulesDir(), "homeassistant", "module.json"),
		filepath.Join(p.ModulesDir(), "homeassistant", "vm.json"),
		filepath.Join(p.ModulesDir(), "homeassistant", "defaults.json"),
		mod.UnitPath,
		filepath.Join(stateDir, "image", "HomeAssistant.iso"),
		filepath.Join(stateDir, "config.json"),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("installed file %s missing: %v", path, err)
		}
	}
	unitData, err := os.ReadFile(mod.UnitPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"ExecStart=/usr/bin/oldpc2cloud vm-run homeassistant",
		"RuntimeDirectory=oldpc2cloud-vm-homeassistant",
		"Restart=on-failure",
	} {
		if !strings.Contains(string(unitData), want) {
			t.Errorf("unit missing %q:\n%s", want, unitData)
		}
	}
	isoInfo, _ := os.Stat(filepath.Join(stateDir, "image", "HomeAssistant.iso"))
	if isoInfo == nil || isoInfo.Size() != 128<<10 {
		t.Errorf("ISO copy = %v, want 128 KiB", isoInfo)
	}
	cfg, err := LoadModuleConfig(filepath.Join(stateDir, "config.json"))
	if err != nil || cfg.MemoryMB != 2048 || cfg.CPUs != 2 || cfg.DiskGB != 16 {
		t.Errorf("config.json = %+v, err %v", cfg, err)
	}

	systemctl := runner.CallsNamed("systemctl")
	if !callArgsContains(systemctl, "daemon-reload") {
		t.Errorf("daemon-reload not called: %+v", systemctl)
	}
	if !callArgsContains(systemctl, "enable oldpc2cloud-module-homeassistant.service") {
		t.Errorf("enable not called: %+v", systemctl)
	}
	if callArgsContains(systemctl, "start oldpc2cloud-module-homeassistant.service") {
		t.Errorf("module was started during install: %+v", systemctl)
	}

	// The installed directory scans as a valid VM module.
	mgr := modules.NewManager(runner, p, "0.1.0", 5)
	mods, issues := mgr.Scan()
	if len(issues) != 0 || len(mods) != 1 || !mods[0].IsVM() {
		t.Fatalf("Scan after install = %+v, issues %v", mods, issues)
	}

	// A second module with the same name is rejected.
	iso := filepath.Join(p.StateDir(), "import", "HomeAssistant.iso")
	if _, err := in.InstallISO(context.Background(), iso, "HomeAssistant"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("duplicate install error = %v, want already exists", err)
	}
	// Invalid image files are rejected before anything is written.
	bad := filepath.Join(p.StateDir(), "import", "broken.iso")
	if err := os.WriteFile(bad, []byte("not an iso"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := in.InstallISO(context.Background(), bad, "Broken"); err == nil {
		t.Error("InstallISO accepted a file that is not an ISO image")
	}
	if _, err := os.Stat(filepath.Join(p.ModulesDir(), "broken")); !os.IsNotExist(err) {
		t.Errorf("failed install left a module directory behind: %v", err)
	}
}

func TestInstallISORollsBackWhenEnableFails(t *testing.T) {
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if name == "systemctl" && len(args) > 0 && args[0] == "enable" {
			return "", errors.New("systemd refused the unit")
		}
		return "", nil
	}}
	p := paths.New(t.TempDir())
	iso := filepath.Join(p.StateDir(), "import", "HomeAssistant.iso")
	writeTestISO(t, iso, 128<<10)
	mgr := modules.NewManager(runner, p, "0.1.0", 5)
	in := &Installer{Runner: runner, Paths: p, Modules: mgr, AppVersion: "0.1.0", FreeBytes: func(string) (uint64, bool) { return 1 << 40, true }}
	if _, err := in.InstallISO(context.Background(), iso, "HomeAssistant"); err == nil || !strings.Contains(err.Error(), "enable") {
		t.Fatalf("InstallISO error = %v, want enable failure", err)
	}
	for _, path := range []string{
		filepath.Join(p.ModulesDir(), "homeassistant"),
		filepath.Join(p.ModuleStateDir(), "homeassistant"),
		p.ModuleUnitFile("homeassistant"),
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("rollback left %s behind (err %v)", path, err)
		}
	}
}

func TestRunVMUsesNATWithPortForwards(t *testing.T) {
	runner := &testutil.FakeRunner{}
	_, mod, p := installTestModule(t, runner)
	stateDir := filepath.Join(p.ModuleStateDir(), "homeassistant")

	cfg := DefaultModuleConfig()
	cfg.HostForwards = []int{8123, 8124}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "config.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}

	var gotArgs []string
	var extraCount int
	var runtimeWhileRunning *RuntimeInfo
	fixedNow := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	deps := Deps{
		Paths:  p,
		Runner: runner,
		HasKVM: func() bool { return false },
		FindFirmware: func() (string, string, bool) {
			return "", "", false
		},
		ListUplinks: func() ([]Uplink, error) {
			return []Uplink{{Name: "wlan0", Kind: "wifi", Up: true, Carrier: true}}, nil
		},
		Exec: func(ctx context.Context, name string, args []string, extra []*os.File, stdout, stderr io.Writer) error {
			gotArgs = append([]string(nil), args...)
			extraCount = len(extra)
			rt, err := ReadRuntime(stateDir)
			if err != nil {
				return err
			}
			runtimeWhileRunning = rt
			return nil
		},
		Stdout: io.Discard, Stderr: io.Discard,
		Now: func() time.Time { return fixedNow },
	}
	if err := RunVM(context.Background(), deps, mod); err != nil {
		t.Fatalf("RunVM: %v", err)
	}
	if extraCount != 0 {
		t.Errorf("NAT run passed %d extra files, want 0", extraCount)
	}
	if got := argAfter(gotArgs, "-netdev"); got != "user,id=net0,hostfwd=tcp:0.0.0.0:8123-:8123,hostfwd=tcp:0.0.0.0:8124-:8124" {
		t.Errorf("-netdev = %q", got)
	}
	if argAfter(gotArgs, "-accel") != "tcg" || argAfter(gotArgs, "-cpu") != "max" {
		t.Errorf("accel/cpu = %q/%q, want tcg/max without KVM", argAfter(gotArgs, "-accel"), argAfter(gotArgs, "-cpu"))
	}
	if argAfter(gotArgs, "-m") != "2048" || argAfter(gotArgs, "-smp") != "2" {
		t.Errorf("memory/cpus = %q/%q", argAfter(gotArgs, "-m"), argAfter(gotArgs, "-smp"))
	}
	if strings.Contains(strings.Join(gotArgs, " "), "pflash") {
		t.Error("pflash firmware used without firmware files")
	}
	if runtimeWhileRunning == nil {
		t.Fatal("runtime.json was not written while the VM was running")
	}
	if runtimeWhileRunning.Mode != "nat" || runtimeWhileRunning.Uplink != "wlan0" || runtimeWhileRunning.WebPort != 8123 ||
		len(runtimeWhileRunning.HostForwards) != 2 || runtimeWhileRunning.StartedAt != fixedNow {
		t.Errorf("runtime info = %+v", runtimeWhileRunning)
	}
	if _, err := os.Stat(RuntimeFile(stateDir)); !os.IsNotExist(err) {
		t.Errorf("runtime.json was not removed after the VM stopped: %v", err)
	}
	disk := filepath.Join(stateDir, "disk.qcow2")
	if !callArgsContains(runner.CallsNamed("qemu-img"), "create -f qcow2 "+disk+" 16G") {
		t.Errorf("qemu-img calls = %+v", runner.CallsNamed("qemu-img"))
	}
}

func TestRunVMBridgesViaMacvtapAndUsesUEFI(t *testing.T) {
	runner := &testutil.FakeRunner{}
	_, mod, p := installTestModule(t, runner)
	stateDir := filepath.Join(p.ModuleStateDir(), "homeassistant")
	sysNet := t.TempDir()
	mvt := MacvtapName(mod.ID)
	if err := os.MkdirAll(filepath.Join(sysNet, mvt), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sysNet, mvt, "ifindex"), []byte("42\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fwDir := t.TempDir()
	fwCode := filepath.Join(fwDir, "OVMF_CODE_4M.fd")
	fwVars := filepath.Join(fwDir, "OVMF_VARS_4M.fd")
	if err := os.WriteFile(fwCode, []byte("code"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fwVars, []byte("vars-base"), 0o644); err != nil {
		t.Fatal(err)
	}

	var gotArgs []string
	var gotExtra []*os.File
	var runtimeWhileRunning *RuntimeInfo
	openedTap := 0
	deps := Deps{
		Paths:     p,
		Runner:    runner,
		SysNetDir: sysNet,
		HasKVM:    func() bool { return true },
		FindFirmware: func() (string, string, bool) {
			return fwCode, fwVars, true
		},
		ListUplinks: func() ([]Uplink, error) {
			return []Uplink{{Name: "eth0", Kind: "ethernet", Up: true, Carrier: true}}, nil
		},
		OpenTap: func(ifindex int) (*os.File, error) {
			openedTap = ifindex
			return os.CreateTemp(t.TempDir(), "tap")
		},
		Exec: func(ctx context.Context, name string, args []string, extra []*os.File, stdout, stderr io.Writer) error {
			gotArgs = append([]string(nil), args...)
			gotExtra = append([]*os.File(nil), extra...)
			rt, err := ReadRuntime(stateDir)
			if err != nil {
				return err
			}
			runtimeWhileRunning = rt
			return nil
		},
		Stdout: io.Discard, Stderr: io.Discard,
	}
	if err := RunVM(context.Background(), deps, mod); err != nil {
		t.Fatalf("RunVM: %v", err)
	}
	if openedTap != 42 {
		t.Errorf("OpenTap called with ifindex %d, want 42", openedTap)
	}
	if len(gotExtra) != 1 {
		t.Fatalf("LAN run passed %d extra files, want the macvtap fd", len(gotExtra))
	}
	if got := argAfter(gotArgs, "-netdev"); got != "tap,fd=3,id=net0" {
		t.Errorf("-netdev = %q, want tap,fd=3,id=net0", got)
	}
	if argAfter(gotArgs, "-accel") != "kvm" || argAfter(gotArgs, "-cpu") != "host" {
		t.Errorf("accel/cpu = %q/%q, want kvm/host", argAfter(gotArgs, "-accel"), argAfter(gotArgs, "-cpu"))
	}
	joined := strings.Join(gotArgs, " ")
	if !strings.Contains(joined, "if=pflash,format=raw,readonly=on,file="+fwCode) {
		t.Errorf("OVMF code not passed: %s", joined)
	}
	userVars := filepath.Join(stateDir, "OVMF_VARS.fd")
	if !strings.Contains(joined, "if=pflash,format=raw,file="+userVars) {
		t.Errorf("OVMF user vars not passed: %s", joined)
	}
	if data, err := os.ReadFile(userVars); err != nil || string(data) != "vars-base" {
		t.Errorf("OVMF_VARS.fd copy = %q, err %v; want vars-base", data, err)
	}
	if runtimeWhileRunning == nil || runtimeWhileRunning.Mode != "lan" || runtimeWhileRunning.BridgeDev != mvt || runtimeWhileRunning.Uplink != "eth0" {
		t.Errorf("runtime info = %+v", runtimeWhileRunning)
	}
	if !callArgsContains(runner.CallsNamed("ip"), "link add link eth0 name "+mvt+" type macvtap mode bridge") {
		t.Errorf("ip calls = %+v", runner.CallsNamed("ip"))
	}
	if !callArgsContains(runner.CallsNamed("ip"), "link set dev "+mvt+" address "+MACForID(mod.ID)) {
		t.Errorf("macvtap device did not get the VM MAC address: %+v", runner.CallsNamed("ip"))
	}
	if !callArgsContains(runner.CallsNamed("ip"), "link del "+mvt) {
		t.Errorf("macvtap device was not removed after the VM stopped: %+v", runner.CallsNamed("ip"))
	}
}

func TestBuildQEMUArgsBootDiskAndMonitor(t *testing.T) {
	args := BuildQEMUArgs(QEMUArgs{
		ID: "homeassistant", ISO: "/state/image/ha.iso", Disk: "/state/disk.qcow2", Socket: "/run/vm/console.sock",
		MemoryMB: 2048, CPUs: 2, Accel: "kvm", Netdev: "user,id=net0", MAC: "02:4f:43:01:02:03",
		Boot: "disk", Monitor: "/run/vm/monitor.sock",
	})
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "media=cdrom") || strings.Contains(joined, "/state/image/ha.iso") {
		t.Errorf("disk boot attaches an ISO: %s", joined)
	}
	if argAfter(args, "-boot") != "order=c,menu=off" {
		t.Errorf("-boot = %q, want order=c,menu=off", argAfter(args, "-boot"))
	}
	if argAfter(args, "-monitor") != "unix:/run/vm/monitor.sock,server=on,wait=off" {
		t.Errorf("-monitor = %q", argAfter(args, "-monitor"))
	}
	if got := argAfter(BuildQEMUArgs(QEMUArgs{ID: "x", Accel: "tcg", CPUs: 1, MemoryMB: 512, Netdev: "user,id=net0"}), "-monitor"); got != "none" {
		t.Errorf("-monitor without socket = %q, want none", got)
	}
}

func TestMonitorSocketAndPowerdown(t *testing.T) {
	args := []string{"-serial", "unix:/run/vm/console.sock,server=on,wait=off", "-monitor", "unix:/run/vm/monitor.sock,server=on,wait=off"}
	if got := monitorSocket(args); got != "/run/vm/monitor.sock" {
		t.Errorf("monitorSocket = %q, want /run/vm/monitor.sock", got)
	}
	if got := monitorSocket([]string{"-monitor", "none"}); got != "" {
		t.Errorf("monitorSocket(none) = %q, want empty", got)
	}

	sock := filepath.Join(t.TempDir(), "monitor.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("unix sockets are not available: %v", err)
	}
	defer ln.Close()
	lines := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var buf [64]byte
		n, _ := conn.Read(buf[:])
		lines <- string(buf[:n])
	}()
	if !requestPowerdown(sock) {
		t.Fatal("requestPowerdown returned false")
	}
	select {
	case got := <-lines:
		if !strings.Contains(got, "system_powerdown") {
			t.Errorf("monitor received %q, want system_powerdown", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("monitor did not receive the powerdown command")
	}
	if requestPowerdown(filepath.Join(t.TempDir(), "missing.sock")) {
		t.Error("requestPowerdown to a missing socket returned true")
	}
}

func TestRunVMFallsBackToNATWhenMacvtapFails(t *testing.T) {
	runner := &testutil.FakeRunner{}
	_, mod, p := installTestModule(t, runner)
	runner.Handler = func(name string, args []string, input []byte) (string, error) {
		if name == "ip" && len(args) >= 3 && args[0] == "link" && args[2] == "add" {
			return "", errors.New("macvtap is not supported")
		}
		return "", nil
	}
	stateDir := filepath.Join(p.ModuleStateDir(), "homeassistant")
	var gotArgs []string
	var runtimeWhileRunning *RuntimeInfo
	deps := Deps{
		Paths:  p,
		Runner: runner,
		HasKVM: func() bool { return false },
		FindFirmware: func() (string, string, bool) {
			return "", "", false
		},
		ListUplinks: func() ([]Uplink, error) {
			return []Uplink{{Name: "eth0", Kind: "ethernet", Up: true, Carrier: true}}, nil
		},
		Exec: func(ctx context.Context, name string, args []string, extra []*os.File, stdout, stderr io.Writer) error {
			gotArgs = append([]string(nil), args...)
			rt, err := ReadRuntime(stateDir)
			if err != nil {
				return err
			}
			runtimeWhileRunning = rt
			return nil
		},
		Stdout: io.Discard, Stderr: io.Discard,
	}
	if err := RunVM(context.Background(), deps, mod); err != nil {
		t.Fatalf("RunVM: %v", err)
	}
	if got := argAfter(gotArgs, "-netdev"); got != "user,id=net0,hostfwd=tcp:0.0.0.0:8123-:8123" {
		t.Errorf("-netdev = %q, want NAT fallback with port 8123", got)
	}
	if runtimeWhileRunning == nil || runtimeWhileRunning.Mode != "nat" {
		t.Errorf("runtime info = %+v, want nat fallback", runtimeWhileRunning)
	}
}

func TestRunVMRejectsMissingISOAndMissingUplink(t *testing.T) {
	runner := &testutil.FakeRunner{}
	_, mod, p := installTestModule(t, runner)
	stateDir := filepath.Join(p.ModuleStateDir(), "homeassistant")
	iso := filepath.Join(stateDir, "image", "HomeAssistant.iso")
	if err := os.Remove(iso); err != nil {
		t.Fatal(err)
	}
	noUplink := Deps{
		Paths: p, Runner: runner,
		HasKVM:       func() bool { return false },
		FindFirmware: func() (string, string, bool) { return "", "", false },
		ListUplinks:  func() ([]Uplink, error) { return nil, nil },
		Exec: func(context.Context, string, []string, []*os.File, io.Writer, io.Writer) error {
			t.Error("QEMU was started without an ISO image")
			return nil
		},
	}
	if err := RunVM(context.Background(), noUplink, mod); err == nil || !strings.Contains(err.Error(), "ISO") {
		t.Errorf("RunVM without ISO error = %v, want ISO error", err)
	}
	writeTestISO(t, iso, 128<<10)
	if err := RunVM(context.Background(), noUplink, mod); err == nil || !strings.Contains(err.Error(), "network") {
		t.Errorf("RunVM without uplink error = %v, want network error", err)
	}
	if _, err := os.Stat(RuntimeFile(stateDir)); !os.IsNotExist(err) {
		t.Errorf("runtime.json left behind after failed start: %v", err)
	}
	nonVM := mod
	nonVM.VM = nil
	if err := RunVM(context.Background(), noUplink, nonVM); err == nil {
		t.Error("RunVM accepted a module without vm.json")
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestAttachConsoleCopiesDataAndExitsOnCtrlBracket(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "console.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("unix sockets are not available: %v", err)
	}
	defer ln.Close()

	received := make(chan string, 1)
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("boot ok\r\n"))
		buf := make([]byte, 5)
		if _, err := io.ReadFull(conn, buf); err == nil {
			received <- string(buf)
		}
	}()

	var out syncBuffer
	in := bytes.NewReader(append([]byte("abcde"), ConsoleExitByte))
	if err := AttachConsole(context.Background(), sock, in, &out, ConsoleExitByte); err != nil {
		t.Fatalf("AttachConsole: %v", err)
	}
	select {
	case got := <-received:
		if got != "abcde" {
			t.Errorf("server received %q, want abcde (the exit key must not be sent)", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server did not receive the typed input")
	}
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(out.String(), "boot ok") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !strings.Contains(out.String(), "boot ok") {
		t.Errorf("console output = %q, want boot ok", out.String())
	}
	<-serverDone

	if err := AttachConsole(context.Background(), filepath.Join(t.TempDir(), "missing.sock"), bytes.NewReader(nil), io.Discard, ConsoleExitByte); err == nil {
		t.Error("AttachConsole to a missing socket did not fail")
	}
	if err := AttachConsole(context.Background(), sock, nil, io.Discard, ConsoleExitByte); err == nil {
		t.Error("AttachConsole without input did not fail")
	}
}
