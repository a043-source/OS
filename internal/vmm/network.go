package vmm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"oldpc2cloud/internal/sysrun"
)

// Uplink is a host network interface a VM can use to reach the local network.
type Uplink struct {
	Name    string
	Kind    string // "ethernet", "wifi" or "bridge"
	Up      bool
	Carrier bool
}

// NetPlan describes how a VM is connected to the network.
//
//   - Mode "lan": the VM is bridged into the local network with macvtap. It
//     gets its own address from the router and can send and receive broadcast
//     and multicast, so mDNS, SSDP and other discovery protocols work like on
//     a physical device.
//   - Mode "nat": the VM uses QEMU user-mode networking through the server.
//     This is the fallback when only Wi-Fi is connected, because Wi-Fi access
//     points do not allow bridging a second MAC address. Outgoing connections
//     and the host_forwards ports work; broadcast discovery does not.
type NetPlan struct {
	Mode         string // "lan" or "nat"
	Uplink       string
	UplinkKind   string
	MacvtapDev   string
	HostForwards []int
}

// ListUplinks reads the host interfaces from sysfs. sysNetDir defaults to
// /sys/class/net and can be replaced in tests.
func ListUplinks(sysNetDir string) ([]Uplink, error) {
	if strings.TrimSpace(sysNetDir) == "" {
		sysNetDir = "/sys/class/net"
	}
	entries, err := os.ReadDir(sysNetDir)
	if err != nil {
		return nil, fmt.Errorf("list network interfaces: %w", err)
	}
	var out []Uplink
	for _, e := range entries {
		name := e.Name()
		if skipUplinkName(name) {
			continue
		}
		dir := filepath.Join(sysNetDir, name)
		u := Uplink{Name: name}
		switch {
		case exists(filepath.Join(dir, "wireless")):
			u.Kind = "wifi"
		case exists(filepath.Join(dir, "bridge")):
			u.Kind = "bridge"
		default:
			if raw, rerr := os.ReadFile(filepath.Join(dir, "type")); rerr == nil && strings.TrimSpace(string(raw)) == "1" {
				u.Kind = "ethernet"
			} else {
				continue
			}
		}
		if raw, rerr := os.ReadFile(filepath.Join(dir, "operstate")); rerr == nil {
			state := strings.TrimSpace(string(raw))
			// Wi-Fi adapters report "dormant" or "unknown" while they are not
			// associated, so only "up" counts as connected there too.
			u.Up = state == "up"
		}
		if raw, rerr := os.ReadFile(filepath.Join(dir, "carrier")); rerr == nil {
			u.Carrier = strings.TrimSpace(string(raw)) == "1"
		} else {
			u.Carrier = u.Up
		}
		out = append(out, u)
	}
	rank := func(kind string) int {
		switch kind {
		case "bridge":
			return 0
		case "ethernet":
			return 1
		default:
			return 2
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if ri, rj := rank(out[i].Kind), rank(out[j].Kind); ri != rj {
			return ri < rj
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func skipUplinkName(name string) bool {
	if name == "lo" {
		return true
	}
	for _, prefix := range []string{"veth", "docker", "virbr", "vnet", "tun", "tap", "macvtap", "mvt", "wg", "tailscale", "zt", "dummy", "sit", "gre"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func usable(u Uplink) bool { return u.Up && u.Carrier }

// PlanNetwork chooses the network mode for a VM. A bridge or Ethernet uplink
// that is up gives full LAN access; otherwise a connected Wi-Fi adapter uses
// NAT with the configured host_forwards ports.
func PlanNetwork(uplinks []Uplink, cfg ModuleConfig, id string) (NetPlan, error) {
	cfg = cfg.Normalized()
	var bridge, ethernet, wifi *Uplink
	for i := range uplinks {
		u := &uplinks[i]
		if !usable(*u) {
			continue
		}
		switch u.Kind {
		case "bridge":
			if bridge == nil {
				bridge = u
			}
		case "ethernet":
			if ethernet == nil {
				ethernet = u
			}
		case "wifi":
			if wifi == nil {
				wifi = u
			}
		}
	}
	switch {
	case bridge != nil:
		return NetPlan{Mode: "lan", Uplink: bridge.Name, UplinkKind: "bridge", MacvtapDev: MacvtapName(id)}, nil
	case ethernet != nil:
		return NetPlan{Mode: "lan", Uplink: ethernet.Name, UplinkKind: "ethernet", MacvtapDev: MacvtapName(id)}, nil
	case wifi != nil:
		return NetPlan{Mode: "nat", Uplink: wifi.Name, UplinkKind: "wifi", HostForwards: append([]int(nil), cfg.HostForwards...)}, nil
	}
	return NetPlan{}, errors.New("no active Ethernet or Wi-Fi connection: connect the server to the network first")
}

// MacvtapName returns a short, stable interface name for the macvtap device
// of a module (Linux interface names have at most 15 characters).
func MacvtapName(id string) string {
	sum := sha256.Sum256([]byte("oldpc2cloud-macvtap-" + id))
	return "mvt" + hex.EncodeToString(sum[:4])
}

// MACForID returns a stable, locally administered MAC address for a module.
func MACForID(id string) string {
	sum := sha256.Sum256([]byte("oldpc2cloud-mac-" + id))
	return fmt.Sprintf("02:4f:43:%02x:%02x:%02x", sum[0], sum[1], sum[2])
}

// natNetdev builds the QEMU user-mode netdev string with port forwards from
// the network into the VM.
func natNetdev(ports []int) string {
	netdev := "user,id=net0"
	seen := map[int]bool{}
	for _, p := range ports {
		if p < 1 || p > 65535 || seen[p] {
			continue
		}
		seen[p] = true
		netdev += fmt.Sprintf(",hostfwd=tcp:0.0.0.0:%d-:%d", p, p)
		if len(seen) >= MaxHostForwards {
			break
		}
	}
	return netdev
}

// lanNetdev builds the QEMU netdev string for a macvtap file descriptor. The
// descriptor is passed to QEMU as the first extra file, which is fd 3 in the
// child process.
func lanNetdev(fd int) string {
	return fmt.Sprintf("tap,fd=%d,id=net0", fd)
}

// setupMacvtap creates the macvtap device on the uplink and returns the tap
// file descriptor QEMU uses. cleanup removes the device again.
func setupMacvtap(ctx context.Context, runner sysrun.Runner, plan NetPlan, sysNetDir string, openTap func(ifindex int) (*os.File, error), mac string) (*os.File, func(), error) {
	if _, err := runner.Run(ctx, "ip", "link", "add", "link", plan.Uplink, "name", plan.MacvtapDev, "type", "macvtap", "mode", "bridge"); err != nil {
		return nil, nil, fmt.Errorf("create macvtap interface on %s: %w", plan.Uplink, err)
	}
	cleanupDev := func() {
		_, _ = runner.Run(context.Background(), "ip", "link", "del", plan.MacvtapDev)
	}
	// The macvtap device must carry the MAC address of the VM, otherwise the
	// network card drops incoming packets addressed to the VM.
	if strings.TrimSpace(mac) != "" {
		if _, err := runner.Run(ctx, "ip", "link", "set", "dev", plan.MacvtapDev, "address", mac); err != nil {
			cleanupDev()
			return nil, nil, fmt.Errorf("set macvtap MAC address: %w", err)
		}
	}
	if _, err := runner.Run(ctx, "ip", "link", "set", plan.MacvtapDev, "up"); err != nil {
		cleanupDev()
		return nil, nil, fmt.Errorf("activate macvtap interface: %w", err)
	}
	base := sysNetDir
	if base == "" {
		base = "/sys/class/net"
	}
	raw, err := os.ReadFile(filepath.Join(base, plan.MacvtapDev, "ifindex"))
	if err != nil {
		cleanupDev()
		return nil, nil, fmt.Errorf("read macvtap interface index: %w", err)
	}
	var ifindex int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(raw)), "%d", &ifindex); err != nil || ifindex <= 0 {
		cleanupDev()
		return nil, nil, fmt.Errorf("invalid macvtap interface index %q", strings.TrimSpace(string(raw)))
	}
	if openTap == nil {
		openTap = func(ifindex int) (*os.File, error) {
			return os.OpenFile(fmt.Sprintf("/dev/tap%d", ifindex), os.O_RDWR, 0)
		}
	}
	f, err := openTap(ifindex)
	if err != nil {
		cleanupDev()
		return nil, nil, fmt.Errorf("open macvtap device: %w", err)
	}
	cleanup := func() {
		_ = f.Close()
		cleanupDev()
	}
	return f, cleanup, nil
}

// hostIPv4 returns the first IPv4 address of the interface named uplink.
func hostIPv4(uplink string) string {
	if strings.TrimSpace(uplink) == "" {
		return ""
	}
	ifaces, err := netInterfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Name != uplink {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ip := addrIP(addr)
			if ip == nil || ip.To4() == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			return ip.String()
		}
	}
	return ""
}
