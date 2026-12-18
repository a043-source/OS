// Package i18n provides the small two-language translation helper used by the
// TUI. English and German strings live next to the UI text they describe.
package i18n

import "strings"

// Supported language codes.
const (
	English = "en-US"
	German  = "de-DE"
)

// Normalize maps a language code to a supported code.
func Normalize(lang string) string {
	if strings.HasPrefix(strings.ToLower(lang), "de") {
		return German
	}
	return English
}

// T picks the English or German text for lang.
func T(lang, en, de string) string {
	if Normalize(lang) == German {
		return de
	}
	return en
}

// IsGerman reports whether the language is German.
func IsGerman(lang string) bool { return Normalize(lang) == German }
