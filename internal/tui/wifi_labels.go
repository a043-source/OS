package tui

import (
	"oldpc2cloud/internal/i18n"
	"oldpc2cloud/internal/network"
)

// wifiSecurityLabel is the short security text shown next to a scanned network
// in the Network app.
func wifiSecurityLabel(n network.WifiNetwork, lang string) string {
	if !n.Secured() {
		return i18n.T(lang, "Open", "Offen")
	}
	if !n.Supported() {
		return n.Security + " (" + i18n.T(lang, "unsupported", "nicht unterstützt") + ")"
	}
	return n.Security
}
