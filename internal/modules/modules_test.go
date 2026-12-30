package modules

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/testutil"
)

func manifestFor(id, name, version string) Manifest {
	return Manifest{
		SchemaVersion: 1,
		ID:            id,
		Name:          name,
		Version:       version,
		Description:   "A real test module used to exercise the module manager.",
		Compatibility: Compatibility{Architectures: []string{"amd64", "x86_64", "any"}, MinOldPC2Cloud: "0.1.0"},
	}
}

func writeModule(t *testing.T, p paths.Paths, id string, m Manifest, files map[string]string) {
	t.Helper()
	dir := filepath.Join(p.ModulesDir(), id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "module.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		full := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func installUnit(t *testing.T, p paths.Paths, id string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p.ModuleUnitFile(id)), 0o755); err != nil {
		t.Fatal(err)
	}
	unit := "[Unit]\nDescription=Test module\n[Service]\nExecStart=/bin/true\n"
	if err := os.WriteFile(p.ModuleUnitFile(id), []byte(unit), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestValidateManifest(t *testing.T) {
	app := "0.1.0"
	valid := []Manifest{
		manifestFor("file-server", "File Server", "1.0.0"),
		{SchemaVersion: 1, ID: "ab", Name: "AB", Version: "0.1.0-beta.1", Description: "d", Compatibility: Compatibility{Architectures: []string{"any"}, MinOldPC2Cloud: "0.1.0"}},
	}
	if valid[0].Compatibility.Architectures[0] != "amd64" || runtime.GOARCH != "amd64" {
		// The suite targets amd64; if run elsewhere the "any" entry still validates.
	}
	for _, m := range valid {
		if err := ValidateManifest(&m, app); err != nil {
			t.Errorf("valid manifest %q rejected: %v", m.ID, err)
		}
	}
	otherArch := "i386"
	if runtime.GOARCH == "386" {
		otherArch = "arm64"
	}
	mutate := []struct {
		name string
		fn   func(*Manifest)
	}{
		{"nil-safe schema", func(m *Manifest) { m.SchemaVersion = 2 }},
		{"short id", func(m *Manifest) { m.ID = "a" }},
		{"uppercase id", func(m *Manifest) { m.ID = "Bad-ID" }},
		{"bad path chars", func(m *Manifest) { m.ID = "bad/id" }},
		{"empty name", func(m *Manifest) { m.Name = "  " }},
		{"long name", func(m *Manifest) { m.Name = strings.Repeat("n", 61) }},
		{"bad version", func(m *Manifest) { m.Version = "1.0" }},
		{"empty description", func(m *Manifest) { m.Description = "" }},
		{"long description", func(m *Manifest) { m.Description = strings.Repeat("d", 401) }},
		{"long maintainer", func(m *Manifest) { m.Maintainer = strings.Repeat("m", 121) }},
		{"missing min app", func(m *Manifest) { m.Compatibility.MinOldPC2Cloud = "" }},
		{"bad min app", func(m *Manifest) { m.Compatibility.MinOldPC2Cloud = "next" }},
		{"app too old", func(m *Manifest) { m.Compatibility.MinOldPC2Cloud = "9.0.0" }},
		{"no architectures", func(m *Manifest) { m.Compatibility.Architectures = nil }},
		{"wrong architecture", func(m *Manifest) { m.Compatibility.Architectures = []string{otherArch} }},
		{"invalid dep", func(m *Manifest) { m.Dependencies = []string{"Bad Dep"} }},
		{"self dependency", func(m *Manifest) { m.Dependencies = []string{m.ID} }},
		{"duplicate dependency", func(m *Manifest) { m.Dependencies = []string{"other", "other"} }},
		{"absolute defaults", func(m *Manifest) { m.ConfigDefaults = "/etc/passwd" }},
		{"nested defaults", func(m *Manifest) { m.ConfigDefaults = "sub/defaults.json" }},
		{"dotdot defaults", func(m *Manifest) { m.ConfigDefaults = "../defaults.json" }},
		{"hidden defaults", func(m *Manifest) { m.ConfigDefaults = ".defaults" }},
	}
	for _, tc := range mutate {
		m := manifestFor("good-mod", "Good Module", "1.0.0")
		tc.fn(&m)
		if err := ValidateManifest(&m, app); err == nil {
			t.Errorf("%s: invalid manifest accepted", tc.name)
		}
	}
	if err := ValidateManifest(nil, app); err == nil {
		t.Error("nil manifest accepted")
	}
	if err := ValidateManifest(ptrManifest(manifestFor("good-mod", "Good Module", "1.0.0")), "not-semver"); err == nil {
		t.Error("invalid app version accepted")
	}
	// Architecture aliases.
	m := manifestFor("good-mod", "Good Module", "1.0.0")
	m.Compatibility.Architectures = []string{"any"}
	if err := ValidateManifest(&m, app); err != nil {
		t.Errorf("any architecture rejected: %v", err)
	}
	return
}

func ptrManifest(m Manifest) *Manifest { return &m }

func TestParseSemverAndCompare(t *testing.T) {
	a, err := ParseSemver("v1.2.3-beta.1")
	if err != nil || a.Major != 1 || a.Minor != 2 || a.Patch != 3 || a.Pre != "beta.1" {
		t.Errorf("ParseSemver = %+v, %v", a, err)
	}
	for _, bad := range []string{"", "1", "1.2", "1.2.x", "1.2.3.4", "v", "1.2.3-"} {
		if _, err := ParseSemver(bad); err == nil {
			t.Errorf("ParseSemver(%q) unexpectedly succeeded", bad)
		}
	}
	rel, _ := ParseSemver("1.2.3")
	pre, _ := ParseSemver("1.2.3-beta.1")
	older, _ := ParseSemver("1.2.2")
	newer, _ := ParseSemver("1.10.0")
	if pre.Compare(rel) != -1 || rel.Compare(pre) != 1 || rel.Compare(rel) != 0 {
		t.Error("prerelease ordering wrong")
	}
	if older.Compare(rel) != -1 || newer.Compare(rel) != 1 {
		t.Error("version numeric ordering wrong")
	}
}

func createSymlink(t *testing.T, target, link string) bool {
	t.Helper()
	if err := os.Symlink(target, link); err == nil {
		return true
	} else if runtime.GOOS != "windows" || !strings.Contains(strings.ToLower(err.Error()), "required privilege") {
		t.Fatal(err)
	} else {
		t.Logf("skipping symlink coverage; Windows symlink privilege is unavailable: %v", err)
	}
	return false
}

func TestScanRegistryReportsRealIssues(t *testing.T) {
	p := paths.New(t.TempDir())
	// Missing directory is an empty registry.
	mgr := NewManager(&testutil.FakeRunner{}, p, "0.1.0", 5)
	mods, issues := mgr.Scan()
	if len(mods) != 0 || len(issues) != 0 {
		t.Fatalf("missing modules dir: mods=%v issues=%v", mods, issues)
	}

	alpha := manifestFor("alpha", "Alpha Server", "1.2.0")
	alpha.Dependencies = []string{"beta", "missing-one"}
	writeModule(t, p, "alpha", alpha, nil)
	installUnit(t, p, "alpha")
	beta := manifestFor("beta", "beta files", "0.9.0")
	beta.ConfigDefaults = "defaults.json"
	writeModule(t, p, "beta", beta, map[string]string{"defaults.json": `{"enabled": true}`})

	// Issues: invalid manifest JSON, missing manifest, incompatible arch, symlink.
	writeModule(t, p, "broken", alpha, nil)
	if err := os.WriteFile(filepath.Join(p.ModulesDir(), "broken", "module.json"), []byte("{nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(p.ModulesDir(), "missing-manifest"), 0o755); err != nil {
		t.Fatal(err)
	}
	badArch := manifestFor("wrong-arch", "Wrong Arch", "1.0.0")
	otherArch := "s390x"
	if runtime.GOARCH == "s390x" {
		otherArch = "ppc64le"
	}
	badArch.Compatibility.Architectures = []string{otherArch}
	writeModule(t, p, "wrong-arch", badArch, nil)
	linkedCreated := createSymlink(t, filepath.Join(p.ModulesDir(), "alpha"), filepath.Join(p.ModulesDir(), "linked"))
	// Non-directory files and hidden directories are ignored without issues.
	if err := os.WriteFile(filepath.Join(p.ModulesDir(), "README.md"), []byte("docs"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(p.ModulesDir(), ".hidden"), 0o755); err != nil {
		t.Fatal(err)
	}

	mods, issues = mgr.Scan()
	if len(mods) != 2 {
		t.Fatalf("mods = %+v, want 2", mods)
	}
	wantIssues := 3
	if linkedCreated {
		wantIssues++
	}
	if len(issues) != wantIssues {
		for _, is := range issues {
			t.Logf("issue: %v", is)
		}
		t.Fatalf("issues = %d, want %d", len(issues), wantIssues)
	}
	// Sorted case-insensitively by name: "Alpha Server" before "beta files".
	if mods[0].ID != "alpha" || mods[1].ID != "beta" {
		t.Errorf("module order = %s, %s", mods[0].ID, mods[1].ID)
	}
	a := mods[0]
	if !a.UnitInstalled || a.Dir != filepath.Join(p.ModulesDir(), "alpha") || a.Unit != "oldpc2cloud-module-alpha.service" {
		t.Errorf("alpha fields wrong: %+v", a)
	}
	if strings.Join(a.MissingDependencies, ",") != "missing-one" {
		t.Errorf("alpha missing deps = %v", a.MissingDependencies)
	}
	b := mods[1]
	if b.UnitInstalled || b.ConfigDefaultsPath != filepath.Join(p.ModulesDir(), "beta", "defaults.json") || len(b.MissingDependencies) != 0 {
		t.Errorf("beta fields wrong: %+v", b)
	}
	issueTexts := ""
	for _, is := range issues {
		issueTexts += is.Error() + "\n"
	}
	wantIssueTexts := []string{"broken", "missing-manifest", "wrong-arch"}
	if linkedCreated {
		wantIssueTexts = append(wantIssueTexts, "linked", "symlink")
	}
	for _, want := range wantIssueTexts {
		if !strings.Contains(issueTexts, want) {
			t.Errorf("issues missing %q:\n%s", want, issueTexts)
		}
	}
	if Missing := MissingDependenciesFor(Module{Manifest: alpha}, mods); strings.Join(Missing, ",") != "missing-one" {
		t.Errorf("MissingDependenciesFor = %v", Missing)
	}
}

func TestScanValidatesConfigDefaultsAndDirectoryName(t *testing.T) {
	p := paths.New(t.TempDir())
	mgr := NewManager(&testutil.FakeRunner{}, p, "0.1.0", 5)
	good := manifestFor("good-one", "Good", "1.0.0")
	good.ConfigDefaults = "defaults.json"
	writeModule(t, p, "good-one", good, map[string]string{"defaults.json": `{"a": 1}`})
	badJSON := manifestFor("bad-defaults", "Bad Defaults", "1.0.0")
	badJSON.ConfigDefaults = "defaults.json"
	writeModule(t, p, "bad-defaults", badJSON, map[string]string{"defaults.json": `{not json`})
	nonObject := manifestFor("array-defaults", "Array Defaults", "1.0.0")
	nonObject.ConfigDefaults = "defaults.json"
	writeModule(t, p, "array-defaults", nonObject, map[string]string{"defaults.json": `[1, 2]`})
	missing := manifestFor("missing-defaults", "Missing Defaults", "1.0.0")
	missing.ConfigDefaults = "defaults.json"
	writeModule(t, p, "missing-defaults", missing, nil)
	// Module whose manifest id does not match its directory name.
	writeModule(t, p, "directory-name", manifestFor("different-id", "Mismatch", "1.0.0"), nil)
	// Manifest defaults file must be a regular file inside the dir.
	symlinked := manifestFor("symlink-defaults", "Symlink Defaults", "1.0.0")
	symlinked.ConfigDefaults = "defaults.json"
	writeModule(t, p, "symlink-defaults", symlinked, nil)
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, []byte(`{"x":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	createSymlink(t, outside, filepath.Join(p.ModulesDir(), "symlink-defaults", "defaults.json"))

	mods, issues := mgr.Scan()
	if len(mods) != 1 || mods[0].ID != "good-one" {
		t.Fatalf("mods = %+v, want only good-one", mods)
	}
	if len(issues) != 5 {
		for _, is := range issues {
			t.Logf("issue: %v", is)
		}
		t.Fatalf("issues = %d, want 5", len(issues))
	}
	text := ""
	for _, is := range issues {
		text += is.Error() + "\n"
	}
	for _, want := range []string{"bad-defaults", "array-defaults", "missing-defaults", "directory-name", "symlink-defaults", "must match its directory name"} {
		if !strings.Contains(text, want) {
			t.Errorf("issues missing %q:\n%s", want, text)
		}
	}
}

func TestStatusAndServiceLifecycle(t *testing.T) {
	p := paths.New(t.TempDir())
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if strings.Join(args, " ") == "show oldpc2cloud-module-alpha.service --property=LoadState,ActiveState,SubState,UnitFileState --no-pager" {
			return "LoadState=loaded\nActiveState=active\nSubState=running\nUnitFileState=enabled\nUnknownProperty=ignored\n", nil
		}
		if name == "journalctl" {
			return "line one\nline two\n", nil
		}
		return "", nil
	}}
	mgr := NewManager(runner, p, "0.1.0", 5)
	ctx := context.Background()
	mod := Module{Manifest: manifestFor("alpha", "Alpha", "1.0.0"), Unit: "oldpc2cloud-module-alpha.service", UnitPath: p.ModuleUnitFile("alpha")}

	// No unit installed: status is stable and no command runs.
	st, err := mgr.Status(ctx, mod)
	if err != nil || st.ActiveState != "inactive" || st.UnitFileState != "not-installed" || len(runner.Calls()) != 0 {
		t.Errorf("no-unit status = %+v, %v, calls=%v", st, err, runner.Calls())
	}
	// Service actions before unit installation fail with no command.
	if err := mgr.Start(ctx, mod); err == nil {
		t.Error("Start succeeded without unit")
	}
	if err := mgr.Stop(ctx, mod); err == nil {
		t.Error("Stop succeeded without unit")
	}
	if err := mgr.Restart(ctx, mod); err == nil {
		t.Error("Restart succeeded without unit")
	}
	if _, err := mgr.Logs(ctx, mod, 50); err == nil {
		t.Error("Logs succeeded without unit")
	}
	if len(runner.Calls()) != 0 {
		t.Errorf("no-unit actions ran commands: %+v", runner.Calls())
	}

	installUnit(t, p, "alpha")
	mod.UnitInstalled = true
	st, err = mgr.Status(ctx, mod)
	if err != nil || st.LoadState != "loaded" || st.ActiveState != "active" || st.SubState != "running" || st.UnitFileState != "enabled" {
		t.Errorf("Status = %+v, %v", st, err)
	}
	if err := mgr.Start(ctx, mod); err != nil {
		t.Errorf("Start: %v", err)
	}
	if err := mgr.Stop(ctx, mod); err != nil {
		t.Errorf("Stop: %v", err)
	}
	if err := mgr.Restart(ctx, mod); err != nil {
		t.Errorf("Restart: %v", err)
	}
	logs, err := mgr.Logs(ctx, mod, 50)
	if err != nil || logs != "line one\nline two\n" {
		t.Errorf("Logs = %q, %v", logs, err)
	}
	if _, err := mgr.Logs(ctx, mod, 0); err != nil {
		t.Errorf("Logs default lines: %v", err)
	}
	var sytemctlCalls, journalCalls []string
	for _, c := range runner.Calls() {
		switch c.Name {
		case "systemctl":
			sytemctlCalls = append(sytemctlCalls, strings.Join(c.Args, " "))
		case "journalctl":
			journalCalls = append(journalCalls, strings.Join(c.Args, " "))
		}
	}
	wantSys := []string{
		"show oldpc2cloud-module-alpha.service --property=LoadState,ActiveState,SubState,UnitFileState --no-pager",
		"start oldpc2cloud-module-alpha.service",
		"stop oldpc2cloud-module-alpha.service",
		"restart oldpc2cloud-module-alpha.service",
	}
	if strings.Join(sytemctlCalls, "|") != strings.Join(wantSys, "|") {
		t.Errorf("systemctl calls = %v, want %v", sytemctlCalls, wantSys)
	}
	found50, found100 := false, false
	for _, j := range journalCalls {
		if j == "-u oldpc2cloud-module-alpha.service -n 50 --no-pager" {
			found50 = true
		}
		if j == "-u oldpc2cloud-module-alpha.service -n 100 --no-pager" {
			found100 = true
		}
	}
	if !found50 || !found100 {
		t.Errorf("journalctl calls = %v, want -n 50 and default -n 100", journalCalls)
	}

	// Missing dependencies block Start and Restart, but not Stop.
	depMod := mod
	depMod.MissingDependencies = []string{"missing-dep"}
	runner.Reset()
	if err := mgr.Start(ctx, depMod); err == nil || !strings.Contains(err.Error(), "missing-dep") {
		t.Errorf("Start with missing deps error = %v", err)
	}
	if err := mgr.Restart(ctx, depMod); err == nil || !strings.Contains(err.Error(), "missing-dep") {
		t.Errorf("Restart with missing deps error = %v", err)
	}
	if err := mgr.Stop(ctx, depMod); err != nil {
		t.Errorf("Stop with missing deps should work: %v", err)
	}
	if calls := runner.Calls(); len(calls) != 1 || calls[0].Args[0] != "stop" {
		t.Errorf("missing-dep calls = %+v", calls)
	}

	// Command failures are returned with context.
	failRunner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		return "Failed to start unit", errors.New("exit status 1")
	}}
	fm := NewManager(failRunner, p, "0.1.0", 5)
	if err := fm.Start(ctx, mod); err == nil || !strings.Contains(err.Error(), "systemctl start") {
		t.Errorf("start failure = %v", err)
	}
	if _, err := fm.Logs(ctx, mod, 10); err == nil || !strings.Contains(err.Error(), "read module logs") {
		t.Errorf("logs failure = %v", err)
	}
	if _, err := fm.Status(ctx, mod); err == nil || !strings.Contains(err.Error(), "query") {
		t.Errorf("status failure = %v", err)
	}
}

// rawOutputRunner returns collapsed output from Run (like ExecRunner.Run)
// and readable lines from RunRaw. It checks that Status and Logs use the raw
// output path.
type rawOutputRunner struct {
	*testutil.FakeRunner
	raw map[string]string
}

func (r *rawOutputRunner) RunRaw(ctx context.Context, name string, args ...string) (string, error) {
	return r.raw[name], nil
}

func TestStatusAndLogsUseRawOutput(t *testing.T) {
	p := paths.New(t.TempDir())
	fake := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if name == "systemctl" {
			return "LoadState=loaded ActiveState=active SubState=running UnitFileState=enabled", nil
		}
		return "line one line two", nil
	}}
	runner := &rawOutputRunner{
		FakeRunner: fake,
		raw: map[string]string{
			"systemctl":  "LoadState=loaded\nActiveState=active\nSubState=running\nUnitFileState=enabled\n",
			"journalctl": "line one\nline two\n",
		},
	}
	mgr := NewManager(runner, p, "0.1.0", 5)
	installUnit(t, p, "alpha")
	mod := Module{Manifest: manifestFor("alpha", "Alpha", "1.0.0"), Unit: "oldpc2cloud-module-alpha.service", UnitPath: p.ModuleUnitFile("alpha"), UnitInstalled: true}
	st, err := mgr.Status(context.Background(), mod)
	if err != nil || st.LoadState != "loaded" || st.ActiveState != "active" || st.SubState != "running" || st.UnitFileState != "enabled" {
		t.Errorf("Status = %+v, %v", st, err)
	}
	logs, err := mgr.Logs(context.Background(), mod, 50)
	if err != nil || logs != "line one\nline two\n" {
		t.Errorf("Logs = %q, %v", logs, err)
	}
}

func TestUninstallForUpdateKeepsState(t *testing.T) {
	p := paths.New(t.TempDir())
	runner := &testutil.FakeRunner{}
	mgr := NewManager(runner, p, "0.1.0", 5)
	writeModule(t, p, "file-cloud", manifestFor("file-cloud", "File Cloud", "1.0.0"), map[string]string{"bin/file-cloud": "data"})
	installUnit(t, p, "file-cloud")
	stateDir := filepath.Join(p.ModuleStateDir(), "file-cloud")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "config.json"), []byte(`{"x":1}`), 0o640); err != nil {
		t.Fatal(err)
	}
	mods, issues := mgr.Scan()
	if len(issues) != 0 || len(mods) != 1 {
		t.Fatalf("setup scan: mods=%v issues=%v", mods, issues)
	}
	if err := mgr.UninstallForUpdate(context.Background(), mods[0]); err != nil {
		t.Fatalf("UninstallForUpdate: %v", err)
	}
	if _, err := os.Stat(mods[0].Dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("module dir still exists: %v", err)
	}
	if _, err := os.Stat(mods[0].UnitPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("module unit still exists: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(stateDir, "config.json")); err != nil || string(data) != `{"x":1}` {
		t.Errorf("state config lost: %q, %v", data, err)
	}
	var got []string
	for _, c := range runner.Calls() {
		got = append(got, c.Name+" "+strings.Join(c.Args, " "))
	}
	want := []string{
		"systemctl disable --now oldpc2cloud-module-file-cloud.service",
		"systemctl daemon-reload",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("update uninstall calls = %v, want %v", got, want)
	}
}

func TestModuleConfigEnsureReadAndSafety(t *testing.T) {
	p := paths.New(t.TempDir())
	runner := &testutil.FakeRunner{}
	mgr := NewManager(runner, p, "0.1.0", 5)
	mod := Module{
		Manifest:           manifestFor("file-server", "File Server", "1.0.0"),
		Dir:                filepath.Join(p.ModulesDir(), "file-server"),
		ConfigDefaultsPath: filepath.Join(p.ModulesDir(), "file-server", "defaults.json"),
		ConfigPath:         filepath.Join(p.ModuleStateDir(), "file-server", "config.json"),
	}
	if err := os.MkdirAll(mod.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mod.ConfigDefaultsPath, []byte(`{"share_name": "files", "read_only": false}`), 0o644); err != nil {
		t.Fatal(err)
	}
	path, err := mgr.EnsureConfig(mod)
	if err != nil || path != mod.ConfigPath {
		t.Fatalf("EnsureConfig = %q, %v", path, err)
	}
	data, err := os.ReadFile(mod.ConfigPath)
	if err != nil || string(data) != `{"share_name": "files", "read_only": false}` {
		t.Fatalf("initialized config = %q, %v", data, err)
	}
	if st, _ := os.Stat(mod.ConfigPath); runtime.GOOS != "windows" && st.Mode().Perm() != 0o640 {
		t.Errorf("module config mode = %o, want 640", st.Mode().Perm())
	}
	// An edited live config is never overwritten by EnsureConfig.
	if err := os.WriteFile(mod.ConfigPath, []byte(`{"share_name":"edited","read_only":true}`), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.EnsureConfig(mod); err != nil {
		t.Fatal(err)
	}
	got, err := mgr.ReadConfig(mod)
	if err != nil || string(got) != `{"share_name":"edited","read_only":true}` {
		t.Errorf("ReadConfig = %q, %v", got, err)
	}

	// A module without defaults or existing config has no configuration.
	noCfg := Module{Manifest: manifestFor("no-config", "No Config", "1.0.0"), ConfigPath: filepath.Join(p.ModuleStateDir(), "no-config", "config.json")}
	if path, err := mgr.EnsureConfig(noCfg); err != nil || path != "" {
		t.Errorf("EnsureConfig without defaults = %q, %v", path, err)
	}
	if data, err := mgr.ReadConfig(noCfg); err != nil || data != nil {
		t.Errorf("ReadConfig without config = %q, %v", data, err)
	}

	// Symlinked config files are rejected instead of followed.
	outside := filepath.Join(t.TempDir(), "secret.json")
	if err := os.WriteFile(outside, []byte(`{"secret":"do-not-read"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	linkMod := Module{Manifest: manifestFor("link-config", "Link Config", "1.0.0"), ConfigPath: filepath.Join(p.ModuleStateDir(), "link-config", "config.json")}
	if err := os.MkdirAll(filepath.Dir(linkMod.ConfigPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if createSymlink(t, outside, linkMod.ConfigPath) {
		if _, err := mgr.ReadConfig(linkMod); err == nil {
			t.Error("ReadConfig followed a symlink")
		}
	}
}

func TestUninstallRemovesOnlyManagedPaths(t *testing.T) {
	newInstalled := func(t *testing.T) (paths.Paths, *testutil.FakeRunner, *Manager, Module) {
		p := paths.New(t.TempDir())
		runner := &testutil.FakeRunner{}
		mgr := NewManager(runner, p, "0.1.0", 5)
		writeModule(t, p, "file-server", manifestFor("file-server", "File Server", "1.0.0"), map[string]string{"payload.bin": "data"})
		installUnit(t, p, "file-server")
		stateDir := filepath.Join(p.ModuleStateDir(), "file-server")
		if err := os.MkdirAll(stateDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stateDir, "config.json"), []byte(`{"x":1}`), 0o640); err != nil {
			t.Fatal(err)
		}
		mods, issues := mgr.Scan()
		if len(issues) != 0 || len(mods) != 1 {
			t.Fatalf("setup scan: mods=%v issues=%v", mods, issues)
		}
		return p, runner, mgr, mods[0]
	}

	p, runner, mgr, mod := newInstalled(t)
	if err := mgr.Uninstall(context.Background(), mod); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if _, err := os.Stat(mod.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("module dir still exists: %v", err)
	}
	if _, err := os.Stat(mod.UnitPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("module unit still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(p.ModuleStateDir(), "file-server")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("module state dir still exists: %v", err)
	}
	calls := runner.Calls()
	var got []string
	for _, c := range calls {
		got = append(got, c.Name+" "+strings.Join(c.Args, " "))
	}
	want := []string{
		"systemctl disable --now oldpc2cloud-module-file-server.service",
		"systemctl daemon-reload",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("uninstall calls = %v, want %v", got, want)
	}

	// Without a unit file, only daemon-reload runs and files are still removed.
	p2, runner2, mgr2, mod2 := newInstalled(t)
	if err := os.Remove(mod2.UnitPath); err != nil {
		t.Fatal(err)
	}
	mods, _ := mgr2.Scan()
	if len(mods) != 1 || mods[0].UnitInstalled {
		t.Fatalf("expected module without unit, got %+v", mods)
	}
	if err := mgr2.Uninstall(context.Background(), mods[0]); err != nil {
		t.Fatalf("Uninstall without unit: %v", err)
	}
	if calls := runner2.Calls(); len(calls) != 1 || strings.Join(calls[0].Args, " ") != "daemon-reload" {
		t.Errorf("uninstall without unit calls = %+v", calls)
	}
	if _, err := os.Stat(mod2.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("module dir with no unit still exists: %v", err)
	}
	_ = p2
	_ = p

	// A failing service stop aborts before deleting anything.
	p3, runner3, mgr3, mod3 := newInstalled(t)
	runner3.Handler = func(name string, args []string, input []byte) (string, error) {
		return "Failed to stop unit", errors.New("exit status 1")
	}
	if err := mgr3.Uninstall(context.Background(), mod3); err == nil || !strings.Contains(err.Error(), "stop and disable") {
		t.Errorf("failed disable error = %v", err)
	}
	if _, err := os.Stat(mod3.Dir); err != nil {
		t.Errorf("module files removed despite failed stop: %v", err)
	}
	if _, err := os.Stat(mod3.UnitPath); err != nil {
		t.Errorf("unit removed despite failed stop: %v", err)
	}
	_ = p3

	// "Unit not loaded" during disable is tolerated (unit file exists but systemd never saw it).
	p4, runner4, mgr4, mod4 := newInstalled(t)
	runner4.Handler = func(name string, args []string, input []byte) (string, error) {
		if strings.Contains(strings.Join(args, " "), "disable") {
			return "", errors.New("systemctl failed: exit status 1: Failed to disable unit: Unit file does not exist.")
		}
		return "", nil
	}
	if err := mgr4.Uninstall(context.Background(), mod4); err != nil {
		t.Errorf("Uninstall with not-loaded unit: %v", err)
	}
	if _, err := os.Stat(mod4.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("module dir remains after tolerated uninstall: %v", err)
	}
	_ = p4

	// Invalid IDs are rejected before any filesystem access.
	bad := Module{Manifest: manifestFor("valid-id", "Bad", "1.0.0"), UnitPath: "/tmp/whatever"}
	bad.ID = "../outside"
	if err := mgr.Uninstall(context.Background(), bad); err == nil {
		t.Error("path traversal module ID accepted")
	}
}
