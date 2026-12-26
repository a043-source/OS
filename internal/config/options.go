package config

// Language codes supported by the OldPC2Cloud interface and locale settings.
const (
	LanguageEnglish = "en-US"
	LanguageGerman  = "de-DE"
)

// Languages lists the supported interface languages.
var Languages = []string{LanguageEnglish, LanguageGerman}

// Themes lists the delivered interface themes (assets/themes/<name>.json).
// Both themes use semantic status colors; the accent color is chosen separately.
var Themes = []string{"dark", "light"}

// Accents lists the accent colors that can be combined with either theme.
var Accents = []string{"white", "amber", "orange", "red", "green", "blue", "purple"}

// LogLevels lists accepted application log levels.
var LogLevels = []string{"debug", "info", "warn", "error"}

// KeyboardLayout maps an OldPC2Cloud layout code to Debian console and XKB names.
type KeyboardLayout struct {
	Code   string
	Keymap string
	XKB    string
}

// KeyboardLayouts are the console keyboard layouts that OldPC2Cloud can apply.
// Keymap names exist in Debian's kbd package (loadkeys / setupcon).
var KeyboardLayouts = []KeyboardLayout{
	{Code: "us", Keymap: "us", XKB: "us"},
	{Code: "de", Keymap: "de", XKB: "de"},
	{Code: "gb", Keymap: "uk", XKB: "gb"},
	{Code: "fr", Keymap: "fr", XKB: "fr"},
	{Code: "es", Keymap: "es", XKB: "es"},
	{Code: "it", Keymap: "it", XKB: "it"},
	{Code: "pt", Keymap: "pt", XKB: "pt"},
	{Code: "nl", Keymap: "nl", XKB: "nl"},
	{Code: "dk", Keymap: "dk", XKB: "dk"},
	{Code: "no", Keymap: "no", XKB: "no"},
	{Code: "se", Keymap: "se", XKB: "se"},
	{Code: "pl", Keymap: "pl", XKB: "pl"},
	{Code: "cz", Keymap: "cz", XKB: "cz"},
	{Code: "tr", Keymap: "tr", XKB: "tr"},
	{Code: "ru", Keymap: "ru", XKB: "ru"},
}

// KeyboardLayoutByCode finds a layout by its short code.
func KeyboardLayoutByCode(code string) (KeyboardLayout, bool) {
	for _, l := range KeyboardLayouts {
		if l.Code == code {
			return l, true
		}
	}
	return KeyboardLayout{}, false
}

// Timezones is a curated IANA timezone list for keyboard-driven selection.
// Every entry is validated with time.LoadLocation before it can be applied.
var Timezones = []string{
	"UTC",
	"Europe/Berlin",
	"Europe/Vienna",
	"Europe/Zurich",
	"Europe/London",
	"Europe/Dublin",
	"Europe/Paris",
	"Europe/Amsterdam",
	"Europe/Brussels",
	"Europe/Madrid",
	"Europe/Rome",
	"Europe/Lisbon",
	"Europe/Warsaw",
	"Europe/Prague",
	"Europe/Stockholm",
	"Europe/Oslo",
	"Europe/Copenhagen",
	"Europe/Helsinki",
	"Europe/Athens",
	"Europe/Bucharest",
	"Europe/Budapest",
	"Europe/Kyiv",
	"Europe/Istanbul",
	"Europe/Moscow",
	"America/New_York",
	"America/Chicago",
	"America/Denver",
	"America/Los_Angeles",
	"America/Toronto",
	"America/Mexico_City",
	"America/Sao_Paulo",
	"America/Argentina/Buenos_Aires",
	"Africa/Cairo",
	"Africa/Johannesburg",
	"Asia/Dubai",
	"Asia/Kolkata",
	"Asia/Bangkok",
	"Asia/Singapore",
	"Asia/Shanghai",
	"Asia/Tokyo",
	"Asia/Seoul",
	"Australia/Sydney",
	"Pacific/Auckland",
	"Pacific/Honolulu",
}

// DefaultConnectivityURL is fetched to verify real network connectivity.
const DefaultConnectivityURL = "http://deb.debian.org/debian/README"
