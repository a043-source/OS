package modules

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/testutil"
)

func tarGzPkg(t *testing.T, files map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	tw.Close()
	gz.Close()
	p := filepath.Join(t.TempDir(), "pkg.tar.gz")
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestInstallFromPackage(t *testing.T) {
	runner := &testutil.FakeRunner{}
	p := paths.New(t.TempDir())
	m := NewManager(runner, p, "0.1.0", 5)
	manifest := `{"schema_version":1,"id":"file-server","name":"File Server","version":"1.2.0","description":"Serves files","compatibility":{"architectures":["any"],"min_oldpc2cloud":"0.1.0"},"dependencies":[],"config_defaults":"defaults.json"}`
	pkg := tarGzPkg(t, map[string]string{
		"module.json":                            manifest,
		"defaults.json":                          `{"port":8080}`,
		"install.sh":                             "#!/bin/sh\necho started\n",
		"oldpc2cloud-module-file-server.service": "[Unit]\nDescription=File Server\n[Service]\nExecStart=/bin/sh install.sh\n",
	})

	mod, err := m.Install(context.Background(), pkg, "file-server", true)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if mod.ID != "file-server" || mod.Version != "1.2.0" || !mod.UnitInstalled {
		t.Fatalf("installed module = %+v", mod)
	}
	// Files are in place and the service was enabled and started.
	if _, err := os.Stat(filepath.Join(p.ModulesDir(), "file-server", "module.json")); err != nil {
		t.Errorf("module.json missing: %v", err)
	}
	if _, err := os.Stat(p.ModuleUnitFile("file-server")); err != nil {
		t.Errorf("unit file missing: %v", err)
	}
	if cfg, err := os.ReadFile(mod.ConfigPath); err != nil || string(cfg) != `{"port":8080}` {
		t.Errorf("config = %q, %v", cfg, err)
	}
	var sys []string
	for _, c := range runner.CallsNamed("systemctl") {
		sys = append(sys, strings.Join(c.Args, " "))
	}
	joined := strings.Join(sys, ";")
	for _, want := range []string{"daemon-reload", "enable oldpc2cloud-module-file-server.service", "start oldpc2cloud-module-file-server.service"} {
		if !strings.Contains(joined, want) {
			t.Errorf("systemctl calls %q missing %q", joined, want)
		}
	}
	// The installed module is found by a fresh scan.
	mods, issues := m.Scan()
	if len(issues) != 0 || len(mods) != 1 || mods[0].ID != "file-server" {
		t.Fatalf("scan after install = %+v, %v", mods, issues)
	}
	// Installing the same module again is refused.
	if _, err := m.Install(context.Background(), pkg, "file-server", true); err == nil {
		t.Error("second install accepted")
	}
}

func TestInstallRejectsBadPackages(t *testing.T) {
	p := paths.New(t.TempDir())
	m := NewManager(&testutil.FakeRunner{}, p, "0.1.0", 5)
	good := `{"schema_version":1,"id":"bad-mod","name":"Bad","version":"1.0.0","description":"x","compatibility":{"architectures":["any"],"min_oldpc2cloud":"0.1.0"},"dependencies":[]}`

	cases := map[string]map[string]string{
		"no manifest":    {"readme.txt": "hi"},
		"path traversal": {"module.json": good, "../escape.txt": "x"},
		"wrong id":       {"module.json": good},
		"missing config": {"module.json": strings.Replace(good, `"dependencies":[]`, `"dependencies":[],"config_defaults":"missing.json"`, 1)},
	}
	for name, files := range cases {
		pkg := tarGzPkg(t, files)
		wantID := "bad-mod"
		if name == "wrong id" {
			wantID = "other-mod"
		}
		if _, err := m.Install(context.Background(), pkg, wantID, true); err == nil {
			t.Errorf("%s: bad package accepted", name)
		}
	}
	// Nothing is left behind in the modules directory.
	if entries, _ := os.ReadDir(p.ModulesDir()); len(entries) != 0 {
		t.Errorf("failed installs left files: %v", entries)
	}
}

func TestInstallRollsBackWhenServiceFails(t *testing.T) {
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if name == "systemctl" && len(args) > 0 && args[0] == "enable" {
			return "", os.ErrPermission
		}
		return "", nil
	}}
	p := paths.New(t.TempDir())
	m := NewManager(runner, p, "0.1.0", 5)
	manifest := `{"schema_version":1,"id":"roll-me","name":"Roll","version":"1.0.0","description":"x","compatibility":{"architectures":["any"],"min_oldpc2cloud":"0.1.0"},"dependencies":[]}`
	pkg := tarGzPkg(t, map[string]string{
		"module.json":                        manifest,
		"oldpc2cloud-module-roll-me.service": "[Unit]\nDescription=Roll\n[Service]\nExecStart=/bin/true\n",
	})
	if _, err := m.Install(context.Background(), pkg, "roll-me", true); err == nil {
		t.Fatal("install succeeded although enable failed")
	}
	if _, err := os.Stat(filepath.Join(p.ModulesDir(), "roll-me")); err == nil {
		t.Error("module directory stayed after failed install")
	}
	if _, err := os.Stat(p.ModuleUnitFile("roll-me")); err == nil {
		t.Error("unit file stayed after failed install")
	}
}
