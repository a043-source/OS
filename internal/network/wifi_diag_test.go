package network

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/testutil"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareWifiWithoutHardwareRunsNoCommands(t *testing.T) {
	runner := &testutil.FakeRunner{}
	p := paths.New(t.TempDir())
	svc := NewService(runner, p, 5)

	diag := svc.PrepareWifi(context.Background())
	if diag.USBAdapter || len(diag.KernelIfaces) != 0 {
		t.Fatalf("diagnostic = %+v, want no hardware", diag)
	}
	if len(runner.Calls()) != 0 {
		t.Fatalf("no hardware caused host commands: %+v", runner.Calls())
	}
	if diag.ModuleLoaded || diag.NMReachable || diag.NMWifi {
		t.Fatalf("diagnostic = %+v, want empty runtime state", diag)
	}
}

func TestPrepareWifiLoadsDriverUnblocksAndEnablesRadio(t *testing.T) {
	p := paths.New(t.TempDir())
	// TP-Link Archer T2U Plus on USB, driver module not loaded yet.
	writeTestFile(t, p.Host("/sys/bus/usb/devices/1-2/idVendor"), "2357\n")
	writeTestFile(t, p.Host("/sys/bus/usb/devices/1-2/idProduct"), "0120\n")
	// Kernel module, alias data and firmware are present on disk.
	writeTestFile(t, p.Host("/lib/modules/7.3.4+deb13-amd64/modules.alias"),
		"alias usb:v2357p0120d*dc*dsc*dp*icFFiscFFipFFin* rtw88_8821au\n")
	writeTestFile(t, p.Host("/lib/modules/7.3.4+deb13-amd64/kernel/drivers/net/wireless/realtek/rtw88/rtw88_8821au.ko.xz"), "")
	writeTestFile(t, p.Host("/lib/firmware/rtw88/rtw8821a_fw.bin"), "fw")
	// Wi-Fi is soft-blocked by rfkill.
	writeTestFile(t, p.Host("/sys/class/rfkill/rfkill0/type"), "wlan\n")
	writeTestFile(t, p.Host("/sys/class/rfkill/rfkill0/soft"), "1\n")
	writeTestFile(t, p.Host("/sys/class/rfkill/rfkill0/hard"), "0\n")

	var commands []string
	radioOn := false
	loaded := false
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		joined := name + " " + strings.Join(args, " ")
		commands = append(commands, joined)
		switch joined {
		case "modprobe rtw88_8821au":
			loaded = true
			// A successful probe creates the module dir and a wlan netdev.
			writeTestFile(t, p.Host("/sys/module/rtw88_8821au/initstate"), "live\n")
			if err := os.MkdirAll(p.Host("/sys/class/net/wlan0/phy80211"), 0o755); err != nil {
				t.Fatal(err)
			}
			return "", nil
		case "rfkill unblock wifi":
			writeTestFile(t, p.Host("/sys/class/rfkill/rfkill0/soft"), "0\n")
			return "", nil
		case "nmcli general status":
			return "connected", nil
		case "nmcli radio wifi":
			if radioOn {
				return "enabled", nil
			}
			return "disabled", nil
		case "nmcli radio wifi on":
			radioOn = true
			return "", nil
		case "nmcli --terse --fields DEVICE,TYPE device status":
			if radioOn && loaded {
				return "wlan0:wifi\n", nil
			}
			return "", nil
		}
		return "", nil
	}}
	svc := NewService(runner, p, 5)
	diag := svc.PrepareWifi(context.Background())

	if !diag.USBAdapter || strings.Join(diag.USBIDs, ",") != "2357:0120" || diag.USBDevice != "1-2" {
		t.Errorf("USB facts = %+v", diag)
	}
	if diag.USBDriver != "rtw88_8821au" {
		// No sysfs driver symlink in the fake tree; real kernels bind it.
		if diag.USBDriver != "" {
			t.Errorf("USBDriver = %q", diag.USBDriver)
		}
	}
	if !diag.ModuleLoaded || !diag.ModulePresent || !diag.FirmwarePresent {
		t.Errorf("module/firmware facts = %+v", diag)
	}
	if strings.Join(diag.KernelIfaces, ",") != "wlan0" || !diag.NMReachable || !diag.NMWifi || diag.Radio != "enabled" {
		t.Errorf("runtime facts = %+v", diag)
	}
	wantActions := "modprobe,rfkill unblock,radio on"
	if strings.Join(diag.Actions, ",") != wantActions {
		t.Errorf("actions = %v, want %s", diag.Actions, wantActions)
	}
	for _, want := range []string{"modprobe rtw88_8821au", "rfkill unblock wifi", "nmcli radio wifi on"} {
		found := false
		for _, got := range commands {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing command %q in %v", want, commands)
		}
	}
	data, err := os.ReadFile(filepath.Join(p.StateDir(), "wifi-diag.log"))
	if err != nil || !strings.Contains(string(data), "usb_adapter=true") {
		t.Errorf("wifi-diag.log = %q, %v", data, err)
	}
}

func TestPrepareWifiLeavesRadioOffWhenNetworkManagerListsWifi(t *testing.T) {
	p := paths.New(t.TempDir())
	if err := os.MkdirAll(p.Host("/sys/class/net/wlan0/phy80211"), 0o755); err != nil {
		t.Fatal(err)
	}
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		joined := name + " " + strings.Join(args, " ")
		switch joined {
		case "nmcli general status":
			return "connected", nil
		case "nmcli --terse --fields DEVICE,TYPE device status":
			return "wlan0:wifi\n", nil
		case "nmcli radio wifi":
			return "disabled", nil
		}
		return "", nil
	}}
	svc := NewService(runner, p, 5)
	diag := svc.PrepareWifi(context.Background())
	if !diag.NMReachable || !diag.NMWifi || diag.Radio != "disabled" {
		t.Fatalf("diagnostic = %+v", diag)
	}
	for _, call := range runner.Calls() {
		if call.Name+" "+strings.Join(call.Args, " ") == "nmcli radio wifi on" {
			t.Fatal("PrepareWifi enabled the radio although NetworkManager already listed a Wi-Fi device")
		}
	}
	if len(diag.Actions) != 0 {
		t.Errorf("actions = %v, want none", diag.Actions)
	}
}
