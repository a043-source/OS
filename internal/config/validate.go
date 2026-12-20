package config

import (
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
)

// FieldError describes one invalid setting.
type FieldError struct {
	Field   string
	Message string
}

// ValidationError collects every invalid setting found in a validation pass.
type ValidationError struct {
	Fields []FieldError
}

// Error implements error.
func (e *ValidationError) Error() string {
	parts := make([]string, 0, len(e.Fields))
	for _, f := range e.Fields {
		parts = append(parts, f.Field+": "+f.Message)
	}
	return "invalid configuration: " + strings.Join(parts, "; ")
}

// Has reports whether a field failed validation.
func (e *ValidationError) Has(field string) bool {
	for _, f := range e.Fields {
		if f.Field == field {
			return true
		}
	}
	return false
}

// add appends a field error.
func (v *ValidationError) add(field, format string, args ...any) {
	v.Fields = append(v.Fields, FieldError{Field: field, Message: fmt.Sprintf(format, args...)})
}

// Validate checks the whole configuration and reports all problems at once.
func Validate(c *Config) error {
	if c == nil {
		return &ValidationError{Fields: []FieldError{{Field: "config", Message: "configuration is missing"}}}
	}
	v := &ValidationError{}
	if c.ConfigVersion != CurrentVersion {
		v.add("config_version", "must be %d", CurrentVersion)
	}

	if strings.TrimSpace(c.System.Name) == "" {
		v.add("system.name", "must not be empty")
	} else if len([]rune(c.System.Name)) > 40 {
		v.add("system.name", "must be at most 40 characters")
	}
	if !ValidHostname(c.System.Hostname) {
		v.add("system.hostname", "must be 1-63 letters, digits or hyphens and must not start or end with a hyphen")
	}
	if !contains(Languages, c.System.Language) {
		v.add("system.language", "must be one of %s", strings.Join(Languages, ", "))
	}
	if c.System.Timezone == "" || len(c.System.Timezone) > 64 || strings.ContainsAny(c.System.Timezone, "\x00\n\r") {
		v.add("system.timezone", "must be a valid IANA timezone")
	} else if _, err := time.LoadLocation(c.System.Timezone); err != nil {
		v.add("system.timezone", "unknown IANA timezone %q", c.System.Timezone)
	}
	if _, ok := KeyboardLayoutByCode(c.System.KeyboardLayout); !ok {
		v.add("system.keyboard_layout", "unsupported keyboard layout %q", c.System.KeyboardLayout)
	}

	if c.Boot.StartupDelay < 0 || c.Boot.StartupDelay > 15 {
		v.add("boot.startup_delay", "must be between 0 and 15 seconds")
	}

	if strings.TrimSpace(c.Sound.Startup.File) == "" {
		v.add("sound.startup.file", "must not be empty")
	} else if !strings.HasPrefix(c.Sound.Startup.File, "/") {
		v.add("sound.startup.file", "must be an absolute path")
	} else if strings.ContainsAny(c.Sound.Startup.File, "\x00\n\r") {
		v.add("sound.startup.file", "contains invalid characters")
	} else if len(c.Sound.Startup.File) > 512 {
		v.add("sound.startup.file", "path is too long")
	}
	if c.Sound.Startup.Volume < 0 || c.Sound.Startup.Volume > 100 {
		v.add("sound.startup.volume", "must be between 0 and 100")
	}

	if !contains(Themes, c.Interface.Theme) {
		v.add("interface.theme", "must be one of %s", strings.Join(Themes, ", "))
	}
	if !contains(Accents, c.Interface.Accent) {
		v.add("interface.accent", "must be one of %s", strings.Join(Accents, ", "))
	}
	if c.Interface.RefreshIntervalSeconds < 1 || c.Interface.RefreshIntervalSeconds > 10 {
		v.add("interface.refresh_interval_seconds", "must be between 1 and 10 seconds")
	}

	if err := validateHTTPURL(c.Network.ConnectivityCheckURL); err != nil {
		v.add("network.connectivity_check_url", "%s", err.Error())
	}
	if len(c.Network.DNS) == 0 || len(c.Network.DNS) > 4 {
		v.add("network.dns", "must contain 1 to 4 IPv4 or IPv6 addresses")
	} else {
		for _, dns := range c.Network.DNS {
			if net.ParseIP(strings.TrimSpace(dns)) == nil {
				v.add("network.dns", "%q is not a valid IP address", dns)
			}
		}
	}

	if c.Storage.WarnThresholdPercent < 1 || c.Storage.WarnThresholdPercent > 99 {
		v.add("storage.warn_threshold_percent", "must be between 1 and 99")
	}
	if c.Storage.CriticalThresholdPercent < 2 || c.Storage.CriticalThresholdPercent > 100 {
		v.add("storage.critical_threshold_percent", "must be between 2 and 100")
	}
	if c.Storage.CriticalThresholdPercent <= c.Storage.WarnThresholdPercent {
		v.add("storage.critical_threshold_percent", "must be greater than the warning threshold")
	}

	if c.Security.SSHPort < 1 || c.Security.SSHPort > 65535 {
		v.add("security.ssh_port", "must be between 1 and 65535")
	}

	if c.Updates.Channel != "stable" {
		v.add("updates.channel", "the only supported channel is stable")
	}
	if !ValidUpdateRepository(c.Updates.Repository) {
		v.add("updates.repository", "must be a GitHub repository in the form owner/name")
	}

	if !validGitHubAccount(c.Store.GitHubAccount) {
		v.add("store.github_account", "must be a GitHub user name (letters, digits and hyphens)")
	}
	if !validGitHubTopic(c.Store.GitHubTopic) {
		v.add("store.github_topic", "must be a GitHub topic (lowercase letters, digits and hyphens)")
	}
	if c.Store.CheckSeconds < 10 || c.Store.CheckSeconds > 3600 {
		v.add("store.check_seconds", "must be between 10 and 3600 seconds")
	}

	if c.Modules.LogLines < 20 || c.Modules.LogLines > 5000 {
		v.add("modules.log_lines", "must be between 20 and 5000 lines")
	}

	if !contains(LogLevels, c.Advanced.LogLevel) {
		v.add("advanced.log_level", "must be one of %s", strings.Join(LogLevels, ", "))
	}
	if c.Advanced.CommandTimeoutSeconds < 5 || c.Advanced.CommandTimeoutSeconds > 120 {
		v.add("advanced.command_timeout_seconds", "must be between 5 and 120 seconds")
	}

	if len(v.Fields) > 0 {
		return v
	}
	return nil
}

// ValidHostname checks RFC 1123 hostname syntax. Only lowercase ASCII letters,
// digits and hyphens are accepted to avoid locale-dependent hostname issues.
func ValidHostname(h string) bool {
	if len(h) == 0 || len(h) > 63 {
		return false
	}
	if h[0] == '-' || h[len(h)-1] == '-' {
		return false
	}
	for i := 0; i < len(h); i++ {
		ch := h[i]
		isLetter := ch >= 'a' && ch <= 'z'
		isDigit := ch >= '0' && ch <= '9'
		if !isLetter && !isDigit && ch != '-' {
			return false
		}
	}
	return true
}

// validateHTTPURL checks an absolute HTTP(S) URL with a host.
func validateHTTPURL(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return fmt.Errorf("must not be empty")
	}
	u, err := url.Parse(raw)
	if err != nil || u == nil {
		return fmt.Errorf("must be a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("must start with http:// or https://")
	}
	if u.Host == "" {
		return fmt.Errorf("must include a host")
	}
	return nil
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// ValidUpdateRepository checks the "owner/name" path of the GitHub repository
// that provides the OldPC2Cloud releases.
func ValidUpdateRepository(repo string) bool {
	repo = strings.TrimSpace(repo)
	parts := strings.Split(repo, "/")
	if len(parts) != 2 {
		return false
	}
	owner, name := parts[0], parts[1]
	if owner == "" || len(owner) > 39 || name == "" || len(name) > 100 {
		return false
	}
	for i := 0; i < len(owner); i++ {
		ch := owner[i]
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-') {
			return false
		}
	}
	if owner[0] == '-' || owner[len(owner)-1] == '-' {
		return false
	}
	if name == "." || name == ".." || name[0] == '.' {
		return false
	}
	for i := 0; i < len(name); i++ {
		ch := name[i]
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '.' || ch == '_' || ch == '-') {
			return false
		}
	}
	return true
}

// validGitHubAccount checks a GitHub user name: letters, digits and hyphens,
// up to 39 characters, no leading or trailing hyphen.
func validGitHubAccount(s string) bool {
	if s == "" || len(s) > 39 || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-') {
			return false
		}
	}
	return true
}

// validGitHubTopic checks a GitHub topic: lowercase letters, digits and
// hyphens, at most 50 characters.
func validGitHubTopic(s string) bool {
	if s == "" || len(s) > 50 {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-') {
			return false
		}
	}
	return true
}
