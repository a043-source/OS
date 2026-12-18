// Package network configures Ethernet and Wi-Fi through NetworkManager (nmcli).
package network

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/fileutil"
	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/sysrun"
)

// Interface is a real Ethernet or Wi-Fi device reported by NetworkManager.
type Interface struct {
	Device     string
	Type       string // "ethernet" or "wifi"
	State      string
	Connection string
	IPv4       []string
	Gateway    string
}

// Connected reports whether NetworkManager considers this device connected.
func (i Interface) Connected() bool {
	s := strings.ToLower(i.State)
	return strings.HasPrefix(s, "connected") || strings.HasPrefix(s, "connected (externally)")
}

// IPv4Config is a manual IPv4 configuration for Ethernet.
type IPv4Config struct {
	Address string // CIDR, for example 192.168.1.50/24
	Gateway string // optional
	DNS     []string
}

// WifiNetwork is one visible access point.
type WifiNetwork struct {
	SSID     string
	Signal   int
	Security string
}

// Secured reports whether the network needs a passphrase.
func (w WifiNetwork) Secured() bool {
	s := strings.TrimSpace(w.Security)
	return s != "" && s != "--"
}

// Supported reports whether OldPC2Cloud can join this security type.
// WPA/WPA2/WPA3 personal networks are supported; WEP and 802.1X/EAP are not.
func (w WifiNetwork) Supported() bool {
	if !w.Secured() {
		return true
	}
	for _, token := range strings.Fields(strings.ToUpper(w.Security)) {
		switch token {
		case "WEP", "802.1X", "EAP", "WPA-EAP", "WPA2-EAP", "WPA3-EAP", "LEAP":
			return false
		}
	}
	return true
}

// Service manages networking through nmcli.
type Service struct {
	Runner           sysrun.Runner
	Paths            paths.Paths
	Timeout          time.Duration
	HTTPClient       *http.Client
	VerifyAttempts   int
	VerifyRetryDelay time.Duration
}

// NewService creates a networking service using real NetworkManager commands.
func NewService(runner sysrun.Runner, p paths.Paths, timeoutSec int) *Service {
	if timeoutSec <= 0 {
		timeoutSec = 30
	}
	return &Service{
		Runner:           runner,
		Paths:            p,
		Timeout:          time.Duration(timeoutSec) * time.Second,
		HTTPClient:       &http.Client{Timeout: 6 * time.Second},
		VerifyAttempts:   3,
		VerifyRetryDelay: 1500 * time.Millisecond,
	}
}

func (s *Service) context(parent context.Context, min time.Duration) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if _, ok := parent.Deadline(); ok {
		return context.WithCancel(parent)
	}
	timeout := s.Timeout
	if timeout < min {
		timeout = min
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return context.WithTimeout(parent, timeout)
}

// splitTerse parses one line of nmcli terse output. Backslash-escaped colons
// and backslashes are unescaped.
func splitTerse(line string) []string {
	var fields []string
	var b strings.Builder
	escaped := false
	for _, r := range line {
		if escaped {
			b.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		if r == ':' {
			fields = append(fields, b.String())
			b.Reset()
			continue
		}
		b.WriteRune(r)
	}
	if escaped {
		b.WriteRune('\\')
	}
	fields = append(fields, b.String())
	return fields
}

// Interfaces lists real Ethernet and Wi-Fi devices with IPv4 details.
func (s *Service) Interfaces(ctx context.Context) ([]Interface, error) {
	cctx, cancel := s.context(ctx, 20*time.Second)
	defer cancel()
	out, err := sysrun.RunRawOutput(cctx, s.Runner, "nmcli", "--terse", "--fields", "DEVICE,TYPE,STATE,CONNECTION", "device", "status")
	if err != nil {
		return nil, fmt.Errorf("NetworkManager is not available: %w", err)
	}
	var result []Interface
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := splitTerse(line)
		if len(fields) < 4 {
			continue
		}
		device, typ, state, connection := fields[0], fields[1], fields[2], fields[3]
		normalized := ""
		switch typ {
		case "ethernet":
			normalized = "ethernet"
		case "wifi":
			normalized = "wifi"
		default:
			continue
		}
		iface := Interface{Device: device, Type: normalized, State: state, Connection: connection}
		detailOut, detailErr := sysrun.RunRawOutput(cctx, s.Runner, "nmcli", "--terse", "--fields", "IP4.ADDRESS,IP4.GATEWAY", "device", "show", device)
		if detailErr == nil {
			for _, dline := range strings.Split(detailOut, "\n") {
				parts := splitTerse(dline)
				if len(parts) < 2 {
					continue
				}
				key, value := parts[0], parts[1]
				if strings.HasPrefix(key, "IP4.ADDRESS") && value != "" {
					iface.IPv4 = append(iface.IPv4, value)
				} else if key == "IP4.GATEWAY" && value != "" {
					iface.Gateway = value
				}
			}
		}
		result = append(result, iface)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Type != result[j].Type {
			return result[i].Type == "ethernet"
		}
		return result[i].Device < result[j].Device
	})
	return result, nil
}

// EthernetInterfaces returns only real Ethernet devices.
func (s *Service) EthernetInterfaces(ctx context.Context) ([]Interface, error) {
	all, err := s.Interfaces(ctx)
	if err != nil {
		return nil, err
	}
	return filterType(all, "ethernet"), nil
}

// WifiInterfaces returns only real Wi-Fi devices.
func (s *Service) WifiInterfaces(ctx context.Context) ([]Interface, error) {
	all, err := s.Interfaces(ctx)
	if err != nil {
		return nil, err
	}
	return filterType(all, "wifi"), nil
}

func filterType(in []Interface, typ string) []Interface {
	var out []Interface
	for _, i := range in {
		if i.Type == typ {
			out = append(out, i)
		}
	}
	return out
}

var ifaceNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,14}$`)

func validDeviceName(device string) bool {
	return ifaceNamePattern.MatchString(device)
}

// NormalizeIPv4CIDR validates a manual address and returns canonical CIDR form.
func NormalizeIPv4CIDR(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	ip, network, err := net.ParseCIDR(raw)
	if err != nil {
		return "", fmt.Errorf("invalid IPv4 address with prefix (example: 192.168.1.50/24)")
	}
	v4 := ip.To4()
	if v4 == nil || network.IP.To4() == nil {
		return "", fmt.Errorf("only IPv4 addresses are supported here")
	}
	ones, bits := network.Mask.Size()
	if bits != 32 {
		return "", fmt.Errorf("invalid IPv4 prefix")
	}
	return fmt.Sprintf("%s/%d", v4.String(), ones), nil
}

// ValidateStaticConfig checks manual IPv4 input before any host change.
func ValidateStaticConfig(cfg IPv4Config) (IPv4Config, error) {
	out := IPv4Config{}
	cidr, err := NormalizeIPv4CIDR(cfg.Address)
	if err != nil {
		return out, err
	}
	out.Address = cidr
	out.Gateway = strings.TrimSpace(cfg.Gateway)
	if out.Gateway != "" {
		ip := net.ParseIP(out.Gateway)
		if ip == nil || ip.To4() == nil {
			return out, fmt.Errorf("gateway must be an IPv4 address")
		}
		out.Gateway = ip.To4().String()
	}
	if len(cfg.DNS) == 0 {
		return out, fmt.Errorf("at least one DNS server is required for manual configuration")
	}
	if len(cfg.DNS) > 4 {
		return out, fmt.Errorf("at most four DNS servers are supported")
	}
	for _, raw := range cfg.DNS {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		ip := net.ParseIP(raw)
		if ip == nil {
			return out, fmt.Errorf("%q is not a valid DNS server address", raw)
		}
		out.DNS = append(out.DNS, ip.String())
	}
	if len(out.DNS) == 0 {
		return out, fmt.Errorf("at least one DNS server is required for manual configuration")
	}
	return out, nil
}

// Ethernet connection modes.
const (
	ModeDHCP   = "dhcp"
	ModeStatic = "static"
)

// ConfigureEthernet creates and activates a real NetworkManager Ethernet
// profile, either with DHCP or manual IPv4 settings.
func (s *Service) ConfigureEthernet(ctx context.Context, device, mode string, cfg IPv4Config) error {
	if !validDeviceName(device) {
		return fmt.Errorf("invalid Ethernet interface name")
	}
	profileName := "oldpc2cloud-ethernet-" + device
	args := []string{"connection", "add", "type", "ethernet", "ifname", device, "con-name", profileName}
	switch mode {
	case ModeDHCP:
		args = append(args, "ipv4.method", "auto")
	case ModeStatic:
		normalized, err := ValidateStaticConfig(cfg)
		if err != nil {
			return err
		}
		args = append(args, "ipv4.method", "manual", "ipv4.addresses", normalized.Address)
		if normalized.Gateway != "" {
			args = append(args, "ipv4.gateway", normalized.Gateway)
		}
		args = append(args, "ipv4.dns", strings.Join(normalized.DNS, " "))
		args = append(args, "ipv4.ignore-auto-dns", "yes")
	default:
		return fmt.Errorf("unsupported Ethernet mode %q", mode)
	}
	args = append(args, "connection.autoconnect", "yes")

	cctx, cancel := s.context(ctx, 45*time.Second)
	defer cancel()
	// Replace a previous OldPC2Cloud profile for this interface.
	_, _ = s.Runner.Run(cctx, "nmcli", "connection", "delete", profileName)
	if _, err := s.Runner.Run(cctx, "nmcli", args...); err != nil {
		return fmt.Errorf("create Ethernet profile: %w", err)
	}
	if _, err := s.Runner.Run(cctx, "nmcli", "--wait", "35", "connection", "up", profileName); err != nil {
		return fmt.Errorf("activate Ethernet profile (check cable and settings): %w", err)
	}
	return nil
}

// ScanWifi performs a real scan on a Wi-Fi interface and returns visible
// networks sorted by signal strength.
func (s *Service) ScanWifi(ctx context.Context, device string) ([]WifiNetwork, error) {
	if !validDeviceName(device) {
		return nil, fmt.Errorf("invalid Wi-Fi interface name")
	}
	cctx, cancel := s.context(ctx, 30*time.Second)
	defer cancel()
	// Unblock a soft-disabled radio before scanning. A hard block or missing
	// radio makes this fail; the scan below then reports the real error.
	_, _ = s.Runner.Run(cctx, "nmcli", "radio", "wifi", "on")
	out, err := sysrun.RunRawOutput(cctx, s.Runner, "nmcli", "--wait", "20", "--terse", "--fields", "SSID,SIGNAL,SECURITY", "device", "wifi", "list", "ifname", device, "--rescan", "yes")
	if err != nil {
		return nil, fmt.Errorf("Wi-Fi scan failed: %w", err)
	}
	best := map[string]WifiNetwork{}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := splitTerse(line)
		if len(fields) < 3 {
			continue
		}
		ssid := fields[0]
		if ssid == "" || ssid == "--" {
			continue // hidden network (nmcli prints an empty field or "--")
		}
		signal, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		security := strings.TrimSpace(strings.Join(fields[2:], " "))
		if security == "" || security == "--" {
			security = ""
		}
		net := WifiNetwork{SSID: ssid, Signal: signal, Security: security}
		if prev, ok := best[ssid]; !ok || net.Signal > prev.Signal {
			best[ssid] = net
		}
	}
	result := make([]WifiNetwork, 0, len(best))
	for _, n := range best {
		result = append(result, n)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Signal != result[j].Signal {
			return result[i].Signal > result[j].Signal
		}
		return result[i].SSID < result[j].SSID
	})
	return result, nil
}

// ValidateWifiCredentials checks Wi-Fi input before creating a keyfile.
func ValidateWifiCredentials(ssid, security, password string) error {
	if ssid == "" {
		return errors.New("network name must not be empty")
	}
	if len(ssid) > 32 {
		return errors.New("network name must be at most 32 bytes")
	}
	if strings.ContainsAny(ssid, "\x00\n\r\t") {
		return errors.New("network name contains unsupported control characters")
	}
	net := WifiNetwork{SSID: ssid, Security: security}
	if !net.Supported() {
		return fmt.Errorf("security type %q is not supported; use a WPA/WPA2/WPA3 personal or open network", security)
	}
	if !net.Secured() {
		return nil
	}
	if strings.ContainsAny(password, "\x00\n\r") {
		return errors.New("password contains unsupported control characters")
	}
	if len(password) < 8 || len(password) > 63 {
		if len(password) == 64 && isHex(password) {
			return nil
		}
		return errors.New("Wi-Fi password must have 8 to 63 characters")
	}
	return nil
}

func isHex(s string) bool {
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

func deterministicHash(parts ...string) []byte {
	h := sha1.New()
	for i, part := range parts {
		if i > 0 {
			_, _ = h.Write([]byte{0})
		}
		_, _ = h.Write([]byte(part))
	}
	return h.Sum(nil)
}

func deterministicUUID(parts ...string) string {
	sum := deterministicHash(append([]string{"oldpc2cloud-uuid"}, parts...)...)
	b := append([]byte(nil), sum[:16]...)
	b[6] = (b[6] & 0x0f) | 0x50 // version 5-style name-based UUID
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func wifiProfileID(device, ssid string) string {
	sum := deterministicHash("oldpc2cloud-wifi", device, ssid)
	return "oldpc2cloud-wifi-" + hex.EncodeToString(sum[:5])
}

// WifiKeyfile builds a NetworkManager keyfile. The passphrase is stored only in
// this file (mode 0600 via the caller) and never passed on a command line.
func WifiKeyfile(device, ssid, security, password string) (profileID, filename, content string) {
	profileID = wifiProfileID(device, ssid)
	filename = profileID + ".nmconnection"
	var b strings.Builder
	b.WriteString("[connection]\n")
	b.WriteString("id=" + profileID + "\n")
	b.WriteString("uuid=" + deterministicUUID(device, ssid) + "\n")
	b.WriteString("type=wifi\n")
	b.WriteString("interface-name=" + device + "\n")
	b.WriteString("autoconnect=true\n")
	b.WriteString("autoconnect-priority=10\n\n")
	b.WriteString("[wifi]\n")
	b.WriteString("mode=infrastructure\n")
	b.WriteString("ssid=" + ssid + "\n\n")
	net := WifiNetwork{SSID: ssid, Security: security}
	if net.Secured() {
		// Pure WPA3-Personal uses SAE; WPA2 and WPA2/WPA3 transition modes use WPA-PSK.
		keyMgmt := "wpa-psk"
		secUpper := strings.ToUpper(security)
		if strings.Contains(secUpper, "WPA3") && !strings.Contains(secUpper, "WPA2") {
			keyMgmt = "sae"
		}
		b.WriteString("[wifi-security]\n")
		b.WriteString("key-mgmt=" + keyMgmt + "\n")
		b.WriteString("psk=" + password + "\n\n")
	}
	b.WriteString("[ipv4]\n")
	b.WriteString("method=auto\n\n")
	b.WriteString("[ipv6]\n")
	b.WriteString("method=auto\n")
	return profileID, filename, b.String()
}

// ConnectWifi writes a protected NetworkManager keyfile, reloads profiles and
// activates the Wi-Fi connection.
func (s *Service) ConnectWifi(ctx context.Context, device, ssid, security, password string) error {
	if !validDeviceName(device) {
		return fmt.Errorf("invalid Wi-Fi interface name")
	}
	if err := ValidateWifiCredentials(ssid, security, password); err != nil {
		return err
	}
	profileID, filename, content := WifiKeyfile(device, ssid, security, password)
	contentBytes := []byte(content)
	defer func() {
		for i := range contentBytes {
			contentBytes[i] = 0
		}
	}()
	dir := s.Paths.NetworkConnectionsDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create NetworkManager connections directory: %w", err)
	}
	fullPath := dir + "/" + filename
	if err := fileutil.WriteFile(fullPath, contentBytes, 0o600); err != nil {
		return fmt.Errorf("write Wi-Fi profile: %w", err)
	}
	if os.Geteuid() == 0 {
		_ = os.Chown(fullPath, 0, 0)
	}
	cctx, cancel := s.context(ctx, 45*time.Second)
	defer cancel()
	if _, err := s.Runner.Run(cctx, "nmcli", "connection", "reload"); err != nil {
		return fmt.Errorf("reload NetworkManager profiles: %w", err)
	}
	if _, err := s.Runner.Run(cctx, "nmcli", "--wait", "35", "connection", "up", "id", profileID); err != nil {
		return fmt.Errorf("join Wi-Fi network %q (check the password and signal): %w", ssid, err)
	}
	return nil
}

// VerifyConnectivity checks real IP connectivity by fetching the configured
// HTTP(S) endpoint. It retries a few times because DHCP routes can settle late.
func (s *Service) VerifyConnectivity(ctx context.Context, rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid connectivity check URL %q", rawURL)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	client := s.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 6 * time.Second}
	}
	attempts := s.VerifyAttempts
	if attempts < 1 {
		attempts = 1
	}
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("connectivity check cancelled: %w", err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return fmt.Errorf("connectivity check request: %w", err)
		}
		req.Header.Set("User-Agent", "OldPC2Cloud/connectivity-check")
		req.Header.Set("Cache-Control", "no-cache")
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
		} else {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 400 {
				return nil
			}
			lastErr = fmt.Errorf("server answered HTTP %d", resp.StatusCode)
		}
		if attempt < attempts {
			delay := s.VerifyRetryDelay
			if delay <= 0 {
				delay = time.Second
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("connectivity check cancelled: %w", ctx.Err())
			case <-time.After(delay):
			}
		}
	}
	return fmt.Errorf("no internet connectivity via %s: %w", u.Host, lastErr)
}

// SetWifiEnabled switches the NetworkManager Wi-Fi radio on or off.
func (s *Service) SetWifiEnabled(ctx context.Context, enabled bool) error {
	cctx, cancel := s.context(ctx, 20*time.Second)
	defer cancel()
	state := "off"
	if enabled {
		state = "on"
	}
	if _, err := s.Runner.Run(cctx, "nmcli", "radio", "wifi", state); err != nil {
		return fmt.Errorf("switch Wi-Fi radio %s: %w", state, err)
	}
	return nil
}

// SetEthernetEnabled lets NetworkManager manage or unmanage Ethernet devices.
func (s *Service) SetEthernetEnabled(ctx context.Context, enabled bool) error {
	ifaces, err := s.EthernetInterfaces(ctx)
	if err != nil {
		return err
	}
	cctx, cancel := s.context(ctx, 20*time.Second)
	defer cancel()
	state := "no"
	if enabled {
		state = "yes"
	}
	for _, iface := range ifaces {
		if _, err := s.Runner.Run(cctx, "nmcli", "device", "set", iface.Device, "managed", state); err != nil {
			return fmt.Errorf("set %s managed %s: %w", iface.Device, state, err)
		}
	}
	return nil
}

// ApplyChanges applies NetworkManager preferences that have an immediate host
// effect. DHCP, DNS and the check URL are defaults used by new profiles.
func (s *Service) ApplyChanges(ctx context.Context, old, cur *config.NetworkConfig) []error {
	var errs []error
	if cur == nil {
		return []error{errors.New("network configuration is nil")}
	}
	if old == nil || old.WifiEnabled != cur.WifiEnabled {
		if err := s.SetWifiEnabled(ctx, cur.WifiEnabled); err != nil {
			errs = append(errs, err)
		}
	}
	if old == nil || old.EthernetEnabled != cur.EthernetEnabled {
		if err := s.SetEthernetEnabled(ctx, cur.EthernetEnabled); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}
