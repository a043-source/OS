package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestDefaultIsValidAndExampleMatchesDefaults(t *testing.T) {
	def := Default()
	if err := Validate(def); err != nil {
		t.Fatalf("Default() is invalid: %v", err)
	}
	examplePath := filepath.Join("..", "..", "configs", "settings.example.json")
	data, err := os.ReadFile(examplePath)
	if err != nil {
		t.Fatalf("read example config: %v", err)
	}
	loaded, err := LoadBytes(data)
	if err != nil {
		t.Fatalf("example config is invalid: %v", err)
	}
	if !reflect.DeepEqual(def, loaded) {
		a, _ := json.MarshalIndent(def, "", "  ")
		b, _ := json.MarshalIndent(loaded, "", "  ")
		t.Fatalf("configs/settings.example.json does not match config.Default():\ndefault:\n%s\nexample:\n%s", a, b)
	}
}

func TestEveryConfiguredThemeAssetExists(t *testing.T) {
	for _, theme := range Themes {
		p := filepath.Join("..", "..", "assets", "themes", theme+".json")
		data, err := os.ReadFile(p)
		if err != nil {
			t.Errorf("theme %q missing: %v", theme, err)
			continue
		}
		var parsed map[string]any
		if err := json.Unmarshal(data, &parsed); err != nil {
			t.Errorf("theme %q is invalid JSON: %v", theme, err)
		}
		if parsed["name"] != theme {
			t.Errorf("theme %q has name %v", theme, parsed["name"])
		}
	}
}

func TestValidateReportsEveryInvalidField(t *testing.T) {
	cases := []struct {
		name   string
		field  string
		mutate func(*Config)
	}{
		{"empty name", "system.name", func(c *Config) { c.System.Name = "  " }},
		{"uppercase hostname", "system.hostname", func(c *Config) { c.System.Hostname = "Bad_Host" }},
		{"hyphen hostname", "system.hostname", func(c *Config) { c.System.Hostname = "-bad" }},
		{"bad language", "system.language", func(c *Config) { c.System.Language = "fr-FR" }},
		{"bad timezone", "system.timezone", func(c *Config) { c.System.Timezone = "Mars/Olympus" }},
		{"bad keyboard", "system.keyboard_layout", func(c *Config) { c.System.KeyboardLayout = "xx" }},
		{"negative delay", "boot.startup_delay", func(c *Config) { c.Boot.StartupDelay = -1 }},
		{"huge delay", "boot.startup_delay", func(c *Config) { c.Boot.StartupDelay = 16 }},
		{"relative sound file", "sound.startup.file", func(c *Config) { c.Sound.Startup.File = "startup.wav" }},
		{"empty sound file", "sound.startup.file", func(c *Config) { c.Sound.Startup.File = "" }},
		{"volume too high", "sound.startup.volume", func(c *Config) { c.Sound.Startup.Volume = 101 }},
		{"volume negative", "sound.startup.volume", func(c *Config) { c.Sound.Startup.Volume = -1 }},
		{"unknown theme", "interface.theme", func(c *Config) { c.Interface.Theme = "neon" }},
		{"unknown accent", "interface.accent", func(c *Config) { c.Interface.Accent = "neon" }},
		{"refresh low", "interface.refresh_interval_seconds", func(c *Config) { c.Interface.RefreshIntervalSeconds = 0 }},
		{"refresh high", "interface.refresh_interval_seconds", func(c *Config) { c.Interface.RefreshIntervalSeconds = 11 }},
		{"bad check url", "network.connectivity_check_url", func(c *Config) { c.Network.ConnectivityCheckURL = "ftp://example.com" }},
		{"no dns", "network.dns", func(c *Config) { c.Network.DNS = nil }},
		{"bad dns", "network.dns", func(c *Config) { c.Network.DNS = []string{"not-an-ip"} }},
		{"warn low", "storage.warn_threshold_percent", func(c *Config) { c.Storage.WarnThresholdPercent = 0 }},
		{"critical not above warn", "storage.critical_threshold_percent", func(c *Config) {
			c.Storage.WarnThresholdPercent = 90
			c.Storage.CriticalThresholdPercent = 90
		}},
		{"critical low", "storage.critical_threshold_percent", func(c *Config) { c.Storage.CriticalThresholdPercent = 1 }},
		{"ssh port", "security.ssh_port", func(c *Config) { c.Security.SSHPort = 0 }},
		{"ssh port high", "security.ssh_port", func(c *Config) { c.Security.SSHPort = 70000 }},
		{"updates channel", "updates.channel", func(c *Config) { c.Updates.Channel = "beta" }},
		{"updates repository empty", "updates.repository", func(c *Config) { c.Updates.Repository = "" }},
		{"updates repository no slash", "updates.repository", func(c *Config) { c.Updates.Repository = "a043-source" }},
		{"updates repository path", "updates.repository", func(c *Config) { c.Updates.Repository = "a/b/c" }},
		{"updates repository dots", "updates.repository", func(c *Config) { c.Updates.Repository = "a/.." }},
		{"updates repository spaces", "updates.repository", func(c *Config) { c.Updates.Repository = "a/b c" }},
		{"store account", "store.github_account", func(c *Config) { c.Store.GitHubAccount = "bad account" }},
		{"store account empty", "store.github_account", func(c *Config) { c.Store.GitHubAccount = "" }},
		{"store topic", "store.github_topic", func(c *Config) { c.Store.GitHubTopic = "Bad Topic" }},
		{"store interval low", "store.check_seconds", func(c *Config) { c.Store.CheckSeconds = 5 }},
		{"store interval high", "store.check_seconds", func(c *Config) { c.Store.CheckSeconds = 7200 }},
		{"modules log lines", "modules.log_lines", func(c *Config) { c.Modules.LogLines = 5 }},
		{"advanced log level", "advanced.log_level", func(c *Config) { c.Advanced.LogLevel = "trace" }},
		{"command timeout low", "advanced.command_timeout_seconds", func(c *Config) { c.Advanced.CommandTimeoutSeconds = 2 }},
		{"command timeout high", "advanced.command_timeout_seconds", func(c *Config) { c.Advanced.CommandTimeoutSeconds = 121 }},
		{"wrong version", "config_version", func(c *Config) { c.ConfigVersion = CurrentVersion + 1 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			tc.mutate(c)
			err := Validate(c)
			if err == nil {
				t.Fatalf("expected validation error for %s", tc.field)
			}
			var ve *ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("error is not ValidationError: %T %v", err, err)
			}
			if !ve.Has(tc.field) {
				t.Errorf("error does not mention %s: %v", tc.field, err)
			}
		})
	}
}

func TestValidateNilAndMultipleErrors(t *testing.T) {
	if err := Validate(nil); err == nil {
		t.Fatal("nil config must be invalid")
	}
	c := Default()
	c.System.Hostname = "BAD"
	c.Sound.Startup.Volume = 500
	c.Store.GitHubAccount = ""
	err := Validate(c)
	var ve *ValidationError
	if !errors.As(err, &ve) || len(ve.Fields) < 3 {
		t.Fatalf("expected several field errors, got %v", err)
	}
}

func TestLoadBytesRejectsTrailingDataAndWrongRoot(t *testing.T) {
	bad := [][]byte{
		[]byte(`not json`),
		[]byte(`[]`),
		[]byte(`null`),
		[]byte(`{} {}`),
		[]byte(`{"config_version": 2} trailing`),
		[]byte(`{"config_version": 4}`),
		[]byte(`{"config_version": "2"}`),
		[]byte(`{"config_version": -1}`),
		[]byte(`{"config_version": 2, "system": "not-an-object"}`),
		[]byte(`{"config_version": 2, "system": {"hostname": 5}}`),
	}
	for _, data := range bad {
		if _, err := LoadBytes(data); err == nil {
			t.Errorf("expected error for input %q", data)
		}
	}
}

func TestMissingFileYieldsDefaultsAndDoesNotCreateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "settings.json")
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load missing file: %v", err)
	}
	if !reflect.DeepEqual(got, Default()) {
		t.Fatal("missing file must yield defaults")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Load must not create the file, stat err=%v", err)
	}
}

func TestSavePreservesUnknownFieldsAtEveryLevel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	raw := `{
  "config_version": 2,
  "future_top": {"enabled": true, "n": 42},
  "system": {"name": "OldPC2Cloud", "hostname": "oldpc-server", "language": "en-US", "timezone": "UTC", "keyboard_layout": "us", "future_system": "keep-me"},
  "boot": {"show_logo": true, "startup_delay": 1, "start_on_boot": true, "future_boot": [1, 2, 3]},
  "advanced": {"log_level": "info", "command_timeout_seconds": 30, "future_nested": {"a": "b"}}
}`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cfg.System.Hostname = "new-host"
	cfg.Boot.StartupDelay = 3
	cfg.Advanced.LogLevel = "debug"
	cfg.Network.DNS = []string{"1.1.1.1"}
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	data, _ := os.ReadFile(path)
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		t.Fatalf("saved file is not valid JSON: %v", err)
	}
	if _, ok := obj["future_top"]; !ok {
		t.Errorf("top-level unknown field lost: %s", data)
	}
	sys := obj["system"].(map[string]any)
	if sys["future_system"] != "keep-me" || sys["hostname"] != "new-host" {
		t.Errorf("system object wrong after save: %v", sys)
	}
	boot := obj["boot"].(map[string]any)
	if _, ok := boot["future_boot"]; !ok || boot["startup_delay"].(float64) != 3 {
		t.Errorf("boot object wrong after save: %v", boot)
	}
	adv := obj["advanced"].(map[string]any)
	if _, ok := adv["future_nested"]; !ok || adv["log_level"] != "debug" {
		t.Errorf("advanced object wrong after save: %v", adv)
	}
	// Every known field must still validate after reload.
	if _, err := Load(path); err != nil {
		t.Fatalf("saved file does not load: %v", err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o644 {
		t.Errorf("settings mode = %o, want 644", st.Mode().Perm())
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("temporary files left behind: %v", entries)
	}
}

func TestSaveRejectsInvalidConfigAndKeepsWorkingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "etc", "settings.json")
	if err := Save(path, Default()); err != nil {
		t.Fatalf("initial Save: %v", err)
	}
	before, _ := os.ReadFile(path)
	bad := Default()
	bad.System.Hostname = "INVALID HOST"
	bad.Sound.Startup.Volume = 999
	bad.Store.GitHubTopic = ""
	if err := Save(path, bad); err == nil {
		t.Fatal("Save accepted an invalid configuration")
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("invalid Save modified the working configuration")
	}
	if _, err := Load(path); err != nil {
		t.Fatalf("working configuration no longer loads: %v", err)
	}
	if err := Save(path, nil); err == nil {
		t.Fatal("nil configuration must be rejected")
	}
}

func TestSaveRefusesToOverwriteUnreadableExistingFile(t *testing.T) {
	for _, content := range []string{"{broken", "[]", `{"config_version": 99}`, `{} trailing`} {
		dir := t.TempDir()
		path := filepath.Join(dir, "settings.json")
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		err := Save(path, Default())
		if !errors.Is(err, ErrInvalidExisting) {
			t.Fatalf("content %q: got error %v, want ErrInvalidExisting", content, err)
		}
		got, _ := os.ReadFile(path)
		if string(got) != content {
			t.Fatalf("existing invalid file was changed: %q -> %q", content, got)
		}
	}
}

func TestRecoverBacksUpInvalidFileWithoutDeletingIt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	content := "{ definitely not json"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	backup, err := Recover(path)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if !strings.Contains(filepath.Base(backup), ".invalid-") {
		t.Errorf("unexpected backup name %q", backup)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("original path still exists after Recover: %v", err)
	}
	saved, err := os.ReadFile(backup)
	if err != nil || string(saved) != content {
		t.Fatalf("backup content mismatch: %q, err=%v", saved, err)
	}
	if err := Save(path, Default()); err != nil {
		t.Fatalf("Save after Recover: %v", err)
	}
	if _, err := Load(path); err != nil {
		t.Fatalf("Load after Recover+Save: %v", err)
	}
	// Missing file is not an error and returns an empty backup path.
	emptyBackup, err := Recover(filepath.Join(dir, "missing.json"))
	if err != nil || emptyBackup != "" {
		t.Errorf("Recover missing: backup=%q err=%v", emptyBackup, err)
	}
	// A second invalid file must not overwrite the first backup.
	if err := os.WriteFile(path, []byte("broken again"), 0o644); err != nil {
		t.Fatal(err)
	}
	backup2, err := Recover(path)
	if err != nil {
		t.Fatal(err)
	}
	if backup2 == backup {
		t.Fatal("second Recover reused the same backup path")
	}
}

func TestMigrationV0ToV2AndUnknownPreservation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	legacy := `{
  "hostname": "legacy-box",
  "language": "de-DE",
  "theme": "amber",
  "future_top": {"x": 1},
  "sound": {
    "enabled": true,
    "startup_enabled": false,
    "startup_file": "/opt/startup.wav",
    "startup_volume": 40
  },
  "store": {"repo": "https://github.com/example/modules"},
  "interface": {"show_stats": false, "future_iface": "kept"}
}`
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load legacy v0: %v", err)
	}
	if cfg.ConfigVersion != CurrentVersion {
		t.Errorf("version = %d", cfg.ConfigVersion)
	}
	if cfg.System.Hostname != "legacy-box" || cfg.System.Language != "de-DE" {
		t.Errorf("legacy system fields not migrated: %+v", cfg.System)
	}
	// The removed neon theme "amber" is mapped to the black-and-white theme.
	if cfg.Interface.Theme != "dark" || cfg.Interface.Accent != "white" || cfg.Interface.ShowSystemStats {
		t.Errorf("legacy interface fields not migrated: %+v", cfg.Interface)
	}
	if !cfg.Sound.Enabled || cfg.Sound.Startup.Enabled || cfg.Sound.Startup.File != "/opt/startup.wav" || cfg.Sound.Startup.Volume != 40 {
		t.Errorf("legacy sound fields not migrated: %+v", cfg.Sound)
	}
	if cfg.Store.Repository != "https://github.com/example/modules" {
		t.Errorf("legacy store repo not migrated: %+v", cfg.Store)
	}
	// Unspecified settings keep defaults.
	if cfg.System.Timezone != "UTC" || cfg.Storage.WarnThresholdPercent != 85 {
		t.Errorf("defaults were not applied for missing fields: %+v", cfg)
	}
	cfg.System.Hostname = "migrated-host"
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save migrated config: %v", err)
	}
	data, _ := os.ReadFile(path)
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		t.Fatal(err)
	}
	if _, ok := obj["future_top"]; !ok {
		t.Errorf("legacy unknown top-level field lost: %s", data)
	}
	if iface := obj["interface"].(map[string]any); iface["future_iface"] != "kept" {
		t.Errorf("legacy unknown nested field lost: %v", iface)
	}
	if _, exists := obj["hostname"]; exists {
		t.Errorf("migrated legacy top-level hostname still present: %s", data)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("reload saved migrated config: %v", err)
	}
	if reloaded.System.Hostname != "migrated-host" || reloaded.Sound.Startup.Volume != 40 {
		t.Errorf("saved migrated values wrong: %+v", reloaded)
	}
}

func TestMigrationV1ToCurrent(t *testing.T) {
	v1 := `{
  "config_version": 1,
  "system": {"hostname": "v1-box"},
  "sound": {"enabled": true, "startup_enabled": true, "startup_file": "/tmp/a.wav", "startup_volume": 55},
  "store": {"repo": "https://github.com/owner/repo"},
  "interface": {"show_stats": true, "theme": "light"}
}`
	cfg, err := LoadBytes([]byte(v1))
	if err != nil {
		t.Fatalf("LoadBytes v1: %v", err)
	}
	if cfg.ConfigVersion != CurrentVersion || cfg.Sound.Startup.File != "/tmp/a.wav" || cfg.Sound.Startup.Volume != 55 || !cfg.Sound.Startup.Enabled {
		t.Errorf("v1 sound migration failed: %+v", cfg.Sound)
	}
	if cfg.Store.Repository != "https://github.com/owner/repo" || !cfg.Interface.ShowSystemStats || cfg.Interface.Theme != "light" || cfg.System.Hostname != "v1-box" {
		t.Errorf("v1 migration failed: %+v %+v %+v", cfg.Store, cfg.Interface, cfg.System)
	}
	if !cfg.Updates.AutoCheck || cfg.Updates.Repository != DefaultUpdateRepository {
		t.Errorf("v1 migration did not enable updates: %+v", cfg.Updates)
	}
}

func TestMigrationV2ToV3EnablesAutomaticUpdates(t *testing.T) {
	v2 := `{
  "config_version": 2,
  "system": {"hostname": "v2-box"},
  "updates": {"channel": "stable", "auto_check": false},
  "future_top": {"keep": true}
}`
	cfg, err := LoadBytes([]byte(v2))
	if err != nil {
		t.Fatalf("LoadBytes v2: %v", err)
	}
	if cfg.ConfigVersion != CurrentVersion {
		t.Errorf("version = %d, want %d", cfg.ConfigVersion, CurrentVersion)
	}
	if !cfg.Updates.AutoCheck || cfg.Updates.Repository != DefaultUpdateRepository || cfg.Updates.Channel != "stable" {
		t.Errorf("updates after v2->v3 migration = %+v", cfg.Updates)
	}
	if cfg.System.Hostname != "v2-box" {
		t.Errorf("hostname = %q", cfg.System.Hostname)
	}
	// A v2 file may already carry a repository; it must be kept.
	v2custom := `{"config_version": 2, "updates": {"channel": "stable", "auto_check": false, "repository": "owner/repo"}}`
	cfg, err = LoadBytes([]byte(v2custom))
	if err != nil {
		t.Fatalf("LoadBytes v2 custom: %v", err)
	}
	if cfg.Updates.Repository != "owner/repo" || !cfg.Updates.AutoCheck {
		t.Errorf("custom repository lost: %+v", cfg.Updates)
	}
}

func TestValidateAcceptsAutomaticUpdates(t *testing.T) {
	c := Default()
	c.Updates.AutoCheck = true
	c.Updates.Repository = "a043-source/OS"
	if err := Validate(c); err != nil {
		t.Fatalf("automatic updates rejected: %v", err)
	}
}

func TestCloneAndToJSON(t *testing.T) {
	c := Default()
	clone := c.Clone()
	clone.Network.DNS[0] = "8.8.8.8"
	clone.System.Hostname = "other"
	if c.Network.DNS[0] != "9.9.9.9" || c.System.Hostname != "oldpc-server" {
		t.Fatal("Clone shares mutable state with the original")
	}
	if (*Config)(nil).Clone() != nil {
		t.Fatal("nil Clone should be nil")
	}
	out, err := ToJSON(Default())
	if err != nil {
		t.Fatalf("ToJSON: %v", err)
	}
	if _, err := LoadBytes(out); err != nil {
		t.Fatalf("ToJSON output does not load: %v", err)
	}
	bad := Default()
	bad.System.Hostname = "NO"
	if _, err := ToJSON(bad); err == nil {
		t.Fatal("ToJSON accepted invalid config")
	}
}

func TestSecretsAreSeparateAndMode0600(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secrets.json")
	if err := SetSecret(path, "module.demo.token", "s3cr3t-value"); err != nil {
		t.Fatalf("SetSecret: %v", err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("secrets mode = %o, want 600", st.Mode().Perm())
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "s3cr3t-value") {
		t.Error("secret was not stored")
	}
	loaded, err := LoadSecrets(path)
	if err != nil || loaded.Values["module.demo.token"] != "s3cr3t-value" || loaded.Version != 1 {
		t.Errorf("LoadSecrets = %+v, %v", loaded, err)
	}
	if err := DeleteSecret(path, "module.demo.token"); err != nil {
		t.Fatalf("DeleteSecret: %v", err)
	}
	loaded, _ = LoadSecrets(path)
	if _, ok := loaded.Values["module.demo.token"]; ok {
		t.Error("secret not deleted")
	}
	if err := SetSecret(path, "Bad Key!", "x"); err == nil {
		t.Error("invalid secret key accepted")
	}
	if err := SaveSecrets(path, nil); err == nil {
		t.Error("nil secrets accepted")
	}
	// Loading a missing file yields an empty store, not an error.
	empty, err := LoadSecrets(filepath.Join(dir, "missing.json"))
	if err != nil || len(empty.Values) != 0 {
		t.Errorf("missing secrets file: %+v %v", empty, err)
	}
	if err := os.WriteFile(path, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSecrets(path); err == nil {
		t.Error("invalid secrets JSON accepted")
	}
}
