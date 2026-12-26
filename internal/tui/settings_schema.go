package tui

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/i18n"
)

type settingKind int

const (
	settingToggle settingKind = iota
	settingSelect
	settingText
	settingNumber
)

type settingOption struct {
	value   string
	labelEn string
	labelDe string
}

func (o settingOption) label(lang string) string {
	if i18n.IsGerman(lang) {
		return o.labelDe
	}
	return o.labelEn
}

type settingDef struct {
	key      string
	labelEn  string
	labelDe  string
	helpEn   string
	helpDe   string
	kind     settingKind
	readOnly bool
	get      func(*config.Config) string
	set      func(*config.Config, string) error
	options  func(*config.Config) []settingOption
	parse    func(lang, raw string) (normalized string, errMsg string)
}

func (d settingDef) label(lang string) string {
	if i18n.IsGerman(lang) && d.labelDe != "" {
		return d.labelDe
	}
	return d.labelEn
}

func (d settingDef) help(lang string) string {
	if i18n.IsGerman(lang) && d.helpDe != "" {
		return d.helpDe
	}
	return d.helpEn
}

type settingCategory struct {
	key     string
	labelEn string
	labelDe string
	fields  []settingDef
}

func (c settingCategory) label(lang string) string {
	if i18n.IsGerman(lang) && c.labelDe != "" {
		return c.labelDe
	}
	return c.labelEn
}

func boolValue(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func toggleDef(key, labelEn, labelDe, helpEn, helpDe string, get func(*config.Config) bool, set func(*config.Config, bool)) settingDef {
	return settingDef{
		key: key, labelEn: labelEn, labelDe: labelDe, helpEn: helpEn, helpDe: helpDe,
		kind: settingToggle,
		get:  func(c *config.Config) string { return boolValue(get(c)) },
		set: func(c *config.Config, raw string) error {
			set(c, raw == "true")
			return nil
		},
	}
}

func selectDef(key, labelEn, labelDe, helpEn, helpDe string, get func(*config.Config) string, set func(*config.Config, string), options func(*config.Config) []settingOption) settingDef {
	return settingDef{
		key: key, labelEn: labelEn, labelDe: labelDe, helpEn: helpEn, helpDe: helpDe,
		kind:    settingSelect,
		get:     get,
		set:     func(c *config.Config, v string) error { set(c, v); return nil },
		options: options,
	}
}

func numberParse(min, max int) func(lang, raw string) (string, string) {
	return func(lang, raw string) (string, string) {
		raw = strings.TrimSpace(raw)
		n, err := strconv.Atoi(raw)
		if err != nil || n < min || n > max {
			return "", i18n.T(lang, fmt.Sprintf("Enter a whole number between %d and %d.", min, max), fmt.Sprintf("Gib eine ganze Zahl zwischen %d und %d ein.", min, max))
		}
		return strconv.Itoa(n), ""
	}
}

func numberDef(key, labelEn, labelDe, helpEn, helpDe string, min, max int, get func(*config.Config) int, set func(*config.Config, int)) settingDef {
	return settingDef{
		key: key, labelEn: labelEn, labelDe: labelDe, helpEn: helpEn, helpDe: helpDe,
		kind:  settingNumber,
		get:   func(c *config.Config) string { return strconv.Itoa(get(c)) },
		parse: numberParse(min, max),
		set: func(c *config.Config, raw string) error {
			n, err := strconv.Atoi(raw)
			if err != nil {
				return err
			}
			set(c, n)
			return nil
		},
	}
}

func textDef(key, labelEn, labelDe, helpEn, helpDe string, get func(*config.Config) string, set func(*config.Config, string), parse func(lang, raw string) (string, string)) settingDef {
	return settingDef{
		key: key, labelEn: labelEn, labelDe: labelDe, helpEn: helpEn, helpDe: helpDe,
		kind:  settingText,
		get:   get,
		parse: parse,
		set: func(c *config.Config, raw string) error {
			set(c, raw)
			return nil
		},
	}
}

func readOnlyDef(key, labelEn, labelDe, helpEn, helpDe string, get func(*config.Config) string) settingDef {
	return settingDef{
		key: key, labelEn: labelEn, labelDe: labelDe, helpEn: helpEn, helpDe: helpDe,
		kind: settingText, readOnly: true,
		get: get,
	}
}

// allSettingCategories returns the ordered settings categories and field
// definitions. Closures read and write the supplied draft configuration.
func allSettingCategories() []settingCategory {
	return []settingCategory{
		{
			key: "general", labelEn: "General", labelDe: "Allgemein",
			fields: []settingDef{
				textDef("system.hostname", "Hostname", "Hostname",
					"Name of this server on the local network (lowercase letters, digits, hyphens).",
					"Name des Servers im lokalen Netzwerk (Kleinbuchstaben, Ziffern, Bindestriche).",
					func(c *config.Config) string { return c.System.Hostname },
					func(c *config.Config, v string) { c.System.Hostname = v },
					func(lang, raw string) (string, string) {
						v := strings.TrimSpace(raw)
						if !config.ValidHostname(v) {
							return "", i18n.T(lang,
								"Use 1-63 lowercase letters, digits or hyphens. Do not start or end with a hyphen.",
								"Nutze 1-63 Kleinbuchstaben, Ziffern oder Bindestriche. Beginne und ende nicht mit einem Bindestrich.")
						}
						return v, ""
					}),
				selectDef("system.timezone", "Timezone", "Zeitzone",
					"IANA timezone used for the clock and scheduled jobs. Applied with timedatectl on save.",
					"IANA-Zeitzone für Uhrzeit und geplante Aufgaben. Wird beim Speichern per timedatectl angewendet.",
					func(c *config.Config) string { return c.System.Timezone },
					func(c *config.Config, v string) { c.System.Timezone = v },
					timezoneOptions),
				selectDef("system.language", "Language", "Sprache",
					"Language of the OldPC2Cloud interface. Applied immediately after saving.",
					"Sprache der OldPC2Cloud-Oberfläche. Wird nach dem Speichern sofort angewendet.",
					func(c *config.Config) string { return c.System.Language },
					func(c *config.Config, v string) { c.System.Language = v },
					func(*config.Config) []settingOption {
						return []settingOption{
							{value: config.LanguageEnglish, labelEn: "English (en-US)", labelDe: "English (en-US)"},
							{value: config.LanguageGerman, labelEn: "Deutsch (de-DE)", labelDe: "Deutsch (de-DE)"},
						}
					}),
				selectDef("system.keyboard_layout", "Keyboard layout", "Tastaturlayout",
					"Console keyboard layout. Applied immediately with setupcon or loadkeys.",
					"Tastaturlayout der Konsole. Wird sofort per setupcon oder loadkeys angewendet.",
					func(c *config.Config) string { return c.System.KeyboardLayout },
					func(c *config.Config, v string) { c.System.KeyboardLayout = v },
					func(*config.Config) []settingOption {
						opts := make([]settingOption, 0, len(config.KeyboardLayouts))
						for _, l := range config.KeyboardLayouts {
							opts = append(opts, settingOption{
								value:   l.Code,
								labelEn: keyboardLabel(l.Code, config.LanguageEnglish) + "  [" + l.Code + "]",
								labelDe: keyboardLabel(l.Code, config.LanguageGerman) + "  [" + l.Code + "]",
							})
						}
						return opts
					}),
			},
		},
		{
			key: "appearance", labelEn: "Appearance", labelDe: "Darstellung",
			fields: []settingDef{
				selectDef("interface.theme", "Background", "Hintergrund",
					"Dark slate or light background. Status colors stay green, amber and red; the accent color highlights selected rows, titles and markers. Applied immediately after saving.",
					"Dunkler Schieferton oder heller Hintergrund. Statusfarben bleiben grün, bernstein und rot; die Akzentfarbe hebt ausgewählte Zeilen, Titel und Markierungen hervor. Wird nach dem Speichern sofort angewendet.",
					func(c *config.Config) string { return c.Interface.Theme },
					func(c *config.Config, v string) { c.Interface.Theme = v },
					themeOptions),
				selectDef("interface.accent", "Accent color", "Akzentfarbe",
					"The highlight color for selected rows, titles and markers. Status colors stay green, amber and red. Applied immediately after saving.",
					"Die Hervorhebungsfarbe für ausgewählte Zeilen, Titel und Markierungen. Statusfarben bleiben grün, bernstein und rot. Wird nach dem Speichern sofort angewendet.",
					func(c *config.Config) string { return c.Interface.Accent },
					func(c *config.Config, v string) { c.Interface.Accent = v },
					accentOptions),
				toggleDef("interface.animations", "Animations", "Animationen",
					"Pulsing header marker, loading spinners and the startup animation.",
					"Pulsierender Punkt in der Kopfzeile, Ladeanimationen und Startanimation.",
					func(c *config.Config) bool { return c.Interface.Animations },
					func(c *config.Config, v bool) { c.Interface.Animations = v }),
				toggleDef("interface.show_clock", "Show clock", "Uhrzeit anzeigen",
					"Show the current date and time in the header.",
					"Zeigt Datum und Uhrzeit in der Kopfzeile an.",
					func(c *config.Config) bool { return c.Interface.ShowClock },
					func(c *config.Config, v bool) { c.Interface.ShowClock = v }),
				toggleDef("interface.show_system_stats", "Header system stats", "Systemwerte in Kopfzeile",
					"Show live CPU and RAM usage in the header. The Dashboard always shows full statistics.",
					"Zeigt CPU- und RAM-Auslastung in der Kopfzeile. Das Dashboard zeigt immer alle Werte.",
					func(c *config.Config) bool { return c.Interface.ShowSystemStats },
					func(c *config.Config, v bool) { c.Interface.ShowSystemStats = v }),
				numberDef("interface.refresh_interval_seconds", "Refresh interval (seconds)", "Aktualisierungsintervall (Sekunden)",
					"Seconds between live statistics refreshes (1-10).",
					"Sekunden zwischen zwei Aktualisierungen der Live-Werte (1-10).",
					1, 10,
					func(c *config.Config) int { return c.Interface.RefreshIntervalSeconds },
					func(c *config.Config, v int) { c.Interface.RefreshIntervalSeconds = v }),
			},
		},
		{
			key: "sounds", labelEn: "Sounds", labelDe: "Töne",
			fields: []settingDef{
				toggleDef("sound.enabled", "Sound enabled", "Ton aktiviert",
					"Master switch for OldPC2Cloud sounds. Playback uses ALSA (aplay).",
					"Hauptschalter für OldPC2Cloud-Töne. Die Wiedergabe nutzt ALSA (aplay).",
					func(c *config.Config) bool { return c.Sound.Enabled },
					func(c *config.Config, v bool) { c.Sound.Enabled = v }),
				toggleDef("sound.startup.enabled", "Startup sound", "Startton",
					"Play a WAV file once when OldPC2Cloud starts.",
					"Spielt beim Start von OldPC2Cloud einmal eine WAV-Datei ab.",
					func(c *config.Config) bool { return c.Sound.Startup.Enabled },
					func(c *config.Config, v bool) { c.Sound.Startup.Enabled = v }),
				textDef("sound.startup.file", "Startup sound file", "Startton-Datei",
					"Absolute path to an uncompressed PCM WAV file (8, 16, 24 or 32 bit). Played on next startup if it exists.",
					"Absoluter Pfad zu einer unkomprimierten PCM-WAV-Datei (8, 16, 24 oder 32 Bit). Wird beim nächsten Start abgespielt, wenn sie existiert.",
					func(c *config.Config) string { return c.Sound.Startup.File },
					func(c *config.Config, v string) { c.Sound.Startup.File = v },
					func(lang, raw string) (string, string) {
						v := strings.TrimSpace(raw)
						if v == "" || !strings.HasPrefix(v, "/") || strings.ContainsAny(v, "\x00\n\r") || len(v) > 512 {
							return "", i18n.T(lang, "Enter an absolute file path starting with / (at most 512 characters).", "Gib einen absoluten Dateipfad beginnend mit / ein (höchstens 512 Zeichen).")
						}
						return v, ""
					}),
				numberDef("sound.startup.volume", "Startup volume", "Lautstärke Startton",
					"Playback volume from 0 to 100. Applied by scaling the WAV samples, so no mixer is required.",
					"Lautstärke von 0 bis 100. Wird durch Skalieren der WAV-Abtastwerte angewendet, daher ist kein Mixer nötig.",
					0, 100,
					func(c *config.Config) int { return c.Sound.Startup.Volume },
					func(c *config.Config, v int) { c.Sound.Startup.Volume = v }),
			},
		},
		{
			key: "boot", labelEn: "Boot", labelDe: "Start",
			fields: []settingDef{
				toggleDef("boot.show_logo", "Show logo", "Logo anzeigen",
					"Show the block OldPC2Cloud logo on the startup screen.",
					"Zeigt das OldPC2Cloud-Blocklogo auf dem Startbildschirm.",
					func(c *config.Config) bool { return c.Boot.ShowLogo },
					func(c *config.Config, v bool) { c.Boot.ShowLogo = v }),
				numberDef("boot.startup_delay", "Startup delay (seconds)", "Startverzögerung (Sekunden)",
					"How long the startup screen stays visible before onboarding or the dashboard (0-15 seconds).",
					"Wie lange der Startbildschirm vor Einrichtung oder Dashboard sichtbar bleibt (0-15 Sekunden).",
					0, 15,
					func(c *config.Config) int { return c.Boot.StartupDelay },
					func(c *config.Config, v int) { c.Boot.StartupDelay = v }),
				toggleDef("boot.start_on_boot", "Start on boot", "Beim Start ausführen",
					"Enables or disables the oldpc2cloud systemd service. If turned off, the console stays dark after the next boot until the service is started.",
					"Aktiviert oder deaktiviert den systemd-Dienst oldpc2cloud. Wenn aus, bleibt die Konsole nach dem nächsten Start dunkel, bis der Dienst gestartet wird.",
					func(c *config.Config) bool { return c.Boot.StartOnBoot },
					func(c *config.Config, v bool) { c.Boot.StartOnBoot = v }),
			},
		},
		{
			key: "network", labelEn: "Network", labelDe: "Netzwerk",
			fields: []settingDef{
				toggleDef("network.dhcp", "Prefer DHCP", "DHCP bevorzugen",
					"Default addressing mode for the Ethernet setup screen. Existing connections are changed in the Network app.",
					"Standard-Adressierungsart im Ethernet-Einrichtungsbildschirm. Bestehende Verbindungen änderst du in der Netzwerk-App.",
					func(c *config.Config) bool { return c.Network.DHCP },
					func(c *config.Config, v bool) { c.Network.DHCP = v }),
				toggleDef("network.wifi_enabled", "Wi-Fi enabled", "WLAN aktiviert",
					"Switches the NetworkManager Wi-Fi radio on or off immediately.",
					"Schaltet das WLAN-Radio von NetworkManager sofort ein oder aus.",
					func(c *config.Config) bool { return c.Network.WifiEnabled },
					func(c *config.Config, v bool) { c.Network.WifiEnabled = v }),
				toggleDef("network.ethernet_enabled", "Ethernet enabled", "Ethernet aktiviert",
					"Lets NetworkManager manage or unmanage Ethernet interfaces. Turning this off disconnects wired networking.",
					"Lässt NetworkManager Ethernet-Schnittstellen verwalten oder nicht. Ausschalten trennt die kabelgebundene Verbindung.",
					func(c *config.Config) bool { return c.Network.EthernetEnabled },
					func(c *config.Config, v bool) { c.Network.EthernetEnabled = v }),
				textDef("network.connectivity_check_url", "Connectivity check URL", "URL der Verbindungsprüfung",
					"HTTP(S) address fetched to verify real internet access after connecting.",
					"HTTP(S)-Adresse, die nach dem Verbinden abgerufen wird, um echten Internetzugang zu prüfen.",
					func(c *config.Config) string { return c.Network.ConnectivityCheckURL },
					func(c *config.Config, v string) { c.Network.ConnectivityCheckURL = v },
					func(lang, raw string) (string, string) {
						v := strings.TrimSpace(raw)
						u, err := url.Parse(v)
						if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
							return "", i18n.T(lang, "Enter a complete HTTP or HTTPS URL, for example http://deb.debian.org/debian/README", "Gib eine vollständige HTTP- oder HTTPS-Adresse ein, zum Beispiel http://deb.debian.org/debian/README")
						}
						return v, ""
					}),
				textDef("network.dns", "DNS servers", "DNS-Server",
					"Comma-separated DNS servers used for new manual IPv4 connections (1-4 addresses).",
					"Kommagetrennte DNS-Server für neue manuelle IPv4-Verbindungen (1-4 Adressen).",
					func(c *config.Config) string { return strings.Join(c.Network.DNS, ", ") },
					func(c *config.Config, v string) {
						var out []string
						for _, p := range strings.Split(v, ",") {
							p = strings.TrimSpace(p)
							if p != "" {
								out = append(out, p)
							}
						}
						c.Network.DNS = out
					},
					func(lang, raw string) (string, string) {
						var out []string
						for _, p := range strings.Split(raw, ",") {
							p = strings.TrimSpace(p)
							if p == "" {
								continue
							}
							ip := net.ParseIP(p)
							if ip == nil {
								return "", i18n.T(lang, fmt.Sprintf("%q is not a valid IP address.", p), fmt.Sprintf("%q ist keine gültige IP-Adresse.", p))
							}
							out = append(out, ip.String())
						}
						if len(out) < 1 || len(out) > 4 {
							return "", i18n.T(lang, "Enter 1 to 4 DNS server addresses separated by commas.", "Gib 1 bis 4 DNS-Server-Adressen durch Kommas getrennt ein.")
						}
						return strings.Join(out, ", "), ""
					}),
			},
		},
		{
			key: "storage", labelEn: "Storage", labelDe: "Speicher",
			fields: []settingDef{
				numberDef("storage.warn_threshold_percent", "Warning threshold (%)", "Warnschwelle (%)",
					"Usage percentage at which filesystems show a warning (1-99).",
					"Belegung in Prozent, ab der Dateisysteme eine Warnung zeigen (1-99).",
					1, 99,
					func(c *config.Config) int { return c.Storage.WarnThresholdPercent },
					func(c *config.Config, v int) { c.Storage.WarnThresholdPercent = v }),
				numberDef("storage.critical_threshold_percent", "Critical threshold (%)", "Kritische Schwelle (%)",
					"Usage percentage at which filesystems are marked critical. Must be greater than the warning threshold.",
					"Belegung in Prozent, ab der Dateisysteme als kritisch gelten. Muss größer als die Warnschwelle sein.",
					2, 100,
					func(c *config.Config) int { return c.Storage.CriticalThresholdPercent },
					func(c *config.Config, v int) { c.Storage.CriticalThresholdPercent = v }),
				toggleDef("storage.show_virtual_filesystems", "Show virtual filesystems", "Virtuelle Dateisysteme anzeigen",
					"Include pseudo filesystems such as tmpfs and proc in the Storage app and disk statistics.",
					"Zeigt Pseudo-Dateisysteme wie tmpfs und proc in der Speicher-App und den Speicherstatistiken.",
					func(c *config.Config) bool { return c.Storage.ShowVirtualFilesystems },
					func(c *config.Config, v bool) { c.Storage.ShowVirtualFilesystems = v }),
			},
		},
		{
			key: "security", labelEn: "Security", labelDe: "Sicherheit",
			fields: []settingDef{
				toggleDef("security.ssh_enabled", "Enable SSH", "SSH aktivieren",
					"Enables sshd for remote administration with the administrator account. Root login stays disabled.",
					"Aktiviert sshd für die Fernwartung mit dem Administratorkonto. Die root-Anmeldung bleibt deaktiviert.",
					func(c *config.Config) bool { return c.Security.SSHEnabled },
					func(c *config.Config, v bool) { c.Security.SSHEnabled = v }),
				numberDef("security.ssh_port", "SSH port", "SSH-Port",
					"TCP port for SSH (1-65535). Changing it restarts SSH when enabled.",
					"TCP-Port für SSH (1-65535). Eine Änderung startet SSH neu, wenn es aktiviert ist.",
					1, 65535,
					func(c *config.Config) int { return c.Security.SSHPort },
					func(c *config.Config, v int) { c.Security.SSHPort = v }),
				toggleDef("security.ssh_password_auth", "SSH password login", "SSH-Passwortanmeldung",
					"Allow password authentication for SSH. Key-based login stays enabled.",
					"Erlaubt die Anmeldung per Passwort für SSH. Die Anmeldung per Schlüssel bleibt aktiviert.",
					func(c *config.Config) bool { return c.Security.SSHPasswordAuth },
					func(c *config.Config, v bool) { c.Security.SSHPasswordAuth = v }),
			},
		},
		{
			key: "updates", labelEn: "Updates", labelDe: "Aktualisierungen",
			fields: []settingDef{
				toggleDef("updates.auto_check", "Automatic updates", "Automatische Updates",
					"When the Updates app opens, a new release is downloaded, installed and the PC restarts automatically.",
					"Beim Öffnen der Updates-App wird ein neues Release automatisch heruntergeladen, installiert und der PC neu gestartet.",
					func(c *config.Config) bool { return c.Updates.AutoCheck },
					func(c *config.Config, v bool) { c.Updates.AutoCheck = v }),
				textDef("updates.repository", "GitHub repository", "GitHub-Repository",
					"Public repository (owner/name) whose GitHub Releases contain oldpc2cloud.iso and its SHA-256 checksum.",
					"Öffentliches Repository (owner/name), dessen GitHub-Releases oldpc2cloud.iso und die SHA-256-Prüfsumme enthalten.",
					func(c *config.Config) string { return c.Updates.Repository },
					func(c *config.Config, v string) { c.Updates.Repository = v },
					func(lang, raw string) (string, string) {
						v := strings.TrimSpace(raw)
						if !config.ValidUpdateRepository(v) {
							return "", i18n.T(lang, "Enter owner/name, for example a043-source/OS", "Gib owner/name ein, zum Beispiel a043-source/OS")
						}
						return v, ""
					}),
				readOnlyDef("updates.channel", "Update channel", "Update-Kanal",
					"Only the stable channel is supported. Every published release is on the stable channel.",
					"Es wird nur der stabile Kanal unterstützt. Jedes veröffentlichte Release gehört zum stabilen Kanal.",
					func(c *config.Config) string { return c.Updates.Channel }),
			},
		},
		{
			key: "store", labelEn: "App Store", labelDe: "App Store",
			fields: []settingDef{
				toggleDef("store.enabled", "Enable store", "Store aktivieren",
					"Lists the public GitHub repositories of the account below that carry the module topic and have a release.",
					"Zeigt die öffentlichen GitHub-Repositories des unten genannten Kontos, die das Modul-Topic haben und ein Release besitzen.",
					func(c *config.Config) bool { return c.Store.Enabled },
					func(c *config.Config, v bool) { c.Store.Enabled = v }),
				textDef("store.github_account", "GitHub account", "GitHub-Konto",
					"Modules are searched in the public repositories of this GitHub account.",
					"Module werden in den öffentlichen Repositories dieses GitHub-Kontos gesucht.",
					func(c *config.Config) string { return c.Store.GitHubAccount },
					func(c *config.Config, v string) { c.Store.GitHubAccount = v },
					func(lang, raw string) (string, string) {
						v := strings.TrimSpace(raw)
						if v == "" || len(v) > 39 || strings.ContainsAny(v, " /\\") {
							return "", i18n.T(lang, "Enter a GitHub user name, for example a043-source", "Gib einen GitHub-Benutzernamen ein, zum Beispiel a043-source")
						}
						return v, ""
					}),
				textDef("store.github_topic", "Module topic", "Modul-Topic",
					"Only repositories with this GitHub topic are listed in the App Store.",
					"Nur Repositories mit diesem GitHub-Topic erscheinen im App Store.",
					func(c *config.Config) string { return c.Store.GitHubTopic },
					func(c *config.Config, v string) { c.Store.GitHubTopic = v },
					func(lang, raw string) (string, string) {
						v := strings.ToLower(strings.TrimSpace(raw))
						if v == "" || strings.ContainsAny(v, " /\\#") {
							return "", i18n.T(lang, "Enter a GitHub topic, for example module-os", "Gib ein GitHub-Topic ein, zum Beispiel module-os")
						}
						return v, ""
					}),
				readOnlyDef("store.check_seconds", "Check interval", "Prüfintervall",
					"The App Store asks GitHub for new modules and updates every 30 seconds.",
					"Der App Store fragt GitHub alle 30 Sekunden nach neuen Modulen und Updates.",
					func(c *config.Config) string { return fmt.Sprintf("%ds", c.Store.CheckSeconds) }),
			},
		},
		{
			key: "advanced", labelEn: "Advanced", labelDe: "Erweitert",
			fields: []settingDef{
				selectDef("advanced.log_level", "Log level", "Protokollstufe",
					"Verbosity of the OldPC2Cloud journal log. Applied immediately.",
					"Ausführlichkeit des OldPC2Cloud-Protokolls im Journal. Wird sofort angewendet.",
					func(c *config.Config) string { return c.Advanced.LogLevel },
					func(c *config.Config, v string) { c.Advanced.LogLevel = v },
					func(*config.Config) []settingOption {
						return []settingOption{
							{value: "debug", labelEn: "debug", labelDe: "debug"},
							{value: "info", labelEn: "info", labelDe: "info"},
							{value: "warn", labelEn: "warn", labelDe: "warn"},
							{value: "error", labelEn: "error", labelDe: "error"},
						}
					}),
				numberDef("advanced.command_timeout_seconds", "Command timeout (seconds)", "Befehlszeitlimit (Sekunden)",
					"Maximum time for host commands such as nmcli, hostnamectl and systemctl (5-120 seconds).",
					"Maximale Dauer für Systembefehle wie nmcli, hostnamectl und systemctl (5-120 Sekunden).",
					5, 120,
					func(c *config.Config) int { return c.Advanced.CommandTimeoutSeconds },
					func(c *config.Config, v int) { c.Advanced.CommandTimeoutSeconds = v }),
			},
		},
	}
}

func timezoneOptions(cfg *config.Config) []settingOption {
	opts := make([]settingOption, 0, len(config.Timezones)+1)
	found := false
	for _, tz := range config.Timezones {
		opts = append(opts, settingOption{value: tz, labelEn: tz, labelDe: tz})
		if tz == cfg.System.Timezone {
			found = true
		}
	}
	if !found && cfg.System.Timezone != "" {
		opts = append([]settingOption{{value: cfg.System.Timezone, labelEn: cfg.System.Timezone + "  (current)", labelDe: cfg.System.Timezone + "  (aktuell)"}}, opts...)
	}
	return opts
}

func themeOptions(*config.Config) []settingOption {
	return []settingOption{
		{value: "dark", labelEn: "Dark background (default)", labelDe: "Dunkler Hintergrund (Standard)"},
		{value: "light", labelEn: "Light background", labelDe: "Heller Hintergrund"},
	}
}

func accentOptions(*config.Config) []settingOption {
	return []settingOption{
		{value: "white", labelEn: "White", labelDe: "Weiß"},
		{value: "amber", labelEn: "Amber", labelDe: "Bernstein"},
		{value: "orange", labelEn: "Orange", labelDe: "Orange"},
		{value: "red", labelEn: "Red", labelDe: "Rot"},
		{value: "green", labelEn: "Green", labelDe: "Grün"},
		{value: "blue", labelEn: "Blue", labelDe: "Blau"},
		{value: "purple", labelEn: "Purple", labelDe: "Violett"},
	}
}
