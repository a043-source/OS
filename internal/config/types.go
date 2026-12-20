// Package config implements the OldPC2Cloud settings schema, validation,
// migrations and safe persistence.
package config

// CurrentVersion is the settings schema version written by this build.
const CurrentVersion = 3

// DefaultUpdateRepository is the GitHub repository whose Releases carry the
// OldPC2Cloud ISO image.
const DefaultUpdateRepository = "a043-source/OS"

// Config is the complete OldPC2Cloud configuration stored in
// /etc/oldpc2cloud/settings.json. Secrets are never stored here.
type Config struct {
	ConfigVersion int             `json:"config_version"`
	System        SystemConfig    `json:"system"`
	Boot          BootConfig      `json:"boot"`
	Sound         SoundConfig     `json:"sound"`
	Interface     InterfaceConfig `json:"interface"`
	Network       NetworkConfig   `json:"network"`
	Storage       StorageConfig   `json:"storage"`
	Security      SecurityConfig  `json:"security"`
	Updates       UpdatesConfig   `json:"updates"`
	Store         StoreConfig     `json:"store"`
	Modules       ModulesConfig   `json:"modules"`
	Advanced      AdvancedConfig  `json:"advanced"`
}

// SystemConfig holds identity and locale settings.
type SystemConfig struct {
	Name           string `json:"name"`
	Hostname       string `json:"hostname"`
	Language       string `json:"language"`
	Timezone       string `json:"timezone"`
	KeyboardLayout string `json:"keyboard_layout"`
}

// BootConfig controls the startup experience.
type BootConfig struct {
	ShowLogo     bool `json:"show_logo"`
	StartupDelay int  `json:"startup_delay"`
	StartOnBoot  bool `json:"start_on_boot"`
}

// SoundConfig controls audio feedback.
type SoundConfig struct {
	Enabled bool               `json:"enabled"`
	Startup StartupSoundConfig `json:"startup"`
}

// StartupSoundConfig controls the boot chime.
type StartupSoundConfig struct {
	Enabled bool   `json:"enabled"`
	File    string `json:"file"`
	Volume  int    `json:"volume"`
}

// InterfaceConfig controls look and refresh behavior of the TUI.
type InterfaceConfig struct {
	Theme                  string `json:"theme"`
	Accent                 string `json:"accent"`
	Animations             bool   `json:"animations"`
	ShowClock              bool   `json:"show_clock"`
	ShowSystemStats        bool   `json:"show_system_stats"`
	RefreshIntervalSeconds int    `json:"refresh_interval_seconds"`
}

// NetworkConfig holds defaults and NetworkManager preferences.
type NetworkConfig struct {
	DHCP                 bool     `json:"dhcp"`
	WifiEnabled          bool     `json:"wifi_enabled"`
	EthernetEnabled      bool     `json:"ethernet_enabled"`
	ConnectivityCheckURL string   `json:"connectivity_check_url"`
	DNS                  []string `json:"dns"`
}

// StorageConfig controls usage warnings and what the Storage screen lists.
type StorageConfig struct {
	WarnThresholdPercent     int  `json:"warn_threshold_percent"`
	CriticalThresholdPercent int  `json:"critical_threshold_percent"`
	ShowVirtualFilesystems   bool `json:"show_virtual_filesystems"`
}

// SecurityConfig controls remote administration.
type SecurityConfig struct {
	SSHEnabled      bool `json:"ssh_enabled"`
	SSHPort         int  `json:"ssh_port"`
	SSHPasswordAuth bool `json:"ssh_password_auth"`
}

// UpdatesConfig controls the GitHub release updater.
type UpdatesConfig struct {
	Channel    string `json:"channel"`
	AutoCheck  bool   `json:"auto_check"`
	Repository string `json:"repository"`
}

// StoreConfig controls the App Store. The store lists the public GitHub
// repositories of GitHubAccount that carry GitHubTopic and have a release.
type StoreConfig struct {
	Enabled       bool   `json:"enabled"`
	GitHubAccount string `json:"github_account"`
	GitHubTopic   string `json:"github_topic"`
	CheckSeconds  int    `json:"check_seconds"`
	// Repository, IndexPath and RefreshHours are kept so older settings files
	// still load. The App Store no longer uses a single index file.
	Repository   string `json:"repository,omitempty"`
	IndexPath    string `json:"index_path,omitempty"`
	RefreshHours int    `json:"refresh_hours,omitempty"`
}

// ModulesConfig controls installed-module presentation.
type ModulesConfig struct {
	LogLines int `json:"log_lines"`
}

// AdvancedConfig holds diagnostic settings.
type AdvancedConfig struct {
	LogLevel              string `json:"log_level"`
	CommandTimeoutSeconds int    `json:"command_timeout_seconds"`
}
