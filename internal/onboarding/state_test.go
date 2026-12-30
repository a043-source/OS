package onboarding

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestNewStateIsValidAndRoundTripsAtMode0600(t *testing.T) {
	s := NewState()
	if err := s.Validate(); err != nil {
		t.Fatalf("NewState invalid: %v", err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "var", "lib", "oldpc2cloud", "onboarding.json")
	if err := Save(path, s); err != nil {
		t.Fatalf("Save: %v", err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o, want 600", st.Mode().Perm())
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Step != StepWelcome || loaded.Language != "en-US" || loaded.Hostname != "oldpc-server" || loaded.Timezone != "UTC" || !loaded.StartOnBoot || loaded.Completed {
		t.Errorf("loaded state = %+v", loaded)
	}
	// Missing file yields a fresh state without creating anything.
	fresh, err := Load(filepath.Join(dir, "missing.json"))
	if err != nil || fresh.Step != StepWelcome || fresh.Version != CurrentVersion {
		t.Errorf("missing state = %+v, %v", fresh, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "missing.json")); !errors.Is(err, os.ErrNotExist) {
		t.Error("Load created a missing progress file")
	}
}

func TestSaveNeverStoresPasswords(t *testing.T) {
	s := NewState()
	s.Step = StepAdmin
	s.AdminUsername = "alice"
	s.AdminCreated = true
	path := filepath.Join(t.TempDir(), "onboarding.json")
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	for key := range obj {
		lower := strings.ToLower(key)
		if strings.Contains(lower, "pass") || strings.Contains(lower, "secret") || strings.Contains(lower, "hash") {
			t.Errorf("onboarding progress contains sensitive field %q", key)
		}
	}
	if strings.Contains(strings.ToLower(string(raw)), "password") {
		t.Errorf("onboarding progress mentions a password:\n%s", raw)
	}
	// State has no password-like fields and unknown extra JSON fields are ignored,
	// never persisted by Save. In particular, injecting a password key into the
	// file cannot survive a load/save round trip.
	injected := strings.Replace(string(raw), `"admin_username": "alice"`, `"admin_username": "alice", "admin_password": "SuperSecret123"`, 1)
	if err := os.WriteFile(path, []byte(injected), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load with unknown field: %v", err)
	}
	if err := Save(path, loaded); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if strings.Contains(string(after), "SuperSecret123") || strings.Contains(string(after), "admin_password") {
		t.Errorf("password-like data persisted after Save:\n%s", after)
	}
}

func TestValidateRejectsInvalidStates(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*State)
	}{
		{"version", func(s *State) { s.Version = 2 }},
		{"step low", func(s *State) { s.Step = -1 }},
		{"step high", func(s *State) { s.Step = StepCount }},
		{"completed no timestamp", func(s *State) { s.Completed = true }},
		{"completed bad timestamp", func(s *State) { s.Completed = true; s.CompletedAt = "yesterday" }},
		{"language", func(s *State) { s.Language = "fr-FR" }},
		{"keyboard", func(s *State) { s.KeyboardLayout = "xx" }},
		{"hostname", func(s *State) { s.Hostname = "INVALID HOST" }},
		{"timezone", func(s *State) { s.Timezone = "Nowhere/Land" }},
		{"network mode", func(s *State) { s.NetworkMode = "carrier-pigeon" }},
		{"admin username", func(s *State) { s.AdminUsername = "Bad User" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := NewState()
			tc.mutate(s)
			if err := s.Validate(); err == nil {
				t.Errorf("%s: invalid state accepted", tc.name)
			}
		})
	}
	if err := (*State)(nil).Validate(); err == nil {
		t.Error("nil state accepted")
	}
	valid := []func(*State){
		func(s *State) { s.Completed = true; s.CompletedAt = time.Now().UTC().Format(time.RFC3339) },
		func(s *State) { s.AdminUsername = "alice_1" },
		func(s *State) { s.NetworkMode = "wifi" },
		func(s *State) { s.NetworkMode = "ethernet-static" },
		func(s *State) { s.AdminUsername = "" },
		func(s *State) { s.Hostname = "" },
	}
	for i, fn := range valid {
		s := NewState()
		fn(s)
		if err := s.Validate(); err != nil {
			t.Errorf("valid case %d rejected: %v", i, err)
		}
	}
}

func TestSaveRejectsInvalidStateWithoutTouchingExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "onboarding.json")
	if err := Save(path, NewState()); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	bad := NewState()
	bad.Step = 99
	if err := Save(path, bad); err == nil {
		t.Fatal("invalid state saved")
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Error("invalid Save modified the existing progress file")
	}
	if err := Save(path, nil); err == nil {
		t.Error("nil state saved")
	}
}

func TestLoadMigratesMissingVersionAndRejectsCorruptFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "onboarding.json")
	if err := os.WriteFile(path, []byte(`{"step": 2, "language": "de-DE", "keyboard_layout": "de", "hostname": "home-pc", "timezone": "Europe/Berlin", "start_on_boot": true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path)
	if err != nil {
		t.Fatalf("Load without version: %v", err)
	}
	if s.Version != CurrentVersion || s.Step != StepKeyboard || s.Language != "de-DE" || s.KeyboardLayout != "de" {
		t.Errorf("loaded state = %+v", s)
	}
	for _, content := range []string{"{bad", `[]`, `{"version": 1, "step": 99}`, `{"version": 1, "step": 0, "language": "xx"}`, ""} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil {
			t.Errorf("corrupt progress %q loaded", content)
		}
	}
}

func TestRecoverBacksUpInvalidProgress(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "onboarding.json")
	content := "{broken"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	backup, err := Recover(path)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if !strings.Contains(filepath.Base(backup), ".invalid-") {
		t.Errorf("backup name = %q", backup)
	}
	if b, err := os.ReadFile(backup); err != nil || string(b) != content {
		t.Errorf("backup content = %q, %v", b, err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("original still exists: %v", err)
	}
	if err := Save(path, NewState()); err != nil {
		t.Fatalf("Save after Recover: %v", err)
	}
	if _, err := Load(path); err != nil {
		t.Fatalf("Load after Recover: %v", err)
	}
	if backup, err := Recover(filepath.Join(dir, "missing.json")); err != nil || backup != "" {
		t.Errorf("Recover missing = %q, %v", backup, err)
	}
	// Second recovery must use a new backup name.
	if err := os.WriteFile(path, []byte("broken again"), 0o600); err != nil {
		t.Fatal(err)
	}
	backup2, err := Recover(path)
	if err != nil || backup2 == backup {
		t.Errorf("second Recover = %q, %v", backup2, err)
	}
}

func TestMarkCompletedAndResumeStep(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 30, 0, 0, time.UTC)
	s := NewState()
	s.Step = StepComplete
	s.AdminUsername = "alice"
	s.MarkCompleted(now)
	if !s.Completed || s.Step != StepComplete || s.CompletedAt != "2026-12-17T10:30:00Z" {
		t.Errorf("MarkCompleted = %+v", s)
	}
	if err := s.Validate(); err != nil {
		t.Errorf("completed state invalid: %v", err)
	}
	path := filepath.Join(t.TempDir(), "onboarding.json")
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil || !loaded.Completed || loaded.CompletedAt != s.CompletedAt {
		t.Errorf("completed round trip = %+v, %v", loaded, err)
	}

	if ResumeStep(nil) != StepWelcome {
		t.Error("nil state should resume at welcome")
	}
	stepCases := []struct {
		name  string
		state *State
		want  int
	}{
		{"fresh", NewState(), StepWelcome},
		{"language", &State{Step: StepLanguage}, StepLanguage},
		{"network", &State{Step: StepNetwork}, StepNetwork},
		{"admin", &State{Step: StepAdmin}, StepAdmin},
		{"complete without admin", &State{Step: StepComplete}, StepAdmin},
		{"complete with admin", &State{Step: StepComplete, AdminCreated: true}, StepComplete},
		{"completed wins", &State{Step: StepKeyboard, Completed: true, AdminCreated: true}, StepComplete},
		{"out of range low", &State{Step: -3}, StepWelcome},
		{"out of range high without admin", &State{Step: 999}, StepAdmin},
		{"out of range high with admin", &State{Step: 999, AdminCreated: true}, StepComplete},
	}
	for _, tc := range stepCases {
		if got := ResumeStep(tc.state); got != tc.want {
			t.Errorf("%s: ResumeStep = %d, want %d", tc.name, got, tc.want)
		}
	}
}
