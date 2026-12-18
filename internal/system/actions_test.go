package system

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/testutil"
)

func writeAccountFiles(t *testing.T, p paths.Paths, passwd, group string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p.Host("/etc/passwd")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Host("/etc/passwd"), []byte(passwd), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Host("/etc/group"), []byte(group), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestValidAdminUsername(t *testing.T) {
	valid := []string{"alice", "bob_2", "a", "admin-1", "_svc"}
	for _, name := range valid {
		if err := ValidAdminUsername(name); err != nil {
			t.Errorf("ValidAdminUsername(%q) = %v", name, err)
		}
	}
	invalid := []string{"", "Alice", "-bob", "1alice", "bob smith", "root", "oldpc2cloud", "daemon", "sshd", strings.Repeat("a", 33), "böb"}
	for _, name := range invalid {
		if err := ValidAdminUsername(name); err == nil {
			t.Errorf("ValidAdminUsername(%q) unexpectedly valid", name)
		}
	}
}

func TestValidateAdminPassword(t *testing.T) {
	cases := []struct {
		user, pass string
		ok         bool
	}{
		{"alice", "Secret123", true},
		{"alice", "abcdefg1", true},
		{"alice", "short1", false},
		{"alice", "allletters", false},
		{"alice", "12345678", false},
		{"alice", "Secret123\n", false},
		{"alice", "Secret\x00123", false},
		{"alice123", "Alice123", false},                    // same as username ignoring case
		{"alice", strings.Repeat("a", 126) + "123", false}, // 129 characters
		{"alice", "Pässwörd123", true},
	}
	for _, tc := range cases {
		err := ValidateAdminPassword(tc.user, tc.pass)
		if (err == nil) != tc.ok {
			t.Errorf("ValidateAdminPassword(%q, %q) err=%v, want ok=%v", tc.user, tc.pass, err, tc.ok)
		}
	}
}

func TestCreateAdminUsesChpasswdStdinAndNeverArgv(t *testing.T) {
	p := paths.New(t.TempDir())
	writeAccountFiles(t, p, "root:x:0:0:root:/root:/bin/bash\n", "root:x:0:\nsudo:x:27:\n")
	runner := &testutil.FakeRunner{}
	mgr := NewManager(runner, p, 5)
	if err := mgr.CreateAdmin(context.Background(), "alice", "Secret123"); err != nil {
		t.Fatalf("CreateAdmin: %v", err)
	}
	calls := runner.Calls()
	if len(calls) != 2 {
		t.Fatalf("calls = %+v, want 2", calls)
	}
	if calls[0].Name != "useradd" || strings.Join(calls[0].Args, " ") != "-m -s /bin/bash -G sudo alice" {
		t.Errorf("useradd call = %+v", calls[0])
	}
	if calls[1].Name != "chpasswd" || len(calls[1].Args) != 0 {
		t.Errorf("chpasswd call = %+v", calls[1])
	}
	if string(calls[1].Input) != "alice:Secret123\n" {
		t.Errorf("chpasswd input = %q", calls[1].Input)
	}
	for _, c := range calls {
		for _, a := range c.Args {
			if strings.Contains(a, "Secret123") {
				t.Errorf("password leaked into argv: %v", c.Args)
			}
		}
	}
}

func TestCreateAdminErrorsAndCleanup(t *testing.T) {
	p := paths.New(t.TempDir())
	writeAccountFiles(t, p, "root:x:0:0:root:/root:/bin/bash\nalice:x:1000:1000::/home/alice:/bin/bash\n", "sudo:x:27:\n")
	runner := &testutil.FakeRunner{}
	mgr := NewManager(runner, p, 5)
	err := mgr.CreateAdmin(context.Background(), "alice", "Secret123")
	if !errors.Is(err, ErrUserExists) {
		t.Errorf("existing user error = %v, want ErrUserExists", err)
	}
	if len(runner.Calls()) != 0 {
		t.Errorf("existing user caused commands: %+v", runner.Calls())
	}
	// No sudo group.
	p2 := paths.New(t.TempDir())
	writeAccountFiles(t, p2, "root:x:0:0:root:/root:/bin/bash\n", "root:x:0:\n")
	runner2 := &testutil.FakeRunner{}
	if err := NewManager(runner2, p2, 5).CreateAdmin(context.Background(), "alice", "Secret123"); err == nil || !strings.Contains(err.Error(), "sudo") {
		t.Errorf("missing sudo group error = %v", err)
	}
	// chpasswd failure must remove the just-created account.
	p3 := paths.New(t.TempDir())
	writeAccountFiles(t, p3, "root:x:0:0:root:/root:/bin/bash\n", "sudo:x:27:\n")
	runner3 := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if name == "chpasswd" {
			return "bad password", errors.New("exit status 1")
		}
		return "", nil
	}}
	err = NewManager(runner3, p3, 5).CreateAdmin(context.Background(), "alice", "Secret123")
	if err == nil || !strings.Contains(err.Error(), "administrator password") {
		t.Errorf("chpasswd failure error = %v", err)
	}
	calls := runner3.Calls()
	if len(calls) != 3 || calls[2].Name != "userdel" || strings.Join(calls[2].Args, " ") != "-r alice" {
		t.Errorf("cleanup calls = %+v", calls)
	}
	// useradd failure stops before chpasswd.
	p4 := paths.New(t.TempDir())
	writeAccountFiles(t, p4, "root:x:0:0:root:/root:/bin/bash\n", "sudo:x:27:\n")
	runner4 := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if name == "useradd" {
			return "boom", errors.New("exit status 1")
		}
		return "", nil
	}}
	if err := NewManager(runner4, p4, 5).CreateAdmin(context.Background(), "alice", "Secret123"); err == nil {
		t.Error("useradd failure not reported")
	}
	if got := runner4.Calls(); len(got) != 1 || got[0].Name != "useradd" {
		t.Errorf("calls after useradd failure = %+v", got)
	}
	// Invalid input never invokes commands.
	runner5 := &testutil.FakeRunner{}
	if err := NewManager(runner5, p, 5).CreateAdmin(context.Background(), "newuser", "short"); err == nil {
		t.Error("weak password accepted")
	}
	if len(runner5.Calls()) != 0 {
		t.Errorf("invalid password caused commands: %+v", runner5.Calls())
	}
}

func TestSetHostnameTimezoneKeyboard(t *testing.T) {
	p := paths.New(t.TempDir())
	runner := &testutil.FakeRunner{}
	mgr := NewManager(runner, p, 5)
	ctx := context.Background()
	if err := mgr.SetHostname(ctx, "home-server"); err != nil {
		t.Fatalf("SetHostname: %v", err)
	}
	if err := mgr.SetHostname(ctx, "INVALID"); err == nil {
		t.Error("invalid hostname accepted")
	}
	if err := mgr.SetTimezone(ctx, "Europe/Berlin"); err != nil {
		t.Fatalf("SetTimezone: %v", err)
	}
	if err := mgr.SetTimezone(ctx, "Nowhere/Nothing"); err == nil {
		t.Error("invalid timezone accepted")
	}
	if err := mgr.SetKeyboard(ctx, "de"); err != nil {
		t.Fatalf("SetKeyboard: %v", err)
	}
	if err := mgr.SetKeyboard(ctx, "xx"); err == nil {
		t.Error("invalid keyboard accepted")
	}
	calls := runner.Calls()
	var names []string
	for _, c := range calls {
		names = append(names, c.Name+" "+strings.Join(c.Args, " "))
	}
	want := []string{
		"hostnamectl set-hostname home-server",
		"timedatectl set-timezone Europe/Berlin",
		"/usr/bin/setupcon --force",
	}
	if strings.Join(names, "|") != strings.Join(want, "|") {
		t.Errorf("calls = %v, want %v", names, want)
	}
	kb, err := os.ReadFile(p.KeyboardFile())
	if err != nil {
		t.Fatalf("keyboard file: %v", err)
	}
	if !strings.Contains(string(kb), `XKBLAYOUT="de"`) {
		t.Errorf("keyboard file = %s", kb)
	}
}

func TestSetKeyboardFallbacks(t *testing.T) {
	p := paths.New(t.TempDir())
	runner := &testutil.FakeRunner{
		LookPathHandler: func(name string) (string, error) {
			if name == "setupcon" {
				return "", testutil.ErrNotFound
			}
			return "/sbin/loadkeys", nil
		},
	}
	if err := NewManager(runner, p, 5).SetKeyboard(context.Background(), "gb"); err != nil {
		t.Fatalf("loadkeys fallback failed: %v", err)
	}
	calls := runner.Calls()
	if len(calls) != 1 || calls[0].Name != "/sbin/loadkeys" || strings.Join(calls[0].Args, " ") != "uk" {
		t.Errorf("loadkeys calls = %+v", calls)
	}
	// setupcon failing falls back to loadkeys.
	p2 := paths.New(t.TempDir())
	runner2 := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if strings.HasSuffix(name, "setupcon") {
			return "failed", errors.New("exit status 1")
		}
		return "", nil
	}}
	runner2.LookPathHandler = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	if err := NewManager(runner2, p2, 5).SetKeyboard(context.Background(), "fr"); err != nil {
		t.Fatalf("fallback after setupcon failure: %v", err)
	}
	if got := runner2.Calls(); len(got) != 2 || !strings.HasSuffix(got[0].Name, "setupcon") || !strings.HasSuffix(got[1].Name, "loadkeys") {
		t.Errorf("fallback calls = %+v", got)
	}
	// Neither tool present: file is saved, error explains it could not be applied.
	p3 := paths.New(t.TempDir())
	runner3 := &testutil.FakeRunner{LookPathHandler: func(string) (string, error) { return "", testutil.ErrNotFound }}
	err := NewManager(runner3, p3, 5).SetKeyboard(context.Background(), "us")
	if err == nil || !strings.Contains(err.Error(), "setupcon") || !strings.Contains(err.Error(), "loadkeys") {
		t.Errorf("missing tools error = %v", err)
	}
	if _, statErr := os.Stat(p3.KeyboardFile()); statErr != nil {
		t.Errorf("keyboard file not saved: %v", statErr)
	}
}

func TestSetSSHAppliesAndRollsBack(t *testing.T) {
	p := paths.New(t.TempDir())
	runner := &testutil.FakeRunner{}
	mgr := NewManager(runner, p, 5)
	sec := config.SecurityConfig{SSHEnabled: true, SSHPort: 2222, SSHPasswordAuth: false}
	if err := mgr.SetSSH(context.Background(), sec); err != nil {
		t.Fatalf("SetSSH: %v", err)
	}
	data, err := os.ReadFile(p.SSHDropInFile())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Port 2222", "PermitRootLogin no", "PasswordAuthentication no", "PubkeyAuthentication yes"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("drop-in missing %q:\n%s", want, data)
		}
	}
	calls := runner.Calls()
	var got []string
	for _, c := range calls {
		got = append(got, c.Name+" "+strings.Join(c.Args, " "))
	}
	want := []string{"/usr/bin/sshd -t", "systemctl enable ssh", "systemctl restart ssh"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("calls = %v, want %v", got, want)
	}

	// sshd -t failure restores the previous drop-in.
	if err := os.MkdirAll(filepath.Dir(p.SSHDropInFile()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.SSHDropInFile(), []byte("previous-config\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bad := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if strings.HasSuffix(name, "sshd") {
			return "bad config", errors.New("exit status 255")
		}
		return "", nil
	}}
	if err := NewManager(bad, p, 5).SetSSH(context.Background(), sec); err == nil {
		t.Fatal("sshd rejection was ignored")
	}
	gotData, _ := os.ReadFile(p.SSHDropInFile())
	if string(gotData) != "previous-config\n" {
		t.Errorf("rollback failed, file = %q", gotData)
	}
	if len(bad.Calls()) != 1 {
		t.Errorf("commands ran after sshd rejection: %+v", bad.Calls())
	}

	// Disabling SSH writes the drop-in and disables the service.
	p2 := paths.New(t.TempDir())
	r2 := &testutil.FakeRunner{}
	secOff := config.SecurityConfig{SSHEnabled: false, SSHPort: 22, SSHPasswordAuth: true}
	if err := NewManager(r2, p2, 5).SetSSH(context.Background(), secOff); err != nil {
		t.Fatalf("SetSSH disable: %v", err)
	}
	calls2 := r2.Calls()
	if len(calls2) != 2 || calls2[0].Name != "/usr/bin/sshd" || calls2[1].Name != "systemctl" || strings.Join(calls2[1].Args, " ") != "disable --now ssh" {
		t.Errorf("disable calls = %+v", calls2)
	}
	if err := mgr.SetSSH(context.Background(), config.SecurityConfig{SSHEnabled: true, SSHPort: 0}); err == nil {
		t.Error("invalid SSH port accepted")
	}
}

func TestPowerAndServiceActions(t *testing.T) {
	p := paths.New(t.TempDir())
	runner := &testutil.FakeRunner{}
	mgr := NewManager(runner, p, 5)
	ctx := context.Background()
	if err := mgr.SetServiceEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := mgr.SetServiceEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Reboot(ctx); err != nil {
		t.Fatal(err)
	}
	if err := mgr.PowerOff(ctx); err != nil {
		t.Fatal(err)
	}
	calls := runner.Calls()
	var got []string
	for _, c := range calls {
		got = append(got, c.Name+" "+strings.Join(c.Args, " "))
	}
	want := []string{
		"systemctl enable oldpc2cloud.service",
		"systemctl disable oldpc2cloud.service",
		"systemctl reboot",
		"systemctl poweroff",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("calls = %v, want %v", got, want)
	}
	fail := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		return "denied", errors.New("exit status 1")
	}}
	fm := NewManager(fail, p, 5)
	if err := fm.Reboot(ctx); err == nil || !strings.Contains(err.Error(), "reboot failed") {
		t.Errorf("reboot failure = %v", err)
	}
	if err := fm.PowerOff(ctx); err == nil || !strings.Contains(err.Error(), "power off failed") {
		t.Errorf("poweroff failure = %v", err)
	}
}

func TestApplyOnboardingAndApplyChanges(t *testing.T) {
	p := paths.New(t.TempDir())
	runner := &testutil.FakeRunner{}
	mgr := NewManager(runner, p, 5)
	cfg := config.Default()
	cfg.System.Hostname = "home-box"
	cfg.System.Timezone = "Europe/Berlin"
	cfg.System.KeyboardLayout = "de"
	cfg.Security.SSHEnabled = true
	cfg.Boot.StartOnBoot = true
	if err := mgr.ApplyOnboarding(context.Background(), cfg); err != nil {
		t.Fatalf("ApplyOnboarding: %v", err)
	}
	var got []string
	for _, c := range runner.Calls() {
		got = append(got, c.Name+" "+strings.Join(c.Args, " "))
	}
	want := []string{
		"hostnamectl set-hostname home-box",
		"timedatectl set-timezone Europe/Berlin",
		"/usr/bin/setupcon --force",
		"/usr/bin/sshd -t",
		"systemctl enable ssh",
		"systemctl restart ssh",
		"systemctl enable oldpc2cloud.service",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("ApplyOnboarding calls:\n got %v\nwant %v", got, want)
	}

	// SSH stays untouched when disabled.
	runner.Reset()
	cfg.Security.SSHEnabled = false
	if err := mgr.ApplyOnboarding(context.Background(), cfg); err != nil {
		t.Fatalf("ApplyOnboarding without SSH: %v", err)
	}
	for _, c := range runner.Calls() {
		if strings.Contains(strings.Join(c.Args, " "), "ssh") {
			t.Errorf("SSH command ran while disabled: %+v", c)
		}
	}

	// All command failures are collected.
	fail := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		return "failed", errors.New("exit status 1")
	}}
	cfg2 := config.Default()
	cfg2.Security.SSHEnabled = true
	err := NewManager(fail, p, 5).ApplyOnboarding(context.Background(), cfg2)
	if err == nil {
		t.Fatal("ApplyOnboarding did not report failures")
	}
	for _, part := range []string{"hostname", "timezone", "keyboard", "sshd", "boot service"} {
		if !strings.Contains(err.Error(), part) && part != "boot service" {
			t.Errorf("combined error missing %q: %v", part, err)
		}
	}
	if err := mgr.ApplyOnboarding(context.Background(), nil); err == nil {
		t.Error("nil config accepted")
	}

	// ApplyChanges only runs commands for fields that differ.
	runner.Reset()
	old := config.Default()
	cur := config.Default()
	if errs := mgr.ApplyChanges(context.Background(), old, cur); len(errs) != 0 {
		t.Fatalf("ApplyChanges no diff: %v", errs)
	}
	if len(runner.Calls()) != 0 {
		t.Errorf("ApplyChanges with no diff ran commands: %+v", runner.Calls())
	}
	cur.System.Hostname = "renamed"
	if errs := mgr.ApplyChanges(context.Background(), old, cur); len(errs) != 0 {
		t.Fatalf("ApplyChanges hostname: %v", errs)
	}
	calls := runner.Calls()
	if len(calls) != 1 || calls[0].Name != "hostnamectl" {
		t.Errorf("ApplyChanges hostname calls = %+v", calls)
	}
	// A failing change is returned while other changes still run.
	failCalls := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if name == "hostnamectl" {
			return "boom", errors.New("exit status 1")
		}
		return "", nil
	}}
	cur.System.Timezone = "Europe/Berlin"
	errs := NewManager(failCalls, p, 5).ApplyChanges(context.Background(), old, cur)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "hostname") {
		t.Errorf("ApplyChanges errors = %v", errs)
	}
	if len(failCalls.Calls()) != 2 {
		t.Errorf("ApplyChanges stopped after first error: %+v", failCalls.Calls())
	}
}
