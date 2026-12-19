package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/i18n"
	"oldpc2cloud/internal/network"
	"oldpc2cloud/internal/onboarding"
)

func safeSize(w, h int) (int, int) {
	if w <= 0 {
		w = 100
	}
	if h <= 0 {
		h = 30
	}
	if w < 40 {
		w = 40
	}
	if h < 10 {
		h = 10
	}
	return w, h
}

func (m *OnboardingModel) stepTitle(lang string) string {
	switch m.step {
	case onboarding.StepWelcome:
		return i18n.T(lang, "Welcome", "Willkommen")
	case onboarding.StepLanguage:
		return i18n.T(lang, "Language", "Sprache")
	case onboarding.StepKeyboard:
		return i18n.T(lang, "Keyboard layout", "Tastaturlayout")
	case onboarding.StepNetwork:
		return i18n.T(lang, "Network setup", "Netzwerk einrichten")
	case onboarding.StepServer:
		return i18n.T(lang, "Server configuration", "Server konfigurieren")
	case onboarding.StepAdmin:
		return i18n.T(lang, "Administrator account", "Administratorkonto")
	case onboarding.StepComplete:
		return i18n.T(lang, "Ready to go", "Fast geschafft")
	}
	return ""
}

// View renders the onboarding wizard at the given terminal size.
func (m *OnboardingModel) View(w, h int) string {
	w, h = safeSize(w, h)
	if w != m.width || h != m.height {
		m.width, m.height = w, h
		m.resizeInputs()
	}
	lang := m.lang()
	s := m.styles
	left := s.pill("OLDPC2CLOUD")
	right := s.muted().Render(fmt.Sprintf("%s  %d / %d", i18n.T(lang, "FIRST-TIME SETUP", "ERSTEINRICHTUNG"), m.step+1, onboarding.StepCount))
	header := s.topBar(left, right, w)
	footer := s.screenLine(" "+m.footerHints(lang), w)

	bodyH := h - 4
	if bodyH < 3 {
		bodyH = 3
	}
	var body string
	if m.overlay == overlayTimezone {
		body = m.viewTimezoneOverlay(w, bodyH, lang)
	} else {
		// Use the width of the screen. The card is wide and compact and sits
		// centered on the screen, so it does not look like a narrow portrait
		// column on a widescreen console.
		cardW := w - 4
		if cardW > 110 {
			cardW = 110
		}
		if cardW < 10 {
			cardW = w
		}
		cardH := bodyH
		if cardH > 27 {
			cardH = 27
		}
		innerW := cardW - 2
		innerH := cardH - 2
		content := m.bodyForStep(innerW, innerH, lang)
		card := s.panel(m.stepTitle(lang), content, cardW, cardH)
		cardLines := strings.Split(centerBlock(card, w, s), "\n")
		top := (bodyH - cardH) / 2
		if top < 0 {
			top = 0
		}
		full := make([]string, 0, bodyH)
		for i := 0; i < top; i++ {
			full = append(full, s.screenLine("", w))
		}
		full = append(full, cardLines...)
		for len(full) < bodyH {
			full = append(full, s.screenLine("", w))
		}
		body = strings.Join(full[:bodyH], "\n")
	}

	lines := []string{header, s.bgSpace(w)}
	lines = append(lines, strings.Split(body, "\n")...)
	lines = append(lines, s.bgSpace(w), footer)
	lines = overlayPointer(lines, m.mouse, w, h)
	return strings.Join(lines, "\n")
}

func (m *OnboardingModel) bodyForStep(innerW, innerH int, lang string) string {
	switch m.step {
	case onboarding.StepWelcome:
		return m.welcomeBody(innerW, innerH, lang)
	case onboarding.StepLanguage:
		return m.languageBody(innerW, innerH, lang)
	case onboarding.StepKeyboard:
		return m.keyboardBody(innerW, innerH, lang)
	case onboarding.StepNetwork:
		return m.networkBody(innerW, innerH, lang)
	case onboarding.StepServer:
		return m.serverBody(innerW, innerH, lang)
	case onboarding.StepAdmin:
		return m.adminBody(innerW, innerH, lang)
	case onboarding.StepComplete:
		return m.completeBody(innerW, innerH, lang)
	}
	return ""
}

func (m *OnboardingModel) progressLine(lang string) string {
	s := m.styles
	var b strings.Builder
	b.WriteString("  ")
	for i := 0; i < onboarding.StepCount; i++ {
		if i > 0 {
			b.WriteString(" ")
		}
		if i <= m.step {
			b.WriteString(s.accentBold().Render("██"))
		} else {
			b.WriteString(s.muted().Render("░░"))
		}
	}
	b.WriteString(s.muted().Render(fmt.Sprintf("   %s %d / %d", i18n.T(lang, "Step", "Schritt"), m.step+1, onboarding.StepCount)))
	return b.String()
}

func (m *OnboardingModel) errorLines(text string, width int) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	wrapped := wrapText(text, width-4)
	out := make([]string, 0, len(wrapped))
	for _, l := range wrapped {
		out = append(out, m.styles.danger().Render("  ! "+l))
	}
	return out
}

func (m *OnboardingModel) mutedLines(text string, width int) []string {
	wrapped := wrapText(text, width-4)
	out := make([]string, 0, len(wrapped))
	for _, l := range wrapped {
		out = append(out, m.styles.muted().Render("  "+l))
	}
	return out
}

func (m *OnboardingModel) boldLines(text string, width int) []string {
	wrapped := wrapText(text, width-4)
	out := make([]string, 0, len(wrapped))
	for _, l := range wrapped {
		out = append(out, m.styles.bold().Render("  "+l))
	}
	return out
}

func (m *OnboardingModel) welcomeBody(innerW, innerH int, lang string) string {
	s := m.styles
	var logo []string
	if m.cfg.Boot.ShowLogo {
		if art := logoArt(innerW - 6); art != nil {
			for _, row := range art {
				logo = append(logo, centerANSI(s.accentBold().Render(row), innerW))
			}
		}
	}
	if len(logo) == 0 {
		logo = []string{centerANSI(s.accentBold().Render("O L D P C 2 C L O U D"), innerW)}
	}
	tagline := i18n.T(lang, "YOUR HOME SERVER. SIMPLIFIED.", "DEIN HEIMSERVER. GANZ EINFACH.")
	paragraph := i18n.T(lang,
		"Welcome! This wizard turns this PC into an easy-to-manage home server. Every step happens right here - no Linux commands, no login screen, no desktop clutter.",
		"Willkommen! Dieser Assistent macht diesen PC zu einem einfach zu verwaltenden Heimserver. Alle Schritte laufen direkt hier ab - keine Linux-Befehle, kein Anmeldebildschirm, keine Desktop-Ablenkung.")
	wrapW := innerW - 8
	if wrapW < 20 {
		wrapW = 20
	}
	para := wrapText(paragraph, wrapW)
	// Reserve space for the button, tagline, blanks and logo.
	maxPara := innerH - (1 + len(logo) + 1 + 1 + 1 + 1)
	if maxPara < 0 {
		maxPara = 0
	}
	if len(para) > maxPara {
		para = para[:maxPara]
	}
	lines := []string{""}
	lines = append(lines, logo...)
	lines = append(lines, centerANSI(s.muted().Render(strings.ToUpper(tagline)), innerW), "")
	for _, pl := range para {
		lines = append(lines, centerANSI(s.text().Render(pl), innerW))
	}
	features := []string{
		i18n.T(lang, "Network  -  wired or wireless, verified automatically", "Netzwerk  -  kabelgebunden oder kabellos, automatisch geprüft"),
		i18n.T(lang, "Settings  -  every option saved and applied for real", "Einstellungen  -  jede Option wird wirklich gespeichert und angewendet"),
		i18n.T(lang, "Modules  -  prepared for a future app store", "Module  -  vorbereitet für einen künftigen App Store"),
	}
	buttonLabel := i18n.T(lang, "Start setup", "Einrichtung starten")
	button := centerANSI(s.selected("  "+buttonLabel+"  "), innerW)
	// Add feature lines only when there is room left.
	if len(lines)+1+len(features)+2 <= innerH {
		lines = append(lines, "")
		for _, f := range features {
			lines = append(lines, centerANSI(s.accent().Render("· ")+s.muted().Render(f), innerW))
		}
	}
	lines = append(lines, "", button)
	if len(lines) > innerH {
		lines = lines[:innerH]
	}
	return strings.Join(lines, "\n")
}

func (m *OnboardingModel) languageBody(innerW, innerH int, lang string) string {
	s := m.styles
	lines := []string{
		m.progressLine(lang),
		"",
		s.bold().Render("  " + i18n.T(lang, "Choose the language of OldPC2Cloud.", "Wähle die Sprache für OldPC2Cloud.")),
		"",
	}
	labels := map[string]string{
		config.LanguageEnglish: "English (en-US)",
		config.LanguageGerman:  "Deutsch (de-DE)",
	}
	for i, code := range config.Languages {
		lines = append(lines, s.option(labels[code], i == m.langIdx, true, innerW))
	}
	lines = append(lines, "",
		s.muted().Render("  "+i18n.T(lang, "You can change this later in Settings.", "Du kannst das später in den Einstellungen ändern.")),
	)
	if m.stepErr != "" {
		lines = append(lines, m.errorLines(m.stepErr, innerW)...)
	}
	return strings.Join(lines, "\n")
}

func keyboardLabel(code, lang string) string {
	de := i18n.IsGerman(lang)
	switch code {
	case "us":
		return i18n.T(lang, "English (US QWERTY)", "Englisch (US QWERTY)")
	case "de":
		return i18n.T(lang, "German (QWERTZ)", "Deutsch (QWERTZ)")
	case "gb":
		return i18n.T(lang, "English (UK)", "Englisch (UK)")
	case "fr":
		if de {
			return "Französisch (AZERTY)"
		}
		return "French (AZERTY)"
	case "es":
		if de {
			return "Spanisch"
		}
		return "Spanish"
	case "it":
		if de {
			return "Italienisch"
		}
		return "Italian"
	case "pt":
		if de {
			return "Portugiesisch"
		}
		return "Portuguese"
	case "nl":
		if de {
			return "Niederländisch"
		}
		return "Dutch"
	case "dk":
		if de {
			return "Dänisch"
		}
		return "Danish"
	case "no":
		if de {
			return "Norwegisch"
		}
		return "Norwegian"
	case "se":
		if de {
			return "Schwedisch"
		}
		return "Swedish"
	case "pl":
		if de {
			return "Polnisch"
		}
		return "Polish"
	case "cz":
		if de {
			return "Tschechisch"
		}
		return "Czech"
	case "tr":
		if de {
			return "Türkisch"
		}
		return "Turkish"
	case "ru":
		if de {
			return "Russisch"
		}
		return "Russian"
	}
	return code
}

func (m *OnboardingModel) keyboardBody(innerW, innerH int, lang string) string {
	s := m.styles
	lines := []string{
		m.progressLine(lang),
		"",
		s.bold().Render("  " + i18n.T(lang, "Choose the keyboard layout for this computer.", "Wähle das Tastaturlayout für diesen Computer.")),
		"",
	}
	reserve := 0
	if m.stepErr != "" {
		reserve = len(m.errorLines(m.stepErr, innerW)) + 1
	}
	visible := innerH - len(lines) - reserve
	if visible < 1 {
		visible = 1
	}
	start := windowStart(len(config.KeyboardLayouts), visible, m.kbIdx)
	for i := start; i < len(config.KeyboardLayouts) && i < start+visible; i++ {
		l := config.KeyboardLayouts[i]
		lines = append(lines, s.option(keyboardLabel(l.Code, lang)+"  ["+l.Code+"]", i == m.kbIdx, true, innerW))
	}
	if m.stepErr != "" {
		lines = append(lines, "")
		lines = append(lines, m.errorLines(m.stepErr, innerW)...)
	}
	return strings.Join(lines, "\n")
}

func networkModeLabel(mode, lang string) string {
	switch mode {
	case "ethernet-dhcp":
		return i18n.T(lang, "Ethernet (DHCP)", "Ethernet (DHCP)")
	case "ethernet-static":
		return i18n.T(lang, "Ethernet (manual IPv4)", "Ethernet (manuelle IPv4)")
	case "wifi":
		return i18n.T(lang, "Wi-Fi", "WLAN")
	case "skipped":
		return i18n.T(lang, "Skipped - configure later", "Übersprungen - später einrichten")
	default:
		return i18n.T(lang, "Not configured yet", "Noch nicht eingerichtet")
	}
}

func (m *OnboardingModel) networkBody(innerW, innerH int, lang string) string {
	s := m.styles
	lines := []string{m.progressLine(lang), ""}
	if m.netBusy {
		spinner := spinnerFrame(m.frame)
		if !m.cfg.Interface.Animations {
			spinner = "|"
		}
		lines = append(lines, s.accentBold().Render("  "+spinner+" "+m.netBusyMsg))
		lines = append(lines, "", s.muted().Render("  "+i18n.T(lang, "This can take a few seconds. OldPC2Cloud verifies real internet connectivity before continuing.", "Das kann einige Sekunden dauern. OldPC2Cloud prüft zuerst eine echte Internetverbindung.")))
		return strings.Join(lines, "\n")
	}

	switch m.netStage {
	case netChoose:
		lines = append(lines, m.boldLines(i18n.T(lang, "How should this server connect to the network?", "Wie soll sich dieser Server mit dem Netzwerk verbinden?"), innerW)...)
		lines = append(lines, "")
		if m.netLoading {
			spinner := spinnerFrame(m.frame)
			if !m.cfg.Interface.Animations {
				spinner = "|"
			}
			lines = append(lines, s.accentBold().Render("  "+spinner+" "+i18n.T(lang, "Detecting network adapters...", "Netzwerkadapter werden erkannt...")))
		} else {
			ethLabel := i18n.T(lang, "Ethernet", "Ethernet")
			if len(m.ethIfaces) > 0 {
				names := make([]string, 0, len(m.ethIfaces))
				for _, i := range m.ethIfaces {
					names = append(names, i.Device)
				}
				ethLabel += "  (" + strings.Join(names, ", ") + ")"
			} else {
				ethLabel += "  (" + i18n.T(lang, "not detected", "nicht erkannt") + ")"
			}
			wifiLabel := i18n.T(lang, "Wi-Fi", "WLAN")
			if len(m.wifiIfaces) > 0 {
				names := make([]string, 0, len(m.wifiIfaces))
				for _, i := range m.wifiIfaces {
					names = append(names, i.Device)
				}
				wifiLabel += "  (" + strings.Join(names, ", ") + ")"
			} else {
				wifiLabel += "  (" + i18n.T(lang, "not detected", "nicht erkannt") + ")"
			}
			skipLabel := i18n.T(lang, "Skip for now", "Vorerst überspringen")
			enabledEth := len(m.ethIfaces) > 0
			enabledWifi := len(m.wifiIfaces) > 0
			lines = append(lines,
				s.option(ethLabel, m.netFocus == 0, enabledEth, innerW),
				s.option(wifiLabel, m.netFocus == 1, enabledWifi, innerW),
				s.option(skipLabel, m.netFocus == 2, true, innerW),
				"",
			)
			if m.netErr != "" {
				lines = append(lines, m.errorLines(m.netErr, innerW)...)
				lines = append(lines, "")
			}
			if len(m.wifiIfaces) == 0 && m.wifiDiag != nil {
				if diag := wifiDiagnosisLines(m.wifiDiag, lang); len(diag) > 0 {
					lines = append(lines, s.accentBold().Render("  "+i18n.T(lang, "Wi-Fi diagnosis", "WLAN-Diagnose")))
					for _, dl := range diag {
						lines = append(lines, m.mutedLines(dl, innerW)...)
					}
					lines = append(lines, "")
				}
			}
			lines = append(lines, m.mutedLines(i18n.T(lang, "OldPC2Cloud checks real connectivity after applying a connection. You can configure networking later in the Network app.", "OldPC2Cloud prüft nach dem Anwenden einer Verbindung die echte Konnektivität. Du kannst das Netzwerk später in der Netzwerk-App einrichten."), innerW)...)
		}

	case netEthSelect:
		lines = append(lines, m.boldLines(i18n.T(lang, "Select the Ethernet interface.", "Wähle die Ethernet-Schnittstelle."), innerW)...)
		lines = append(lines, "")
		for i, iface := range m.ethIfaces {
			lines = append(lines, s.option(ifaceLabel(iface), i == m.netFocus, true, innerW))
		}
		if m.netErr != "" {
			lines = append(lines, "")
			lines = append(lines, m.errorLines(m.netErr, innerW)...)
		}

	case netEthMode:
		lines = append(lines, m.boldLines(fmt.Sprintf(i18n.T(lang, "How should %s get its IPv4 address?", "Wie soll %s seine IPv4-Adresse erhalten?"), m.ethIface), innerW)...)
		lines = append(lines, "")
		lines = append(lines, s.muted().Render("  "+i18n.T(lang, "Interface: ", "Schnittstelle: ")+ifaceLabelByDevice(m.ethIfaces, m.ethIface)))
		lines = append(lines, "")
		lines = append(lines,
			s.option(i18n.T(lang, "Automatic (DHCP)", "Automatisch (DHCP)"), m.ethMode == 0, true, innerW),
			s.option(i18n.T(lang, "Manual IPv4 configuration", "Manuelle IPv4-Konfiguration"), m.ethMode == 1, true, innerW),
			"",
		)
		if m.netErr != "" {
			lines = append(lines, m.errorLines(m.netErr, innerW)...)
			lines = append(lines, "")
		}
		lines = append(lines, m.mutedLines(i18n.T(lang, "DHCP is the right choice for most home networks. Pick manual IPv4 when your router expects a fixed address.", "DHCP ist für die meisten Heimnetzwerke richtig. Wähle manuelle IPv4, wenn dein Router eine feste Adresse erwartet."), innerW)...)

	case netEthForm:
		lines = append(lines, m.boldLines(fmt.Sprintf(i18n.T(lang, "Manual IPv4 configuration for %s", "Manuelle IPv4-Konfiguration für %s"), m.ethIface), innerW)...)
		lines = append(lines, "")
		lw := 18
		lines = append(lines,
			m.formInputRow(i18n.T(lang, "Address (CIDR)", "Adresse (CIDR)"), &m.ethAddr, m.ethFocus == 0, lw),
			m.formInputRow(i18n.T(lang, "Gateway", "Gateway"), &m.ethGateway, m.ethFocus == 1, lw),
			m.formInputRow(i18n.T(lang, "DNS servers", "DNS-Server"), &m.ethDNS, m.ethFocus == 2, lw),
		)
		lines = append(lines, "")
		lines = append(lines, m.mutedLines(i18n.T(lang, "Example address: 192.168.1.50/24. Separate multiple DNS servers with commas.", "Beispieladresse: 192.168.1.50/24. Trenne mehrere DNS-Server mit Kommas."), innerW)...)
		if m.netErr != "" {
			lines = append(lines, "")
			lines = append(lines, m.errorLines(m.netErr, innerW)...)
		}

	case netWifiSelect:
		lines = append(lines, m.boldLines(i18n.T(lang, "Select the Wi-Fi interface.", "Wähle die WLAN-Schnittstelle."), innerW)...)
		lines = append(lines, "")
		for i, iface := range m.wifiIfaces {
			lines = append(lines, s.option(ifaceLabel(iface), i == m.netFocus, true, innerW))
		}
		if m.netErr != "" {
			lines = append(lines, "")
			lines = append(lines, m.errorLines(m.netErr, innerW)...)
		}

	case netWifiList:
		if m.wifiScan {
			spinner := spinnerFrame(m.frame)
			if !m.cfg.Interface.Animations {
				spinner = "|"
			}
			lines = append(lines, s.accentBold().Render("  "+spinner+" "+i18n.T(lang, "Scanning for Wi-Fi networks on ", "Suche nach WLAN-Netzwerken auf ")+m.wifiDevice+"..."))
			lines = append(lines, "", s.muted().Render("  "+i18n.T(lang, "This can take up to 20 seconds.", "Das kann bis zu 20 Sekunden dauern.")))
			return strings.Join(lines, "\n")
		}
		title := fmt.Sprintf(i18n.T(lang, "Select a Wi-Fi network on %s", "Wähle ein WLAN-Netzwerk auf %s"), m.wifiDevice)
		if len(m.wifiNets) > 0 {
			title += fmt.Sprintf("  (%d)", len(m.wifiNets))
		}
		lines = append(lines, m.boldLines(title, innerW)...)
		if m.netErr != "" {
			lines = append(lines, m.errorLines(m.netErr, innerW)...)
		}
		lines = append(lines, "")
		entries := make([]string, 0, len(m.wifiNets)+1)
		enabled := make([]bool, 0, len(m.wifiNets)+1)
		for _, n := range m.wifiNets {
			label := fmt.Sprintf("%s  %3d%%  %s", n.SSID, n.Signal, wifiSecurityLabel(n, lang))
			entries = append(entries, label)
			enabled = append(enabled, n.Supported())
		}
		entries = append(entries, i18n.T(lang, "Scan again", "Erneut suchen"))
		enabled = append(enabled, true)
		if m.wifiSel >= len(entries) {
			m.wifiSel = len(entries) - 1
		}
		if len(m.wifiNets) == 0 && m.netErr == "" {
			lines = append(lines, s.muted().Render("  "+i18n.T(lang, "No Wi-Fi networks were found nearby.", "Keine WLAN-Netzwerke in der Nähe gefunden.")))
		}
		visible := innerH - len(lines)
		if visible < 1 {
			visible = 1
		}
		if visible > len(entries) {
			visible = len(entries)
		}
		start := windowStart(len(entries), visible-1, m.wifiSel)
		if start > 0 {
			lines = append(lines, s.scrollHint(start, 0, lang)...)
		}
		for i := start; i < len(entries) && i < start+visible; i++ {
			row := entries[i]
			if i == m.wifiSel {
				if m.cfg.Interface.Animations {
					row = s.pulseGlyph("›", m.frame) + " " + row
				}
			}
			lines = append(lines, s.option(row, i == m.wifiSel, enabled[i], innerW))
		}
		if below := len(entries) - (start + visible); below > 0 {
			lines = append(lines, s.scrollHint(0, below, lang)...)
		}

	case netWifiPassword:
		lines = append(lines, m.boldLines(fmt.Sprintf(i18n.T(lang, "Join \"%s\"", "\"%s\" beitreten"), m.wifiTarget.SSID), innerW)...)
		lines = append(lines, "")
		lines = append(lines, s.muted().Render("  "+i18n.T(lang, "Device: ", "Gerät: ")+m.wifiDevice+"   "+i18n.T(lang, "Security: ", "Sicherheit: ")+wifiSecurityLabel(m.wifiTarget, lang)))
		lines = append(lines, "")
		lines = append(lines, m.formInputRow(i18n.T(lang, "Password", "Passwort"), &m.wifiPass, true, 18))
		lines = append(lines, "")
		lines = append(lines, m.mutedLines(i18n.T(lang, "The password is hidden while typing. NetworkManager stores it in a root-only (0600) keyfile, never in settings.json.", "Das Passwort ist bei der Eingabe verborgen. NetworkManager speichert es in einer nur für root lesbaren (0600) Datei, nie in settings.json."), innerW)...)
		if m.netErr != "" {
			lines = append(lines, "")
			lines = append(lines, m.errorLines(m.netErr, innerW)...)
		}
	}
	return strings.Join(lines, "\n")
}

func ifaceLabel(iface network.Interface) string {
	label := iface.Device + "  -  " + iface.State
	if iface.Connection != "" && iface.Connection != "--" {
		label += "  -  " + iface.Connection
	}
	if len(iface.IPv4) > 0 {
		label += "  -  " + iface.IPv4[0]
	}
	return label
}

func ifaceLabelByDevice(ifaces []network.Interface, device string) string {
	for _, iface := range ifaces {
		if iface.Device == device {
			return ifaceLabel(iface)
		}
	}
	return device
}

func wifiSecurityLabel(n network.WifiNetwork, lang string) string {
	if !n.Secured() {
		return i18n.T(lang, "Open", "Offen")
	}
	if !n.Supported() {
		return n.Security + " (" + i18n.T(lang, "unsupported", "nicht unterstützt") + ")"
	}
	return n.Security
}

// formInputRow renders a marker, fixed-width label and a text input. The input
// is expected to be focused or blurred by the caller.
func (m *OnboardingModel) formInputRow(label string, input interface{ View() string }, focused bool, labelW int) string {
	s := m.styles
	marker := "  "
	labelStyled := s.muted().Render(fit(label, labelW-1))
	if focused {
		marker = s.accentBold().Render("> ")
		labelStyled = s.accentBold().Render(fit(label, labelW-1))
	}
	return marker + labelStyled + " " + input.View()
}

func (m *OnboardingModel) serverBody(innerW, innerH int, lang string) string {
	s := m.styles
	lines := []string{m.progressLine(lang), ""}
	lines = append(lines, m.boldLines(i18n.T(lang, "Give this server its identity and choose basic preferences.", "Gib diesem Server seine Identität und wähle grundlegende Einstellungen."), innerW)...)
	lines = append(lines, "")
	lw := 22
	onOff := func(v bool) string {
		if v {
			return i18n.T(lang, "On", "An")
		}
		return i18n.T(lang, "Off", "Aus")
	}
	// Hostname
	marker := "  "
	labelStyled := s.muted().Render(fit(i18n.T(lang, "Hostname", "Hostname"), lw-1))
	hostValue := s.text().Render(m.hostInput.Value())
	if m.serverFocus == 0 {
		marker = s.accentBold().Render("> ")
		labelStyled = s.accentBold().Render(fit(i18n.T(lang, "Hostname", "Hostname"), lw-1))
		hostValue = m.hostInput.View()
	}
	lines = append(lines, marker+labelStyled+" "+hostValue)
	// Timezone
	marker = "  "
	labelStyled = s.muted().Render(fit(i18n.T(lang, "Timezone", "Zeitzone"), lw-1))
	tzValue := s.text().Render(m.state.Timezone)
	if m.serverFocus == 1 {
		marker = s.accentBold().Render("> ")
		labelStyled = s.accentBold().Render(fit(i18n.T(lang, "Timezone", "Zeitzone"), lw-1))
		tzValue = s.accent().Render(m.state.Timezone) + s.muted().Render("  [Enter]")
	}
	lines = append(lines, marker+labelStyled+" "+tzValue)
	// Preferences
	for _, row := range []struct {
		idx   int
		label string
		value string
	}{
		{2, i18n.T(lang, "Start on boot", "Beim Start ausführen"), onOff(m.state.StartOnBoot)},
		{3, i18n.T(lang, "Enable SSH access", "SSH-Zugang aktivieren"), onOff(m.state.SSHEnabled)},
	} {
		marker = "  "
		labelStyled = s.muted().Render(fit(row.label, lw-1))
		valStyled := s.text().Render(row.value)
		if m.serverFocus == row.idx {
			marker = s.accentBold().Render("> ")
			labelStyled = s.accentBold().Render(fit(row.label, lw-1))
			valStyled = s.accent().Bold(true).Render(row.value)
		}
		lines = append(lines, marker+labelStyled+" "+valStyled)
	}
	lines = append(lines, s.option(i18n.T(lang, "Continue to administrator account", "Weiter zum Administratorkonto"), m.serverFocus == 4, true, innerW))
	lines = append(lines, "")
	if m.serverFocus == 3 {
		lines = append(lines, m.mutedLines(i18n.T(lang, "SSH lets the administrator log in remotely with the account you create next. Root login stays disabled.", "SSH erlaubt dem Administrator die Anmeldung aus der Ferne mit dem Konto, das du als Nächstes anlegst. Die root-Anmeldung bleibt deaktiviert."), innerW)...)
	} else if m.serverFocus == 2 {
		lines = append(lines, m.mutedLines(i18n.T(lang, "When enabled, this interface starts automatically after every boot.", "Wenn aktiviert, startet diese Oberfläche nach jedem Hochfahren automatisch."), innerW)...)
	} else {
		lines = append(lines, m.mutedLines(i18n.T(lang, "The hostname identifies the server on your local network.", "Der Hostname identifiziert den Server in deinem lokalen Netzwerk."), innerW)...)
	}
	if m.stepErr != "" {
		lines = append(lines, "")
		lines = append(lines, m.errorLines(m.stepErr, innerW)...)
	}
	return strings.Join(lines, "\n")
}

func (m *OnboardingModel) adminBody(innerW, innerH int, lang string) string {
	lines := []string{m.progressLine(lang), ""}
	lines = append(lines, m.boldLines(i18n.T(lang, "Create the administrator account for this server.", "Lege das Administratorkonto für diesen Server an."), innerW)...)
	lines = append(lines, "")
	lw := 21
	lines = append(lines,
		m.formInputRow(i18n.T(lang, "Username", "Benutzername"), &m.adminUser, m.adminFocus == 0, lw),
		m.formInputRow(i18n.T(lang, "Password", "Passwort"), &m.adminPass, m.adminFocus == 1, lw),
		m.formInputRow(i18n.T(lang, "Repeat password", "Passwort wiederholen"), &m.adminConfirm, m.adminFocus == 2, lw),
	)
	lines = append(lines, "")
	lines = append(lines, m.mutedLines(i18n.T(lang, "At least 8 characters with a letter and a digit. Input is hidden.", "Mindestens 8 Zeichen mit einem Buchstaben und einer Ziffer. Die Eingabe ist verborgen."), innerW)...)
	if m.adminNote != "" {
		lines = append(lines, m.mutedLines(m.adminNote, innerW)...)
	}
	if m.adminErr != "" {
		lines = append(lines, "")
		lines = append(lines, m.errorLines(m.adminErr, innerW)...)
	}
	if m.stepErr != "" {
		lines = append(lines, "")
		lines = append(lines, m.errorLines(m.stepErr, innerW)...)
	}
	return strings.Join(lines, "\n")
}

func (m *OnboardingModel) completeLines(innerW int, lang string) []string {
	s := m.styles
	lines := []string{m.progressLine(lang), ""}
	lines = append(lines, m.boldLines(i18n.T(lang, "Review your settings, then finish setup.", "Prüfe deine Einstellungen und schließe die Einrichtung ab."), innerW)...)
	lines = append(lines, "")
	onOff := func(v bool) string {
		if v {
			return i18n.T(lang, "On", "An")
		}
		return i18n.T(lang, "Off", "Aus")
	}
	kbd, _ := config.KeyboardLayoutByCode(m.state.KeyboardLayout)
	rows := [][2]string{
		{i18n.T(lang, "Language", "Sprache"), m.state.Language},
		{i18n.T(lang, "Keyboard", "Tastatur"), keyboardLabel(kbd.Code, lang)},
		{i18n.T(lang, "Network", "Netzwerk"), networkModeLabel(m.state.NetworkMode, lang)},
		{i18n.T(lang, "Hostname", "Hostname"), m.state.Hostname},
		{i18n.T(lang, "Timezone", "Zeitzone"), m.state.Timezone},
		{i18n.T(lang, "Start on boot", "Beim Start"), onOff(m.state.StartOnBoot)},
		{i18n.T(lang, "SSH access", "SSH-Zugang"), onOff(m.state.SSHEnabled)},
		{i18n.T(lang, "Administrator", "Administrator"), m.state.AdminUsername},
	}
	for _, row := range rows {
		lines = append(lines, s.muted().Render("  "+fit(row[0], 15))+" "+s.text().Render(row[1]))
	}
	lines = append(lines, "")
	if m.completing {
		spinner := spinnerFrame(m.frame)
		if !m.cfg.Interface.Animations {
			spinner = "|"
		}
		lines = append(lines, s.accentBold().Render("  "+spinner+" "+i18n.T(lang, "Saving settings and applying system configuration...", "Einstellungen werden gespeichert und Systemkonfiguration wird angewendet...")))
		return lines
	}
	if m.completeErr != "" {
		lines = append(lines, m.errorLines(i18n.T(lang, "Setup could not be completed yet: ", "Die Einrichtung konnte noch nicht abgeschlossen werden: ")+m.completeErr, innerW)...)
		lines = append(lines, "")
		for _, l := range wrapText(i18n.T(lang, "Press Enter to retry, or Esc to go back and adjust your entries.", "Drücke Eingabe für einen neuen Versuch oder Esc, um zurückzugehen und deine Eingaben anzupassen."), innerW-6) {
			lines = append(lines, s.muted().Render("  "+l))
		}
	} else {
		button := centerANSI(s.selected("  "+i18n.T(lang, "Finish setup", "Einrichtung abschließen")+"  "), innerW)
		lines = append(lines, button)
		for _, l := range wrapText(i18n.T(lang, "OldPC2Cloud saves the configuration, applies it to the system, creates the administrator, and opens the dashboard.", "OldPC2Cloud speichert die Konfiguration, wendet sie auf das System an, legt den Administrator an und öffnet das Dashboard."), innerW-6) {
			lines = append(lines, s.muted().Render("  "+l))
		}
	}
	return lines
}

func (m *OnboardingModel) completeBody(innerW, innerH int, lang string) string {
	lines := m.completeLines(innerW, lang)
	maxScroll := len(lines) - innerH
	if maxScroll < 0 {
		maxScroll = 0
	}
	if m.completeScroll < 0 {
		m.completeScroll = 0
	}
	if m.completeScroll > maxScroll {
		m.completeScroll = maxScroll
	}
	if len(lines) > innerH && innerH > 0 {
		lines = lines[m.completeScroll : m.completeScroll+innerH]
	}
	return strings.Join(lines, "\n")
}

func (m *OnboardingModel) overlayListHeight() int {
	_, h := safeSize(m.width, m.height)
	bodyH := h - 4
	if bodyH < 3 {
		bodyH = 3
	}
	vis := bodyH - 4
	if vis < 3 {
		vis = 3
	}
	if vis > len(config.Timezones) {
		vis = len(config.Timezones)
	}
	return vis
}

func (m *OnboardingModel) viewTimezoneOverlay(w, bodyH int, lang string) string {
	s := m.styles
	vis := bodyH - 4
	if vis < 3 {
		vis = 3
	}
	if vis > len(config.Timezones) {
		vis = len(config.Timezones)
	}
	start := windowStart(len(config.Timezones), vis, m.tzPickIdx)
	// Keep the scroll offset stable in the model between key presses.
	if m.tzOffset >= 0 && m.tzPickIdx >= m.tzOffset && m.tzPickIdx < m.tzOffset+vis {
		start = m.tzOffset
	} else {
		m.tzOffset = start
	}
	var rows []string
	for i := start; i < len(config.Timezones) && i < start+vis; i++ {
		label := config.Timezones[i]
		if label == "UTC" {
			label = "UTC  (Coordinated Universal Time)"
		}
		rows = append(rows, s.option(label, i == m.tzPickIdx, true, 46))
	}
	title := fmt.Sprintf("%s  %d / %d", i18n.T(lang, "Select timezone", "Zeitzone wählen"), m.tzPickIdx+1, len(config.Timezones))
	return s.centeredPanel(title, strings.Join(rows, "\n"), w, bodyH, 50)
}

func (m *OnboardingModel) footerHints(lang string) string {
	s := m.styles
	updown := i18n.T(lang, "Select", "Auswählen")
	enter := i18n.T(lang, "Confirm", "Bestätigen")
	back := i18n.T(lang, "Back", "Zurück")
	if m.overlay == overlayTimezone {
		return s.keyHints("↑↓|"+updown, "Enter|"+enter, "Esc|"+i18n.T(lang, "Cancel", "Abbrechen"))
	}
	if m.netBusy || m.completing || m.netLoading || m.wifiScan {
		return s.muted().Render(i18n.T(lang, "Please wait - real system operations are in progress.", "Bitte warten - echte Systemvorgänge laufen."))
	}
	switch m.step {
	case onboarding.StepWelcome:
		return s.keyHints("Enter|" + i18n.T(lang, "Start setup", "Einrichtung starten"))
	case onboarding.StepLanguage, onboarding.StepKeyboard:
		return s.keyHints("↑↓|"+updown, "Enter|"+enter, "Esc|"+back)
	case onboarding.StepNetwork:
		switch m.netStage {
		case netEthForm:
			return s.keyHints("↑↓|"+i18n.T(lang, "Field", "Feld"), "Enter|"+i18n.T(lang, "Next / Apply", "Weiter / Anwenden"), "Esc|"+back)
		case netWifiPassword:
			return s.keyHints("Enter|"+i18n.T(lang, "Connect", "Verbinden"), "Esc|"+back)
		default:
			return s.keyHints("↑↓|"+updown, "Enter|"+enter, "Esc|"+back)
		}
	case onboarding.StepServer:
		field := i18n.T(lang, "Field", "Feld")
		change := i18n.T(lang, "Change / Continue", "Ändern / Weiter")
		return s.keyHints("↑↓|"+field, "Enter|"+change, "Esc|"+back)
	case onboarding.StepAdmin:
		nxt := i18n.T(lang, "Next / Continue", "Weiter")
		return s.keyHints("↑↓|"+i18n.T(lang, "Field", "Feld"), "Enter|"+nxt, "Esc|"+back)
	case onboarding.StepComplete:
		if m.completeErr != "" {
			return s.keyHints("↑↓|"+i18n.T(lang, "Scroll", "Scrollen"), "Enter|"+i18n.T(lang, "Retry", "Erneut versuchen"), "Esc|"+back)
		}
		if m.state.AdminCreated {
			return s.keyHints("Enter|" + i18n.T(lang, "Finish setup", "Einrichtung abschließen"))
		}
		return s.keyHints("Enter|"+i18n.T(lang, "Finish setup", "Einrichtung abschließen"), "Esc|"+back)
	}
	return ""
}

// windowStart returns a scrolling window start that keeps cursor visible.
func windowStart(total, view, cursor int) int {
	if view < 1 {
		view = 1
	}
	if view >= total {
		return 0
	}
	start := cursor - view/2
	if start < 0 {
		start = 0
	}
	if start > total-view {
		start = total - view
	}
	return start
}

func centerANSI(styled string, width int) string {
	w := ansi.StringWidth(styled)
	if w >= width {
		return styled
	}
	return strings.Repeat(" ", (width-w)/2) + styled
}

func centerBlock(block string, width int, s Styles) string {
	lines := strings.Split(block, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		w := ansi.StringWidth(line)
		left := 0
		if w < width {
			left = (width - w) / 2
		}
		out = append(out, s.screenLine(strings.Repeat(" ", left)+line, width))
	}
	return strings.Join(out, "\n")
}
