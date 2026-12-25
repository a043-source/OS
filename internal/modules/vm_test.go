package modules

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/testutil"
)

func TestVMDescriptorIsLoadedAndValidated(t *testing.T) {
	p := paths.New(t.TempDir())
	mgr := NewManager(&testutil.FakeRunner{}, p, "0.1.0", 5)
	writeModule(t, p, "homeassistant", manifestFor("homeassistant", "Home Assistant", "1.0.0"), map[string]string{
		"vm.json": `{"iso":"image/HomeAssistant.iso","web_port":8123}`,
	})
	mods, issues := mgr.Scan()
	if len(issues) != 0 || len(mods) != 1 {
		t.Fatalf("Scan() = %d modules, issues %v; want 1 module and no issues", len(mods), issues)
	}
	if !mods[0].IsVM() {
		t.Fatal("module with a valid vm.json is not marked as VM module")
	}
	if mods[0].VM.ISO != "image/HomeAssistant.iso" || mods[0].VM.WebPort != 8123 {
		t.Fatalf("VM info = %+v, want iso image/HomeAssistant.iso and port 8123", mods[0].VM)
	}

	// A module without vm.json stays a normal module.
	writeModule(t, p, "file-server", manifestFor("file-server", "File Server", "1.0.0"), nil)
	mods, _ = mgr.Scan()
	for _, mod := range mods {
		if mod.ID == "file-server" && mod.IsVM() {
			t.Fatal("module without vm.json was marked as VM module")
		}
	}

	bad := map[string]string{
		"parent path":   `{"iso":"../outside.iso"}`,
		"absolute path": `{"iso":"/var/lib/oldpc2cloud/x.iso"}`,
		"dirty path":    `{"iso":"image/../x.iso"}`,
		"missing iso":   `{"web_port":8123}`,
		"port too high": `{"iso":"image/x.iso","web_port":70000}`,
		"negative port": `{"iso":"image/x.iso","web_port":-1}`,
		"unknown field": `{"iso":"image/x.iso","extra":true}`,
		"broken json":   `{`,
	}
	dir := filepath.Join(p.ModulesDir(), "bad-vm")
	for name, content := range bad {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeModule(t, p, "bad-vm", manifestFor("bad-vm", "Bad VM", "1.0.0"), map[string]string{"vm.json": content})
		mods, issues := mgr.Scan()
		found := false
		for _, mod := range mods {
			if mod.ID == "bad-vm" {
				found = true
			}
		}
		if found {
			t.Errorf("%s: invalid vm.json was accepted", name)
		}
		if len(issues) == 0 || !strings.Contains(issues[len(issues)-1].Error(), "vm.json") {
			t.Errorf("%s: Scan issues = %v, want a vm.json error", name, issues)
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}

	if err := ValidateVMInfo(nil); err == nil {
		t.Error("ValidateVMInfo(nil) = nil, want error")
	}
	if err := ValidateVMInfo(&VMInfo{ISO: "image/appliance.iso"}); err != nil {
		t.Errorf("ValidateVMInfo(valid) = %v, want nil", err)
	}
}

func TestEnableReloadsSystemdAndEnablesUnit(t *testing.T) {
	p := paths.New(t.TempDir())
	runner := &testutil.FakeRunner{}
	mgr := NewManager(runner, p, "0.1.0", 5)
	writeModule(t, p, "vm-one", manifestFor("vm-one", "VM One", "1.0.0"), map[string]string{
		"vm.json": `{"iso":"image/vm-one.iso"}`,
	})
	mods, issues := mgr.Scan()
	if len(issues) != 0 || len(mods) != 1 {
		t.Fatalf("Scan() = %v, issues %v", mods, issues)
	}
	if err := mgr.Enable(context.Background(), mods[0]); err == nil {
		t.Fatal("Enable without a service unit did not fail")
	}
	if calls := runner.CallsNamed("systemctl"); len(calls) != 0 {
		t.Fatalf("Enable without a unit ran systemctl: %+v", calls)
	}

	installUnit(t, p, "vm-one")
	mods, _ = mgr.Scan()
	if !mods[0].UnitInstalled {
		t.Fatal("unit file was not detected")
	}
	if err := mgr.Enable(context.Background(), mods[0]); err != nil {
		t.Fatalf("Enable failed: %v", err)
	}
	calls := runner.CallsNamed("systemctl")
	if len(calls) != 2 {
		t.Fatalf("systemctl calls = %+v, want daemon-reload and enable", calls)
	}
	if got := strings.Join(calls[0].Args, " "); got != "daemon-reload" {
		t.Errorf("first systemctl call = %q, want daemon-reload", got)
	}
	if got := strings.Join(calls[1].Args, " "); got != "enable oldpc2cloud-module-vm-one.service" {
		t.Errorf("second systemctl call = %q, want enable unit (without start)", got)
	}
}
