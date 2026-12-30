package network

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/testutil"
)

func TestSplitTerse(t *testing.T) {
	got := splitTerse(`wlan0:wifi:connected:corp\:wifi`)
	want := []string{"wlan0", "wifi", "connected", "corp:wifi"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("splitTerse = %q, want %q", got, want)
	}
	got = splitTerse(`a:b\\c:d`)
	want = []string{"a", `b\c`, "d"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("splitTerse escape = %q, want %q", got, want)
	}
	got = splitTerse("a:b:")
	want = []string{"a", "b", ""}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("splitTerse trailing = %q, want %q", got, want)
	}
}

func TestNormalizeIPv4AndStaticValidation(t *testing.T) {
	goodCIDR := map[string]string{
		"192.168.1.50/24": "192.168.1.50/24",
		" 10.0.0.5/8 ":    "10.0.0.5/8",
	}
	for raw, want := range goodCIDR {
		got, err := NormalizeIPv4CIDR(raw)
		if err != nil || got != want {
			t.Errorf("NormalizeIPv4CIDR(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, bad := range []string{"", "192.168.1.50", "192.168.1.50/33", "::1/64", "999.1.1.1/24", "host/24"} {
		if _, err := NormalizeIPv4CIDR(bad); err == nil {
			t.Errorf("NormalizeIPv4CIDR(%q) unexpectedly valid", bad)
		}
	}
	cfg, err := ValidateStaticConfig(IPv4Config{Address: " 192.168.1.50/24 ", Gateway: " 192.168.1.1 ", DNS: []string{"9.9.9.9", " 1.1.1.1 "}})
	if err != nil {
		t.Fatalf("ValidateStaticConfig: %v", err)
	}
	if cfg.Address != "192.168.1.50/24" || cfg.Gateway != "192.168.1.1" || strings.Join(cfg.DNS, ",") != "9.9.9.9,1.1.1.1" {
		t.Errorf("normalized static config = %+v", cfg)
	}
	if cfg, err := ValidateStaticConfig(IPv4Config{Address: "10.0.0.2/24", DNS: []string{"10.0.0.1"}}); err != nil || cfg.Gateway != "" {
		t.Errorf("gateway-less config: %+v %v", cfg, err)
	}
	bad := []IPv4Config{
		{Address: "bad", DNS: []string{"1.1.1.1"}},
		{Address: "10.0.0.2/24"},
		{Address: "10.0.0.2/24", Gateway: "not-a-gateway", DNS: []string{"1.1.1.1"}},
		{Address: "10.0.0.2/24", DNS: []string{"bad"}},
		{Address: "10.0.0.2/24", DNS: []string{"1.1.1.1", "1.1.1.2", "1.1.1.3", "1.1.1.4", "1.1.1.5"}},
	}
	for _, c := range bad {
		if _, err := ValidateStaticConfig(c); err == nil {
			t.Errorf("ValidateStaticConfig(%+v) unexpectedly valid", c)
		}
	}
}

func interfacesHandler(name string, args []string, input []byte) (string, error) {
	joined := strings.Join(args, " ")
	switch {
	case strings.Contains(joined, "device status"):
		return strings.Join([]string{
			"eth0:ethernet:connected:Wired connection 1",
			"wlan0:wifi:disconnected:",
			"lo:loopback:unmanaged:",
			"usb0:ethernet:unavailable:",
			`wlan1:wifi:connected (externally):corp\:wifi`,
		}, "\n"), nil
	case strings.Contains(joined, "device show eth0"):
		return "IP4.ADDRESS[1]:192.168.1.50/24\nIP4.ADDRESS[2]:10.0.0.2/24\nIP4.GATEWAY:192.168.1.1\n", nil
	case strings.Contains(joined, "device show wlan1"):
		return "IP4.ADDRESS[1]:172.16.4.9/16\nIP4.GATEWAY:\n", nil
	case strings.Contains(joined, "device show"):
		return "IP4.ADDRESS[1]:\nIP4.GATEWAY:\n", nil
	}
	return "", nil
}

func TestInterfacesParsesNetworkManagerOutput(t *testing.T) {
	runner := &testutil.FakeRunner{Handler: interfacesHandler}
	svc := NewService(runner, paths.New("/"), 5)
	ifaces, err := svc.Interfaces(context.Background())
	if err != nil {
		t.Fatalf("Interfaces: %v", err)
	}
	if len(ifaces) != 4 {
		t.Fatalf("interfaces = %+v, want 4 Ethernet/Wi-Fi devices", ifaces)
	}
	wantOrder := []string{"eth0", "usb0", "wlan0", "wlan1"}
	for i, want := range wantOrder {
		if ifaces[i].Device != want {
			t.Errorf("iface[%d] = %s, want %s", i, ifaces[i].Device, want)
		}
	}
	eth0 := ifaces[0]
	if eth0.Type != "ethernet" || !eth0.Connected() || eth0.Connection != "Wired connection 1" || len(eth0.IPv4) != 2 || eth0.Gateway != "192.168.1.1" {
		t.Errorf("eth0 = %+v", eth0)
	}
	if !ifaces[1].Connected() && ifaces[1].State != "unavailable" {
		t.Errorf("usb0 = %+v", ifaces[1])
	}
	if ifaces[2].Connected() || ifaces[2].Connection != "" || len(ifaces[2].IPv4) != 0 {
		t.Errorf("wlan0 = %+v", ifaces[2])
	}
	wlan1 := ifaces[3]
	if !wlan1.Connected() || wlan1.Connection != "corp:wifi" || len(wlan1.IPv4) != 1 || wlan1.IPv4[0] != "172.16.4.9/16" || wlan1.Gateway != "" {
		t.Errorf("wlan1 = %+v", wlan1)
	}
	eth, err := svc.EthernetInterfaces(context.Background())
	if err != nil || len(eth) != 2 || eth[0].Device != "eth0" {
		t.Errorf("EthernetInterfaces = %+v, %v", eth, err)
	}
	wifi, err := svc.WifiInterfaces(context.Background())
	if err != nil || len(wifi) != 2 || wifi[0].Device != "wlan0" {
		t.Errorf("WifiInterfaces = %+v, %v", wifi, err)
	}
}

func TestInterfacesReportsNetworkManagerFailure(t *testing.T) {
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		return "NetworkManager is not running", errors.New("exit status 10")
	}}
	svc := NewService(runner, paths.New("/"), 5)
	if _, err := svc.Interfaces(context.Background()); err == nil || !strings.Contains(err.Error(), "NetworkManager") {
		t.Errorf("Interfaces error = %v", err)
	}
}

func TestScanWifiParsesSortsAndDeduplicates(t *testing.T) {
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		joined := strings.Join(args, " ")
		if joined == "radio wifi on" {
			return "", nil
		}
		if !strings.Contains(joined, "device wifi list ifname wlan0 --rescan yes") {
			t.Errorf("unexpected nmcli args: %v", args)
		}
		return strings.Join([]string{
			"HomeNet:80:WPA2",
			"HomeNet:60:WPA2",
			":90:WPA2",
			`Cafe\:Guest:40:WPA2 WPA3`,
			"OpenNet:30:",
			"Legacy:20:WEP",
			"--:10:",
			"broken:notanumber:WPA2",
		}, "\n"), nil
	}}
	svc := NewService(runner, paths.New("/"), 5)
	nets, err := svc.ScanWifi(context.Background(), "wlan0")
	if err != nil {
		t.Fatalf("ScanWifi: %v", err)
	}
	if len(nets) != 4 {
		t.Fatalf("networks = %+v, want 4", nets)
	}
	want := []struct {
		ssid, security string
		signal         int
	}{
		{"HomeNet", "WPA2", 80},
		{"Cafe:Guest", "WPA2 WPA3", 40},
		{"OpenNet", "", 30},
		{"Legacy", "WEP", 20},
	}
	for i, w := range want {
		if nets[i].SSID != w.ssid || nets[i].Security != w.security || nets[i].Signal != w.signal {
			t.Errorf("net[%d] = %+v, want %+v", i, nets[i], w)
		}
	}
	if !nets[0].Secured() || !nets[0].Supported() || !nets[1].Supported() {
		t.Error("WPA networks should be secured and supported")
	}
	if nets[2].Secured() || !nets[2].Supported() {
		t.Error("Open network should be unsecured and supported")
	}
	if !nets[3].Secured() || nets[3].Supported() {
		t.Error("WEP should be unsupported")
	}
	if (WifiNetwork{Security: "802.1X"}).Supported() || (WifiNetwork{Security: "WPA2-EAP"}).Supported() || (WifiNetwork{Security: "WPA3 SAE"}).Supported() == false {
		t.Error("security support classification is wrong")
	}
	if _, err := svc.ScanWifi(context.Background(), "bad device!"); err == nil {
		t.Error("invalid device name accepted")
	}
	fail := NewService(&testutil.FakeRunner{Handler: func(string, []string, []byte) (string, error) {
		return "rfkill blocked", errors.New("exit status 1")
	}}, paths.New("/"), 5)
	if _, err := fail.ScanWifi(context.Background(), "wlan0"); err == nil || !strings.Contains(err.Error(), "Wi-Fi scan failed") {
		t.Errorf("scan failure error = %v", err)
	}
	// The radio is enabled before scanning; allow that call in the handler.
	var sawRadioOn bool
	for _, c := range runner.CallsNamed("nmcli") {
		if strings.Join(c.Args, " ") == "radio wifi on" {
			sawRadioOn = true
		}
	}
	if !sawRadioOn {
		t.Error("ScanWifi did not enable the Wi-Fi radio before scanning")
	}
}

func TestValidateWifiCredentials(t *testing.T) {
	valid := []struct{ ssid, sec, pass string }{
		{"HomeNet", "WPA2", "password1"},
		{"OpenNet", "", ""},
		{"HomeNet", "WPA2 WPA3", strings.Repeat("a", 63)},
		{"HomeNet", "WPA2", strings.Repeat("A1", 32)}, // 64 hex digits
		{"HomeNet", "WPA2", "with spaces and symbols !?"},
	}
	for _, tc := range valid {
		if err := ValidateWifiCredentials(tc.ssid, tc.sec, tc.pass); err != nil {
			t.Errorf("ValidateWifiCredentials(%q, %q, len=%d) = %v", tc.ssid, tc.sec, len(tc.pass), err)
		}
	}
	invalid := []struct{ ssid, sec, pass string }{
		{"", "WPA2", "password1"},
		{strings.Repeat("s", 33), "WPA2", "password1"},
		{"bad\nssid", "WPA2", "password1"},
		{"HomeNet", "WEP", "password1"},
		{"HomeNet", "802.1X", "password1"},
		{"HomeNet", "WPA2", "short"},
		{"HomeNet", "WPA2", strings.Repeat("z", 64)}, // 64 chars but not hex
		{"HomeNet", "WPA2", strings.Repeat("a", 65)},
		{"HomeNet", "WPA2", "password\n1"},
	}
	for _, tc := range invalid {
		if err := ValidateWifiCredentials(tc.ssid, tc.sec, tc.pass); err == nil {
			t.Errorf("ValidateWifiCredentials(%q, %q, %q) unexpectedly valid", tc.ssid, tc.sec, tc.pass)
		}
	}
}

func TestWifiKeyfileAndConnectWifi(t *testing.T) {
	id1, file1, content1 := WifiKeyfile("wlan0", "HomeNet", "WPA2", "s3cret-pass")
	id2, file2, content2 := WifiKeyfile("wlan0", "HomeNet", "WPA2", "s3cret-pass")
	if id1 != id2 || file1 != file2 || content1 != content2 {
		t.Fatal("keyfile generation is not deterministic")
	}
	if !strings.HasPrefix(id1, "oldpc2cloud-wifi-") || file1 != id1+".nmconnection" {
		t.Errorf("unexpected profile id/file: %s %s", id1, file1)
	}
	for _, want := range []string{
		"[connection]", "id=" + id1, "type=wifi", "interface-name=wlan0", "autoconnect=true",
		"[wifi]", "ssid=HomeNet", "[wifi-security]", "key-mgmt=wpa-psk", "psk=s3cret-pass", "[ipv4]", "method=auto",
	} {
		if !strings.Contains(content1, want) {
			t.Errorf("keyfile missing %q:\n%s", want, content1)
		}
	}
	_, _, open := WifiKeyfile("wlan0", "OpenNet", "", "")
	if strings.Contains(open, "[wifi-security]") || strings.Contains(open, "psk=") {
		t.Errorf("open network keyfile must not contain a PSK:\n%s", open)
	}
	_, _, sae := WifiKeyfile("wlan0", "PureWPA3", "WPA3", "password1")
	if !strings.Contains(sae, "key-mgmt=sae") {
		t.Errorf("pure WPA3 keyfile should use SAE:\n%s", sae)
	}
	_, _, transition := WifiKeyfile("wlan0", "HomeNet", "WPA2 WPA3", "password1")
	if !strings.Contains(transition, "key-mgmt=wpa-psk") {
		t.Errorf("WPA2/WPA3 transition keyfile should use WPA-PSK:\n%s", transition)
	}

	root := t.TempDir()
	p := paths.New(root)
	runner := &testutil.FakeRunner{}
	svc := NewService(runner, p, 5)
	if err := svc.ConnectWifi(context.Background(), "wlan0", "HomeNet", "WPA2", "s3cret-pass"); err != nil {
		t.Fatalf("ConnectWifi: %v", err)
	}
	fullPath := p.NetworkConnectionsDir() + "/" + file1
	st, err := os.Stat(fullPath)
	if err != nil {
		t.Fatalf("keyfile not written: %v", err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0600 {
		t.Errorf("keyfile mode = %o, want 600", st.Mode().Perm())
	}
	data, _ := os.ReadFile(fullPath)
	if string(data) != content1 {
		t.Errorf("keyfile content mismatch:\n%s", data)
	}
	calls := runner.Calls()
	if len(calls) != 2 {
		t.Fatalf("ConnectWifi calls = %+v", calls)
	}
	if strings.Join(calls[0].Args, " ") != "connection reload" {
		t.Errorf("reload call = %+v", calls[0])
	}
	if strings.Join(calls[1].Args, " ") != "--wait 35 connection up id "+id1 {
		t.Errorf("up call = %+v", calls[1])
	}
	for _, c := range calls {
		for _, a := range c.Args {
			if strings.Contains(a, "s3cret-pass") {
				t.Errorf("Wi-Fi password leaked into argv: %v", c.Args)
			}
		}
	}

	// Validation errors happen before writing files or calling nmcli.
	freshRoot := t.TempDir()
	runner2 := &testutil.FakeRunner{}
	svc2 := NewService(runner2, paths.New(freshRoot), 5)
	if err := svc2.ConnectWifi(context.Background(), "wlan0", "HomeNet", "WPA2", "short"); err == nil {
		t.Error("short Wi-Fi password accepted")
	}
	if len(runner2.Calls()) != 0 {
		t.Errorf("invalid credentials caused commands: %+v", runner2.Calls())
	}
	if _, err := os.Stat(paths.New(freshRoot).NetworkConnectionsDir()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("connections dir created for invalid credentials: %v", err)
	}
	// Activation failure is reported with context.
	failRunner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if strings.Contains(strings.Join(args, " "), "connection up") {
			return "Secrets were required, but not provided", errors.New("exit status 4")
		}
		return "", nil
	}}
	if err := NewService(failRunner, paths.New(t.TempDir()), 5).ConnectWifi(context.Background(), "wlan0", "HomeNet", "WPA2", "password1"); err == nil || !strings.Contains(err.Error(), "join Wi-Fi network") {
		t.Errorf("activation failure = %v", err)
	}
}

func TestConfigureEthernetDHCPAndStatic(t *testing.T) {
	p := paths.New(t.TempDir())
	runner := &testutil.FakeRunner{}
	svc := NewService(runner, p, 5)
	if err := svc.ConfigureEthernet(context.Background(), "eth0", ModeDHCP, IPv4Config{}); err != nil {
		t.Fatalf("ConfigureEthernet DHCP: %v", err)
	}
	calls := runner.Calls()
	if len(calls) != 3 {
		t.Fatalf("DHCP calls = %+v", calls)
	}
	wantDelete := "connection delete oldpc2cloud-ethernet-eth0"
	wantAdd := "connection add type ethernet ifname eth0 con-name oldpc2cloud-ethernet-eth0 ipv4.method auto connection.autoconnect yes"
	wantUp := "--wait 35 connection up oldpc2cloud-ethernet-eth0"
	if strings.Join(calls[0].Args, " ") != wantDelete || strings.Join(calls[1].Args, " ") != wantAdd || strings.Join(calls[2].Args, " ") != wantUp {
		t.Errorf("DHCP nmcli calls:\n%v\n%v\n%v", calls[0].Args, calls[1].Args, calls[2].Args)
	}

	runner.Reset()
	err := svc.ConfigureEthernet(context.Background(), "eth0", ModeStatic, IPv4Config{Address: "192.168.1.50/24", Gateway: "192.168.1.1", DNS: []string{"9.9.9.9", "1.1.1.1"}})
	if err != nil {
		t.Fatalf("ConfigureEthernet static: %v", err)
	}
	calls = runner.Calls()
	wantStatic := "connection add type ethernet ifname eth0 con-name oldpc2cloud-ethernet-eth0 ipv4.method manual ipv4.addresses 192.168.1.50/24 ipv4.gateway 192.168.1.1 ipv4.dns 9.9.9.9 1.1.1.1 ipv4.ignore-auto-dns yes connection.autoconnect yes"
	if len(calls) != 3 || strings.Join(calls[1].Args, " ") != wantStatic {
		t.Errorf("static add call = %+v", calls)
	}

	// Invalid input never calls nmcli.
	runner.Reset()
	for _, tc := range []struct {
		dev, mode string
		cfg       IPv4Config
	}{
		{"bad device", ModeDHCP, IPv4Config{}},
		{"eth0", "bogus", IPv4Config{}},
		{"eth0", ModeStatic, IPv4Config{Address: "bad"}},
		{"eth0", ModeStatic, IPv4Config{Address: "192.168.1.50/24"}},
	} {
		if err := svc.ConfigureEthernet(context.Background(), tc.dev, tc.mode, tc.cfg); err == nil {
			t.Errorf("ConfigureEthernet(%+v) unexpectedly succeeded", tc)
		}
	}
	if len(runner.Calls()) != 0 {
		t.Errorf("invalid input caused nmcli calls: %+v", runner.Calls())
	}

	// nmcli add failure is returned.
	fail := NewService(&testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if len(args) > 1 && args[0] == "connection" && args[1] == "add" {
			return "permission denied", errors.New("exit status 1")
		}
		return "", nil
	}}, p, 5)
	if err := fail.ConfigureEthernet(context.Background(), "eth0", ModeDHCP, IPv4Config{}); err == nil || !strings.Contains(err.Error(), "create Ethernet profile") {
		t.Errorf("add failure = %v", err)
	}
}

func TestVerifyConnectivityUsesRealHTTP(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&hits, 1)
		if n == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	svc := NewService(&testutil.FakeRunner{}, paths.New("/"), 5)
	svc.HTTPClient = srv.Client()
	svc.VerifyRetryDelay = time.Millisecond
	svc.VerifyAttempts = 2
	if err := svc.VerifyConnectivity(context.Background(), srv.URL); err != nil {
		t.Fatalf("VerifyConnectivity after retry: %v", err)
	}
	if atomic.LoadInt32(&hits) != 2 {
		t.Errorf("hits = %d, want 2", hits)
	}

	// Permanent HTTP error is reported.
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer bad.Close()
	svc.HTTPClient = bad.Client()
	svc.VerifyAttempts = 1
	if err := svc.VerifyConnectivity(context.Background(), bad.URL); err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Errorf("HTTP failure error = %v", err)
	}

	// Unreachable server.
	svc.HTTPClient = &http.Client{Timeout: 2 * time.Second}
	svc.VerifyAttempts = 1
	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedURL := closed.URL
	closed.Close()
	if err := svc.VerifyConnectivity(context.Background(), closedURL); err == nil || !strings.Contains(err.Error(), "no internet connectivity") {
		t.Errorf("unreachable error = %v", err)
	}

	for _, raw := range []string{"", "not a url", "ftp://example.com/x", "http://", "/relative"} {
		if err := svc.VerifyConnectivity(context.Background(), raw); err == nil {
			t.Errorf("VerifyConnectivity(%q) unexpectedly succeeded", raw)
		}
	}
}

func TestRadioEthernetTogglesAndApplyChanges(t *testing.T) {
	runner := &testutil.FakeRunner{Handler: interfacesHandler}
	svc := NewService(runner, paths.New("/"), 5)
	ctx := context.Background()
	if err := svc.SetWifiEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetWifiEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	calls := runner.Calls()
	if len(calls) != 2 || strings.Join(calls[0].Args, " ") != "radio wifi off" || strings.Join(calls[1].Args, " ") != "radio wifi on" {
		t.Errorf("wifi radio calls = %+v", calls)
	}

	runner.Reset()
	if err := svc.SetEthernetEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	var managedCalls []string
	for _, c := range runner.Calls() {
		joined := strings.Join(c.Args, " ")
		if strings.HasPrefix(joined, "device set ") {
			managedCalls = append(managedCalls, joined)
		}
	}
	wantManaged := []string{"device set eth0 managed no", "device set usb0 managed no"}
	if strings.Join(managedCalls, "|") != strings.Join(wantManaged, "|") {
		t.Errorf("managed calls = %v, want %v", managedCalls, wantManaged)
	}

	// ApplyChanges with identical configs does nothing.
	runner.Reset()
	cur := &config.NetworkConfig{DHCP: true, WifiEnabled: true, EthernetEnabled: true}
	if errs := svc.ApplyChanges(ctx, cur, cur); len(errs) != 0 || len(runner.Calls()) != 0 {
		t.Errorf("same config caused actions: errs=%v calls=%+v", errs, runner.Calls())
	}
	// Changing Wi-Fi radio only calls radio off, not Ethernet management.
	runner.Reset()
	changed := *cur
	changed.WifiEnabled = false
	if errs := svc.ApplyChanges(ctx, cur, &changed); len(errs) != 0 {
		t.Fatalf("ApplyChanges wifi: %v", errs)
	}
	calls = runner.Calls()
	if len(calls) != 1 || strings.Join(calls[0].Args, " ") != "radio wifi off" {
		t.Errorf("ApplyChanges wifi calls = %+v", calls)
	}
	// Changing Ethernet toggles managed state; errors are returned.
	failRunner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if strings.Contains(strings.Join(args, " "), "device status") {
			return interfacesHandler(name, args, input)
		}
		return "not authorized", errors.New("exit status 1")
	}}
	failSvc := NewService(failRunner, paths.New("/"), 5)
	ethChanged := *cur
	ethChanged.EthernetEnabled = false
	if errs := failSvc.ApplyChanges(ctx, cur, &ethChanged); len(errs) == 0 {
		t.Error("ApplyChanges did not report Ethernet toggle failure")
	}
	if errs := svc.ApplyChanges(ctx, cur, nil); len(errs) == 0 {
		t.Error("ApplyChanges accepted nil config")
	}
}
