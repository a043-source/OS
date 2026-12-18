package network

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"oldpc2cloud/internal/sysrun"
)

const (
	// wifiUSBDriver is the in-kernel driver for RTL8811AU/RTL8821AU USB
	// adapters such as the TP-Link Archer T2U Plus (USB ID 2357:0120).
	wifiUSBDriver = "rtw88_8821au"
	wifiFirmware  = "rtw88/rtw8821a_fw.bin"
)

// WifiDiagnostic is a snapshot of the real Wi-Fi hardware, driver, firmware
// and NetworkManager state. It explains why no Wi-Fi adapter is listed and
// which automatic repair steps OldPC2Cloud tried.
type WifiDiagnostic struct {
	Kernel          string
	USBAdapter      bool
	USBIDs          []string
	USBDriver       string
	USBDevice       string
	USBInterface    string
	ModuleLoaded    bool
	ModulePresent   bool
	FirmwarePresent bool
	KernelIfaces    []string
	NMReachable     bool
	NMWifi          bool
	Radio           string
	SoftBlocked     bool
	HardBlocked     bool
	KernelLog       string
	Actions         []string
}

func readTrimmed(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// rtw88USBIDs reads the USB IDs that the installed rtw88_8821au module claims
// from modules.alias, so diagnostics also work for other RTL8811AU/8821AU
// sticks. 2357:0120 (TP-Link Archer T2U Plus) is always included as fallback.
func (s *Service) rtw88USBIDs() map[string]bool {
	ids := map[string]bool{"2357:0120": true}
	for _, base := range []string{"/lib/modules", "/usr/lib/modules"} {
		matches, _ := filepath.Glob(filepath.Join(s.Paths.Host(base), "*", "modules.alias"))
		for _, file := range matches {
			data, err := os.ReadFile(file)
			if err != nil {
				continue
			}
			for _, line := range strings.Split(string(data), "\n") {
				fields := strings.Fields(line)
				if len(fields) < 3 || fields[0] != "alias" || fields[len(fields)-1] != wifiUSBDriver {
					continue
				}
				tok := fields[1]
				if !strings.HasPrefix(tok, "usb:v") {
					continue
				}
				rest := tok[len("usb:v"):]
				p := strings.IndexByte(rest, 'p')
				if p != 4 {
					continue
				}
				afterP := rest[p+1:]
				d := strings.IndexByte(afterP, 'd')
				if d != 4 {
					continue
				}
				ids[strings.ToLower(rest[:4])+":"+strings.ToLower(afterP[:4])] = true
			}
		}
	}
	return ids
}

// scanWifiUSB looks for USB devices that match the rtw88_8821au alias list.
func (s *Service) scanWifiUSB(ids map[string]bool) (found bool, list []string, driver, device, iface string) {
	base := s.Paths.Host("/sys/bus/usb/devices")
	entries, err := os.ReadDir(base)
	if err != nil {
		return false, nil, "", "", ""
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if strings.Contains(name, ":") {
			continue // interface, not a USB device
		}
		devDir := filepath.Join(base, name)
		vid := strings.ToLower(readTrimmed(filepath.Join(devDir, "idVendor")))
		pid := strings.ToLower(readTrimmed(filepath.Join(devDir, "idProduct")))
		if len(vid) != 4 || len(pid) != 4 {
			continue
		}
		key := vid + ":" + pid
		if !ids[key] {
			continue
		}
		found = true
		if !seen[key] {
			seen[key] = true
			list = append(list, key)
		}
		if device == "" {
			device = name
		}
		ifaces, _ := filepath.Glob(filepath.Join(base, name+":*"))
		sort.Strings(ifaces)
		for _, idir := range ifaces {
			iname := filepath.Base(idir)
			if iface == "" {
				iface = iname
			}
			if driver == "" {
				if link, err := os.Readlink(filepath.Join(idir, "driver")); err == nil {
					driver = filepath.Base(link)
				}
			}
		}
	}
	sort.Strings(list)
	return found, list, driver, device, iface
}

func (s *Service) wifiModulePresent() bool {
	for _, base := range []string{"/lib/modules", "/usr/lib/modules"} {
		matches, _ := filepath.Glob(filepath.Join(s.Paths.Host(base), "*", "kernel", "drivers", "net", "wireless", "realtek", "rtw88", wifiUSBDriver+".ko*"))
		if len(matches) > 0 {
			return true
		}
	}
	return false
}

func (s *Service) wifiFirmwarePresent() bool {
	for _, rel := range []string{"/lib/firmware/", "/usr/lib/firmware/"} {
		if pathExists(s.Paths.Host(rel + wifiFirmware)) {
			return true
		}
	}
	return false
}

// kernelWifiInterfaces lists netdevs that the kernel already created for
// Wi-Fi hardware, independent of NetworkManager.
func (s *Service) kernelWifiInterfaces() []string {
	base := s.Paths.Host("/sys/class/net")
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	var out []string
	for _, entry := range entries {
		name := entry.Name()
		if name == "lo" {
			continue
		}
		dir := filepath.Join(base, name)
		if pathExists(filepath.Join(dir, "wireless")) || pathExists(filepath.Join(dir, "phy80211")) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func (s *Service) rfkillWifiState() (soft, hard bool) {
	dirs, _ := filepath.Glob(filepath.Join(s.Paths.Host("/sys/class/rfkill"), "rfkill*"))
	for _, dir := range dirs {
		if readTrimmed(filepath.Join(dir, "type")) != "wlan" {
			continue
		}
		if readTrimmed(filepath.Join(dir, "soft")) == "1" {
			soft = true
		}
		if readTrimmed(filepath.Join(dir, "hard")) == "1" {
			hard = true
		}
	}
	return soft, hard
}

// wifiFacts reads the current hardware, module and firmware state from sysfs
// and the filesystem without changing anything.
func (s *Service) wifiFacts() WifiDiagnostic {
	ids := s.rtw88USBIDs()
	found, usbIDs, usbDriver, usbDevice, usbIface := s.scanWifiUSB(ids)
	d := WifiDiagnostic{
		Kernel:          readTrimmed(s.Paths.Host("/proc/sys/kernel/osrelease")),
		USBAdapter:      found,
		USBIDs:          usbIDs,
		USBDriver:       usbDriver,
		USBDevice:       usbDevice,
		USBInterface:    usbIface,
		ModuleLoaded:    pathExists(s.Paths.Host("/sys/module/" + wifiUSBDriver)),
		ModulePresent:   s.wifiModulePresent(),
		FirmwarePresent: s.wifiFirmwarePresent(),
		KernelIfaces:    s.kernelWifiInterfaces(),
	}
	d.SoftBlocked, d.HardBlocked = s.rfkillWifiState()
	return d
}

func nmListsWifi(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		fields := splitTerse(line)
		if len(fields) >= 2 && fields[1] == "wifi" {
			return true
		}
	}
	return false
}

// probeNetworkManager records whether nmcli works, whether NetworkManager
// lists a Wi-Fi device and the state of the Wi-Fi radio.
func (s *Service) probeNetworkManager(ctx context.Context, d *WifiDiagnostic) {
	if out, err := sysrun.RunRawOutput(ctx, s.Runner, "nmcli", "--terse", "--fields", "DEVICE,TYPE", "device", "status"); err == nil {
		d.NMReachable = true
		d.NMWifi = nmListsWifi(out)
	}
	if out, err := s.Runner.Run(ctx, "nmcli", "radio", "wifi"); err == nil {
		d.Radio = strings.ToLower(strings.TrimSpace(out))
	}
}

func (s *Service) waitForKernelWifi(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if len(s.kernelWifiInterfaces()) > 0 {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(150 * time.Millisecond)
	}
}

func (s *Service) waitForNetworkManager(ctx context.Context, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if _, err := s.Runner.Run(ctx, "nmcli", "general", "status"); err == nil {
			return true
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func (s *Service) waitForNMWifi(ctx context.Context, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if out, err := sysrun.RunRawOutput(ctx, s.Runner, "nmcli", "--terse", "--fields", "DEVICE,TYPE", "device", "status"); err == nil && nmListsWifi(out) {
			return true
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// rebindWifiUSB asks the loaded driver to probe an unbound USB interface
// again. It never unbinds a device that is already bound.
func (s *Service) rebindWifiUSB(iface string) bool {
	if iface == "" || strings.ContainsAny(iface, "/\x00\n\r") {
		return false
	}
	driverDir := s.Paths.Host("/sys/bus/usb/drivers/" + wifiUSBDriver)
	if !pathExists(driverDir) || pathExists(filepath.Join(driverDir, iface)) {
		return false
	}
	return os.WriteFile(filepath.Join(driverDir, "bind"), []byte(iface), 0o200) == nil
}

// PrepareWifi checks the real Wi-Fi hardware and tries safe automatic repairs:
// load rtw88_8821au, unblock rfkill, retry binding the USB interface, start
// NetworkManager when needed and switch the Wi-Fi radio on. It only runs
// commands when an RTL8821AU USB adapter or a kernel Wi-Fi interface exists.
func (s *Service) PrepareWifi(ctx context.Context) WifiDiagnostic {
	if ctx == nil {
		ctx = context.Background()
	}
	facts := s.wifiFacts()
	if !facts.USBAdapter && len(facts.KernelIfaces) == 0 {
		if facts.Kernel == "" {
			facts.Kernel = "unknown"
		}
		return facts
	}

	cctx, cancel := s.context(ctx, 25*time.Second)
	defer cancel()

	var actions []string

	// 1. Load the in-kernel driver when the adapter is present but the module
	//    was not loaded at boot.
	if facts.USBAdapter && !facts.ModuleLoaded && facts.ModulePresent {
		if _, err := s.Runner.Run(cctx, "modprobe", wifiUSBDriver); err == nil {
			actions = append(actions, "modprobe")
			s.waitForKernelWifi(1500 * time.Millisecond)
		}
	}

	current := s.wifiFacts()

	// 2. Clear a software rfkill block.
	if current.SoftBlocked {
		if _, err := s.Runner.Run(cctx, "rfkill", "unblock", "wifi"); err == nil {
			actions = append(actions, "rfkill unblock")
		}
	}

	// 3. If the module is loaded but the USB interface is still unbound and no
	//    Wi-Fi netdev exists, retry the driver probe once.
	if current.USBAdapter && current.ModuleLoaded && len(current.KernelIfaces) == 0 {
		if s.rebindWifiUSB(current.USBInterface) {
			actions = append(actions, "usb rebind")
			s.waitForKernelWifi(1500 * time.Millisecond)
		}
	}

	// 4. Start NetworkManager when nmcli cannot reach it.
	state := WifiDiagnostic{}
	s.probeNetworkManager(cctx, &state)
	if !state.NMReachable {
		if _, startErr := s.Runner.Run(cctx, "systemctl", "start", "NetworkManager"); startErr == nil {
			actions = append(actions, "start NetworkManager")
			s.waitForNetworkManager(cctx, 2500*time.Millisecond)
			s.probeNetworkManager(cctx, &state)
		}
	}

	// 5. If NetworkManager still does not list a Wi-Fi device, enable the
	//    Wi-Fi radio and give NetworkManager a moment to pick up a freshly
	//    created interface. A device that is listed but radio-disabled is left
	//    under the user's control (Settings owns that switch).
	if !state.NMWifi {
		if state.Radio != "" && state.Radio != "enabled" {
			if _, err := s.Runner.Run(cctx, "nmcli", "radio", "wifi", "on"); err == nil {
				actions = append(actions, "radio on")
			}
		}
		current = s.wifiFacts()
		if len(current.KernelIfaces) > 0 {
			s.waitForNMWifi(cctx, 2000*time.Millisecond)
		}
	}

	result := s.wifiFacts()
	result.Kernel = facts.Kernel
	result.Actions = actions
	s.probeNetworkManager(cctx, &result)

	// Collect the relevant kernel messages when Wi-Fi is still not usable.
	if !result.NMReachable || !result.NMWifi || len(result.KernelIfaces) == 0 {
		if out, err := s.Runner.Run(cctx, "journalctl", "-k", "-b", "--no-pager", "-g", "rtw|firmware|8821|wlan"); err == nil {
			result.KernelLog = strings.TrimSpace(out)
		}
	}
	s.writeWifiDiagLog(result)
	return result
}

func (s *Service) writeWifiDiagLog(d WifiDiagnostic) {
	dir := s.Paths.StateDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "time=%s kernel=%s usb_adapter=%t usb_ids=%s usb_driver=%s module_loaded=%t module_present=%t firmware_present=%t kernel_ifaces=%s nm_reachable=%t nm_wifi=%t radio=%s soft_blocked=%t hard_blocked=%t actions=%s\n",
		time.Now().Format(time.RFC3339), d.Kernel, d.USBAdapter, strings.Join(d.USBIDs, ","), d.USBDriver,
		d.ModuleLoaded, d.ModulePresent, d.FirmwarePresent, strings.Join(d.KernelIfaces, ","),
		d.NMReachable, d.NMWifi, d.Radio, d.SoftBlocked, d.HardBlocked, strings.Join(d.Actions, ","))
	if d.KernelLog != "" {
		fmt.Fprintf(&b, "kernel_log=%s\n", d.KernelLog)
	}
	_ = os.WriteFile(filepath.Join(dir, "wifi-diag.log"), []byte(b.String()), 0o644)
}
