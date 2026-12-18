// Package onboarding persists first-boot wizard progress. No passwords are
// ever stored here: only non-secret selections and the administrator username.
package onboarding

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/fileutil"
)

// Step indexes. StepComplete is the final summary screen.
const (
	StepWelcome = iota
	StepLanguage
	StepKeyboard
	StepNetwork
	StepServer
	StepAdmin
	StepComplete
	StepCount
)

// CurrentVersion is the onboarding progress file version.
const CurrentVersion = 1

// State is the persisted onboarding progress.
type State struct {
	Version        int    `json:"version"`
	Step           int    `json:"step"`
	Completed      bool   `json:"completed"`
	CompletedAt    string `json:"completed_at,omitempty"`
	Language       string `json:"language"`
	KeyboardLayout string `json:"keyboard_layout"`
	Hostname       string `json:"hostname"`
	Timezone       string `json:"timezone"`
	StartOnBoot    bool   `json:"start_on_boot"`
	SSHEnabled     bool   `json:"ssh_enabled"`
	NetworkMode    string `json:"network_mode"`
	NetworkSkipped bool   `json:"network_skipped"`
	AdminUsername  string `json:"admin_username"`
	AdminCreated   bool   `json:"admin_created,omitempty"`
}

var (
	adminNamePattern  = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	validNetworkModes = map[string]bool{"": true, "ethernet-dhcp": true, "ethernet-static": true, "wifi": true, "skipped": true}
)

// NewState returns initial defaults matching the default configuration.
func NewState() *State {
	return &State{
		Version:        CurrentVersion,
		Step:           StepWelcome,
		Language:       config.LanguageEnglish,
		KeyboardLayout: "us",
		Hostname:       "oldpc-server",
		Timezone:       "UTC",
		StartOnBoot:    true,
	}
}

// Validate checks persisted progress before it is trusted.
func (s *State) Validate() error {
	if s == nil {
		return errors.New("onboarding state is nil")
	}
	if s.Version != CurrentVersion {
		return fmt.Errorf("unsupported onboarding state version %d", s.Version)
	}
	if s.Step < StepWelcome || s.Step >= StepCount {
		return fmt.Errorf("onboarding step %d is out of range", s.Step)
	}
	if s.Completed {
		if _, err := time.Parse(time.RFC3339, s.CompletedAt); err != nil {
			return errors.New("completed onboarding state needs a valid completed_at timestamp")
		}
	}
	if s.Language != "" && !contains(config.Languages, s.Language) {
		return fmt.Errorf("unsupported language %q", s.Language)
	}
	if s.KeyboardLayout != "" {
		if _, ok := config.KeyboardLayoutByCode(s.KeyboardLayout); !ok {
			return fmt.Errorf("unsupported keyboard layout %q", s.KeyboardLayout)
		}
	}
	if s.Hostname != "" && !config.ValidHostname(s.Hostname) {
		return fmt.Errorf("invalid hostname %q", s.Hostname)
	}
	if s.Timezone != "" {
		if _, err := time.LoadLocation(s.Timezone); err != nil {
			return fmt.Errorf("unknown timezone %q", s.Timezone)
		}
	}
	if !validNetworkModes[s.NetworkMode] {
		return fmt.Errorf("invalid network mode %q", s.NetworkMode)
	}
	if s.AdminUsername != "" && !adminNamePattern.MatchString(s.AdminUsername) {
		return fmt.Errorf("invalid administrator username")
	}
	return nil
}

func contains(list []string, value string) bool {
	for _, v := range list {
		if v == value {
			return true
		}
	}
	return false
}

// Load reads progress, returning NewState() when no setup has started yet.
func Load(path string) (*State, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return NewState(), nil
		}
		return nil, fmt.Errorf("read onboarding progress: %w", err)
	}
	var s State
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("parse onboarding progress: %w", err)
	}
	if s.Version == 0 {
		s.Version = CurrentVersion
	}
	if err := s.Validate(); err != nil {
		return nil, fmt.Errorf("invalid onboarding progress: %w", err)
	}
	return &s, nil
}

// Save validates and atomically writes progress with mode 0600.
func Save(path string, s *State) error {
	if s == nil {
		return errors.New("onboarding state is nil")
	}
	copyState := *s
	copyState.Version = CurrentVersion
	if err := copyState.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(&copyState, "", "  ")
	if err != nil {
		return fmt.Errorf("encode onboarding progress: %w", err)
	}
	data = append(data, '\n')
	return fileutil.WriteFile(path, data, 0o600)
}

// MarkCompleted marks setup as finished at now.
func (s *State) MarkCompleted(now time.Time) {
	s.Version = CurrentVersion
	s.Completed = true
	s.Step = StepComplete
	s.CompletedAt = now.UTC().Format(time.RFC3339)
}

// Recover moves an unreadable progress file aside without deleting it, so
// onboarding can restart safely. It returns the backup path.
func Recover(path string) (string, error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("inspect onboarding progress: %w", err)
	}
	stamp := time.Now().UTC().Format("20060102-150405")
	backup := fmt.Sprintf("%s.invalid-%s", path, stamp)
	for i := 1; ; i++ {
		if _, err := os.Stat(backup); errors.Is(err, os.ErrNotExist) {
			break
		}
		backup = fmt.Sprintf("%s.invalid-%s-%d", path, stamp, i)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(path, backup); err != nil {
		return "", fmt.Errorf("back up onboarding progress: %w", err)
	}
	return backup, nil
}

// ResumeStep maps persisted progress to the screen shown after a fresh start.
// Onboarding progress never stores the administrator password, so an
// interrupted completion resumes at the administrator step to collect it again.
func ResumeStep(s *State) int {
	if s == nil {
		return StepWelcome
	}
	if s.Completed {
		return StepComplete
	}
	if s.Step >= StepComplete {
		if s.AdminCreated {
			return StepComplete
		}
		return StepAdmin
	}
	if s.Step < StepWelcome {
		return StepWelcome
	}
	return s.Step
}
