// Package config implements the OldPC2Cloud settings schema, validation,
// migrations and safe persistence.
package config

// CurrentVersion is the settings schema version written by this build.
const CurrentVersion = 2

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

// UpdatesConfig is reserved for the future update subsystem.
type UpdatesConfig struct {
	Channel   string `json:"channel"`
	AutoCheck bool   `json:"auto_check"`
}

// StoreConfig is reserved for the future module marketplace. The prototype
// rejects enabled=true because the store is Coming Soon.
type StoreConfig struct {
	Enabled      bool   `json:"enabled"`
	Repository   string `json:"repository"`
	IndexPath    string `json:"index_path"`
	RefreshHours int    `json:"refresh_hours"`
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
