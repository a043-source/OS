package config

// Default returns a complete, valid configuration with sensible defaults.
func Default() *Config {
	return &Config{
		ConfigVersion: CurrentVersion,
		System: SystemConfig{
			Name:           "OldPC2Cloud",
			Hostname:       "oldpc-server",
			Language:       LanguageEnglish,
			Timezone:       "UTC",
			KeyboardLayout: "us",
		},
		Boot: BootConfig{
			ShowLogo:     true,
			StartupDelay: 1,
			StartOnBoot:  true,
		},
		Sound: SoundConfig{
			Enabled: true,
			Startup: StartupSoundConfig{
				Enabled: true,
				File:    "/usr/share/oldpc2cloud/sounds/startup.wav",
				Volume:  70,
			},
		},
		Interface: InterfaceConfig{
			Theme:                  "dark",
			Accent:                 "white",
			Animations:             true,
			ShowClock:              true,
			ShowSystemStats:        true,
			RefreshIntervalSeconds: 2,
		},
		Network: NetworkConfig{
			DHCP:                 true,
			WifiEnabled:          true,
			EthernetEnabled:      true,
			ConnectivityCheckURL: DefaultConnectivityURL,
			DNS:                  []string{"9.9.9.9", "1.1.1.1"},
		},
		Storage: StorageConfig{
			WarnThresholdPercent:     85,
			CriticalThresholdPercent: 95,
			ShowVirtualFilesystems:   false,
		},
		Security: SecurityConfig{
			SSHEnabled:      false,
			SSHPort:         22,
			SSHPasswordAuth: true,
		},
		Updates: UpdatesConfig{
			Channel:    "stable",
			AutoCheck:  true,
			Repository: DefaultUpdateRepository,
		},
		Store: StoreConfig{
			Enabled:       true,
			GitHubAccount: "a043-source",
			GitHubTopic:   "module-os",
			CheckSeconds:  30,
		},
		Modules: ModulesConfig{
			LogLines: 200,
		},
		Advanced: AdvancedConfig{
			LogLevel:              "info",
			CommandTimeoutSeconds: 30,
		},
	}
}

// Clone returns a deep copy of the configuration.
func (c *Config) Clone() *Config {
	if c == nil {
		return nil
	}
	out := *c
	out.Network.DNS = append([]string(nil), c.Network.DNS...)
	return &out
}
