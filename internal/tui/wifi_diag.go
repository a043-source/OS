package tui

import (
	"fmt"
	"strings"

	"oldpc2cloud/internal/i18n"
	"oldpc2cloud/internal/network"
)

// wifiDiagnosisLines turns real Wi-Fi diagnostics into short text lines for
// the onboarding and network screens. Callers wrap the lines to their width.
func wifiDiagnosisLines(d *network.WifiDiagnostic, lang string) []string {
	if d == nil {
		return nil
	}
	var lines []string

	kernel := d.Kernel
	if kernel == "" || kernel == "unknown" {
		kernel = i18n.T(lang, "unknown", "unbekannt")
	}
	module := i18n.T(lang, "not loaded", "nicht geladen")
	if d.ModuleLoaded {
		module = i18n.T(lang, "loaded", "geladen")
	} else if !d.ModulePresent {
		module = i18n.T(lang, "missing in image", "fehlt im Image")
	}
	firmware := i18n.T(lang, "missing", "fehlt")
	if d.FirmwarePresent {
		firmware = i18n.T(lang, "present", "vorhanden")
	}
	lines = append(lines, fmt.Sprintf(
		i18n.T(lang, "Kernel %s - module rtw88_8821au: %s - firmware rtw8821a_fw.bin: %s", "Kernel %s - Modul rtw88_8821au: %s - Firmware rtw8821a_fw.bin: %s"),
		kernel, module, firmware))

	if d.USBAdapter {
		usb := strings.Join(d.USBIDs, ", ")
		driver := d.USBDriver
		if driver == "" {
			driver = i18n.T(lang, "no driver bound", "kein Treiber gebunden")
		}
		lines = append(lines, fmt.Sprintf(
			i18n.T(lang, "USB adapter %s found (driver: %s)", "USB-Adapter %s gefunden (Treiber: %s)"),
			usb, driver))
	} else {
		lines = append(lines, i18n.T(lang,
			"No RTL8821AU USB adapter (for example TP-Link 2357:0120) found on USB.",
			"Kein RTL8821AU-USB-Adapter (z. B. TP-Link 2357:0120) am USB gefunden."))
	}

	ifaces := i18n.T(lang, "none", "keine")
	if len(d.KernelIfaces) > 0 {
		ifaces = strings.Join(d.KernelIfaces, ", ")
	}
	nm := i18n.T(lang, "NetworkManager not reachable", "NetworkManager nicht erreichbar")
	if d.NMReachable {
		nm = i18n.T(lang, "no Wi-Fi device listed", "kein WLAN-Gerät gemeldet")
		if d.NMWifi {
			nm = i18n.T(lang, "Wi-Fi device listed", "WLAN-Gerät gemeldet")
		}
	}
	lines = append(lines, fmt.Sprintf(
		i18n.T(lang, "Kernel interface: %s - NetworkManager: %s", "Kernel-Schnittstelle: %s - NetworkManager: %s"),
		ifaces, nm))

	var radio []string
	if d.SoftBlocked || d.HardBlocked {
		state := i18n.T(lang, "rfkill: blocked", "rfkill: gesperrt")
		if d.HardBlocked {
			state = i18n.T(lang, "rfkill: hard-blocked", "rfkill: hart gesperrt")
		}
		radio = append(radio, state)
	} else if d.USBAdapter || len(d.KernelIfaces) > 0 {
		radio = append(radio, i18n.T(lang, "rfkill: not blocked", "rfkill: nicht gesperrt"))
	}
	if d.Radio != "" {
		state := d.Radio
		switch strings.ToLower(strings.TrimSpace(d.Radio)) {
		case "enabled":
			state = i18n.T(lang, "on", "an")
		case "disabled":
			state = i18n.T(lang, "off", "aus")
		}
		radio = append(radio, i18n.T(lang, "Wi-Fi radio: ", "WLAN-Funk: ")+state)
	}
	if len(radio) > 0 {
		lines = append(lines, strings.Join(radio, " - "))
	}

	if len(d.Actions) > 0 {
		labels := make([]string, 0, len(d.Actions))
		for _, action := range d.Actions {
			switch action {
			case "modprobe":
				labels = append(labels, i18n.T(lang, "driver loaded", "Treiber geladen"))
			case "rfkill unblock":
				labels = append(labels, i18n.T(lang, "rfkill unblocked", "rfkill entsperrt"))
			case "usb rebind":
				labels = append(labels, i18n.T(lang, "USB driver bound again", "USB-Treiber erneut gebunden"))
			case "start NetworkManager":
				labels = append(labels, i18n.T(lang, "NetworkManager started", "NetworkManager gestartet"))
			case "radio on":
				labels = append(labels, i18n.T(lang, "Wi-Fi radio switched on", "WLAN-Funk eingeschaltet"))
			default:
				labels = append(labels, action)
			}
		}
		lines = append(lines, i18n.T(lang, "Automatic help: ", "Automatische Hilfe: ")+strings.Join(labels, ", "))
	}
	if logText := strings.TrimSpace(d.KernelLog); logText != "" {
		lines = append(lines, i18n.T(lang, "Kernel log: ", "Kernel-Log: ")+logText)
	}
	return lines
}
