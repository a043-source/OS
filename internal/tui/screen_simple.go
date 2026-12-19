package tui

import (
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"oldpc2cloud/internal/i18n"
	"oldpc2cloud/internal/sysrun"
)

// ---------- formatting helpers ----------

func formatBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for v := n / unit; v >= unit && exp < 4; v /= unit {
		div *= unit
		exp++
	}
	units := []string{"KiB", "MiB", "GiB", "TiB", "PiB"}
	value := float64(n) / float64(div)
	if value >= 100 {
		return fmt.Sprintf("%.0f %s", value, units[exp])
	}
	return fmt.Sprintf("%.1f %s", value, units[exp])
}

func formatUptime(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	secs := int64(d.Seconds())
	days := secs / 86400
	secs %= 86400
	hours := secs / 3600
	secs %= 3600
	mins := secs / 60
	secs %= 60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh %02dm", days, hours, mins)
	case hours > 0:
		return fmt.Sprintf("%dh %02dm %02ds", hours, mins, secs)
	case mins > 0:
		return fmt.Sprintf("%dm %02ds", mins, secs)
	default:
		return fmt.Sprintf("%ds", secs)
	}
}

func shortError(err error, max int) string {
	if err == nil {
		return ""
	}
	s := strings.Join(strings.Fields(err.Error()), " ")
	return truncate(s, max)
}

func sliceForView(lines []string, height, offset int) []string {
	if height < 1 {
		height = 1
	}
	if offset < 0 {
		offset = 0
	}
	maxOffset := len(lines) - height
	if maxOffset < 0 {
		maxOffset = 0
	}
	if offset > maxOffset {
		offset = maxOffset
	}
	end := offset + height
	if end > len(lines) {
		end = len(lines)
	}
	out := make([]string, 0, height)
	out = append(out, lines[offset:end]...)
	return out
}

func pctColorHex(pct, warn, crit float64, s Styles) string {
	if pct >= crit {
		return s.T.Danger
	}
	if pct >= warn {
		return s.T.Warning
	}
	return s.T.Accent
}

// kvLines renders a label/value pair, wrapping long values onto continuation
// lines that line up under the value column.
func kvLines(label, value string, labelW, width int, s Styles) []string {
	if labelW < 1 {
		labelW = 1
	}
	avail := width - 2 - labelW - 1
	if avail < 8 {
		avail = 8
	}
	wrapped := wrapText(value, avail)
	if len(wrapped) == 0 {
		wrapped = []string{""}
	}
	var out []string
	for i, l := range wrapped {
		if i == 0 {
			out = append(out, "  "+s.muted().Render(fit(label, labelW))+" "+s.text().Render(l))
		} else {
			out = append(out, "  "+strings.Repeat(" ", labelW)+" "+s.text().Render(l))
		}
	}
	return out
}

// ---------- dashboard ----------

func (m *MainModel) networkStatusSummary(lang string) string {
	if m.ifacesErr != nil {
		if errors.Is(m.ifacesErr, sysrun.ErrDisabled) {
			return i18n.T(lang, "Unavailable in preview root", "In der Vorschau-Wurzel nicht verfügbar")
		}
		return i18n.T(lang, "Unavailable - ", "Nicht verfügbar - ") + shortError(m.ifacesErr, 90)
	}
	if len(m.ifaces) == 0 {
		if m.ifacesLoading {
			return i18n.T(lang, "Checking...", "Wird geprüft...")
		}
		return i18n.T(lang, "No Ethernet or Wi-Fi adapters detected", "Keine Ethernet- oder WLAN-Adapter erkannt")
	}
	var connected, names []string
	for _, iface := range m.ifaces {
		names = append(names, iface.Device)
		if iface.Connected() {
			if len(iface.IPv4) > 0 {
				connected = append(connected, fmt.Sprintf("%s (%s)", iface.Device, iface.IPv4[0]))
			} else {
				connected = append(connected, iface.Device+" ("+i18n.T(lang, "connected, no IPv4", "verbunden, keine IPv4")+")")
			}
		}
	}
	if len(connected) > 0 {
		return strings.Join(connected, "; ")
	}
	return i18n.T(lang, "Not connected", "Nicht verbunden") + " (" + strings.Join(names, ", ") + ")"
}

func (m *MainModel) renderDashboard(w, h int, preview bool, lang string) string {
	s := m.styles
	if m.snap == nil {
		lines := []string{""}
		if m.snapErr != nil {
			lines = append(lines, s.danger().Render("  "+i18n.T(lang, "System statistics are unavailable:", "Systemstatistiken sind nicht verfügbar:")))
			for _, l := range wrapText(m.snapErr.Error(), w-6) {
				lines = append(lines, s.danger().Render("  "+l))
			}
			lines = append(lines, "", s.muted().Render("  "+i18n.T(lang, "OldPC2Cloud keeps retrying automatically.", "OldPC2Cloud versucht es automatisch erneut.")))
		} else {
			spinner := spinnerFrame(-1)
			if m.cfg.Interface.Animations {
				spinner = spinnerFrame(m.frame)
			}
			lines = append(lines, s.accentBold().Render("  "+spinner+" "+i18n.T(lang, "Collecting real system statistics...", "Echte Systemstatistiken werden gesammelt...")))
		}
		return strings.Join(lines, "\n")
	}
	snap := m.snap
	var lines []string
	hostLine := "  " + s.bold().Render(snap.Hostname) + "  " + s.muted().Render(snap.OSName)
	lines = append(lines, hostLine, "")

	metric := func(label, value string, pct float64, colorHex string) {
		pctText := fmt.Sprintf("%4.0f%%", pct)
		maxValueW := w - 2 - 13 - 1 - 5 - 1
		if maxValueW < 4 {
			maxValueW = 4
		}
		value = truncate(value, maxValueW)
		gap := w - 2 - 13 - ansi.StringWidth(value) - ansi.StringWidth(pctText)
		if gap < 1 {
			gap = 1
		}
		lines = append(lines, "  "+s.muted().Render(fit(label, 13))+s.text().Render(value)+strings.Repeat(" ", gap)+s.bold().Render(pctText))
		barW := w - 4
		if barW < 8 {
			barW = 8
		}
		if barW > 40 {
			barW = 40
		}
		lines = append(lines, "  "+s.bar(pct, barW, colorHex))
	}

	coresLabel := i18n.T(lang, "cores", "Kerne")
	if snap.CPUCores == 1 {
		coresLabel = i18n.T(lang, "core", "Kern")
	}
	metric(i18n.T(lang, "CPU usage", "CPU-Auslastung"), fmt.Sprintf("%d %s", snap.CPUCores, coresLabel), snap.CPUPercent, pctColorHex(snap.CPUPercent, 85, 95, s))
	metric(i18n.T(lang, "Memory", "Arbeitsspeicher"), fmt.Sprintf("%s / %s", formatBytes(snap.Memory.UsedBytes), formatBytes(snap.Memory.TotalBytes)), snap.Memory.UsedPercent, pctColorHex(snap.Memory.UsedPercent, 85, 95, s))
	root := snap.RootFilesystem
	if root.TotalBytes > 0 {
		metric(i18n.T(lang, "Disk /", "Festplatte /"), fmt.Sprintf("%s / %s", formatBytes(root.UsedBytes), formatBytes(root.TotalBytes)), root.UsedPercent, pctColorHex(root.UsedPercent, float64(m.cfg.Storage.WarnThresholdPercent), float64(m.cfg.Storage.CriticalThresholdPercent), s))
	} else {
		lines = append(lines, "  "+s.muted().Render(fit(i18n.T(lang, "Disk /", "Festplatte /"), 13))+s.warning().Render(i18n.T(lang, "not available", "nicht verfügbar")))
		lines = append(lines, "")
	}

	divW := w - 4
	if divW > 40 {
		divW = 40
	}
	if divW < 8 {
		divW = 8
	}
	lines = append(lines, "", "  "+s.borderChar(strings.Repeat("─", divW)))
	lines = append(lines, kvLines(i18n.T(lang, "Network", "Netzwerk"), m.networkStatusSummary(lang), 13, w, s)...)
	if wifis := wifiIfacesFrom(m.ifaces); len(wifis) > 0 {
		// Show the real Wi-Fi adapters (for example the TP-Link USB stick)
		// right on the dashboard, not only inside the Network screen.
		frame := m.frame
		if !m.cfg.Interface.Animations || preview {
			frame = -1
		}
		for _, l := range s.interfaceLines(wifis, w-4, lang, frame) {
			lines = append(lines, "  "+l)
		}
	}
	lines = append(lines, kvLines(i18n.T(lang, "Uptime", "Laufzeit"), formatUptime(snap.Uptime), 13, w, s)...)

	moduleValue := i18n.T(lang, "None installed", "Keine installiert")
	if len(m.modules) > 0 {
		moduleValue = fmt.Sprintf(i18n.T(lang, "%d installed", "%d installiert"), len(m.modules))
	}
	if len(m.moduleIssues) > 0 {
		moduleValue += fmt.Sprintf(i18n.T(lang, ", %d invalid manifest(s)", ", %d ungültige Manifeste"), len(m.moduleIssues))
	}
	lines = append(lines, kvLines(i18n.T(lang, "Modules", "Module"), moduleValue, 13, w, s)...)
	lines = append(lines, kvLines(i18n.T(lang, "Load average", "Systemlast"), fmt.Sprintf("%.2f  %.2f  %.2f", snap.Load1, snap.Load5, snap.Load15), 13, w, s)...)
	lines = append(lines, "", s.muted().Render("  "+i18n.T(lang, "Updated ", "Aktualisiert ")+snap.CollectedAt.In(m.loc).Format("15:04:05")+fmt.Sprintf(i18n.T(lang, "  -  refreshes every %ds", "  -  Aktualisierung alle %ds"), m.cfg.Interface.RefreshIntervalSeconds)))

	offset := 0
	if !preview {
		offset = m.dashScroll
	}
	return strings.Join(sliceForView(lines, h, offset), "\n")
}

// ---------- app store ----------

func (m *MainModel) renderAppStore(w, h int, preview bool, lang string) string {
	s := m.styles
	badge := lipgloss.NewStyle().Foreground(color(s.T.Background)).Background(color(s.T.Warning)).Bold(true).Render(" " + i18n.T(lang, "COMING SOON", "BALD VERFÜGBAR") + " ")
	disabled := lipgloss.NewStyle().Foreground(color(s.T.Muted)).Background(color(s.T.Elevated)).Render("  " + i18n.T(lang, "Install modules - Coming Soon", "Module installieren - Bald verfügbar") + "  ")
	textW := w - 8
	if textW < 18 {
		textW = 18
	}

	lines := []string{
		"",
		centerANSI(s.accentBold().Render("App Store"), w),
		"",
		centerANSI(badge, w),
		"",
	}
	intro := i18n.T(lang,
		"The App Store is not available in this prototype. No apps are listed, and nothing can be installed yet.",
		"Der App Store ist in diesem Prototyp noch nicht verfügbar. Es werden keine Apps angezeigt und noch nichts installiert.")
	for _, l := range wrapText(intro, textW) {
		lines = append(lines, "    "+s.text().Render(l))
	}
	lines = append(lines, "", "    "+s.bold().Render(i18n.T(lang, "Planned for a future release:", "Geplant für eine spätere Version:")))
	bullets := []string{
		i18n.T(lang, "Module catalog loaded from a GitHub repository", "Modulkatalog aus einem GitHub-Repository"),
		i18n.T(lang, "Version, compatibility and dependency information", "Versions-, Kompatibilitäts- und Abhängigkeitsangaben"),
		i18n.T(lang, "Install, update and remove modules", "Module installieren, aktualisieren und entfernen"),
		i18n.T(lang, "Per-module configuration, service control and logs", "Konfiguration, Dienststeuerung und Protokolle pro Modul"),
	}
	for _, b := range bullets {
		wrapped := wrapText(b, textW-2)
		for i, l := range wrapped {
			if i == 0 {
				lines = append(lines, "    "+s.accent().Render("- ")+s.muted().Render(l))
			} else {
				lines = append(lines, "      "+s.muted().Render(l))
			}
		}
	}
	lines = append(lines, "")
	for _, l := range wrapText(i18n.T(lang, "Repository architecture is prepared. Target (not connected): ", "Repository-Architektur ist vorbereitet. Ziel (nicht verbunden): ")+m.cfg.Store.Repository, textW) {
		lines = append(lines, "    "+s.muted().Render(l))
	}
	lines = append(lines, "", centerANSI(disabled, w), "")
	if !preview && h > 0 {
		lines = sliceForView(lines, h, m.appScroll)
	} else if len(lines) > h && h > 0 {
		lines = lines[:h]
	}
	return strings.Join(lines, "\n")
}

// ---------- system information ----------

func (m *MainModel) renderSystemInfo(w, h int, preview bool, lang string) string {
	s := m.styles
	if m.snap == nil && m.snapErr != nil {
		return strings.Join([]string{"", s.danger().Render("  " + i18n.T(lang, "System information is unavailable: ", "Systeminformationen sind nicht verfügbar: ") + shortError(m.snapErr, w-8)), "", s.muted().Render("  " + i18n.T(lang, "OldPC2Cloud keeps retrying automatically.", "OldPC2Cloud versucht es automatisch erneut."))}, "\n")
	}
	snap := m.snap
	value := func(v string) string {
		if snap == nil {
			return i18n.T(lang, "Loading...", "Wird geladen...")
		}
		return v
	}
	labelW := 18
	lines := []string{""}
	add := func(label, val string) {
		if labelW > w-14 {
			labelW = w - 14
		}
		if labelW < 8 {
			labelW = 8
		}
		lines = append(lines, kvLines(label, val, labelW, w, s)...)
	}
	hostname := ""
	osName := ""
	kernel := ""
	arch := ""
	cpuModel := ""
	cores := ""
	mem := ""
	swap := ""
	uptime := ""
	bootTime := ""
	load := ""
	if snap != nil {
		hostname = snap.Hostname
		osName = snap.OSName
		kernel = snap.KernelVersion
		arch = snap.Architecture
		cpuModel = snap.CPUModel
		cores = fmt.Sprintf("%d", snap.CPUCores)
		mem = fmt.Sprintf("%s (%s %s)", formatBytes(snap.Memory.TotalBytes), formatBytes(snap.Memory.UsedBytes), i18n.T(lang, "used", "belegt"))
		if snap.Memory.SwapTotalBytes > 0 {
			swap = fmt.Sprintf("%s / %s", formatBytes(snap.Memory.SwapUsedBytes), formatBytes(snap.Memory.SwapTotalBytes))
		} else {
			swap = i18n.T(lang, "Not configured", "Nicht eingerichtet")
		}
		uptime = formatUptime(snap.Uptime)
		bootTime = snap.BootTime.In(m.loc).Format("2006-01-02 15:04:05 MST")
		load = fmt.Sprintf("%.2f  %.2f  %.2f", snap.Load1, snap.Load5, snap.Load15)
	}
	add(i18n.T(lang, "Hostname", "Hostname"), value(hostname))
	add(i18n.T(lang, "Operating system", "Betriebssystem"), value(osName))
	add(i18n.T(lang, "Kernel", "Kernel"), value(kernel))
	add(i18n.T(lang, "Architecture", "Architektur"), value(arch))
	lines = append(lines, "")
	add(i18n.T(lang, "CPU", "Prozessor"), value(cpuModel))
	add(i18n.T(lang, "CPU cores", "CPU-Kerne"), value(cores)+"   "+i18n.T(lang, "load", "Last")+": "+value(load))
	add(i18n.T(lang, "Memory", "Arbeitsspeicher"), value(mem))
	add(i18n.T(lang, "Swap", "Auslagerung"), value(swap))
	lines = append(lines, "")
	add(i18n.T(lang, "Uptime", "Laufzeit"), value(uptime))
	add(i18n.T(lang, "Boot time", "Startzeit"), value(bootTime))
	add(i18n.T(lang, "Timezone", "Zeitzone"), m.cfg.System.Timezone)
	add(i18n.T(lang, "Language", "Sprache"), m.cfg.System.Language)
	add(i18n.T(lang, "Theme", "Design"), m.cfg.Interface.Theme+"  ("+i18n.T(lang, "accent", "Akzent")+": "+m.cfg.Interface.Accent+")")
	add(i18n.T(lang, "Keyboard layout", "Tastaturlayout"), m.cfg.System.KeyboardLayout)
	lines = append(lines, "")
	add(i18n.T(lang, "Network", "Netzwerk"), m.networkStatusSummary(lang))
	add(i18n.T(lang, "Installed modules", "Installierte Module"), fmt.Sprintf("%d", len(m.modules)))
	add(i18n.T(lang, "OldPC2Cloud", "OldPC2Cloud"), "v"+m.env.Version)
	add(i18n.T(lang, "Settings file", "Einstellungsdatei"), "/etc/oldpc2cloud/settings.json")
	add(i18n.T(lang, "Config version", "Konfigurationsversion"), fmt.Sprintf("%d", m.cfg.ConfigVersion))

	offset := 0
	if !preview {
		offset = m.sysScroll
	}
	return strings.Join(sliceForView(lines, h, offset), "\n")
}

// ---------- storage ----------

type storageOverlay int

const (
	storeOverlayNone storageOverlay = iota
)

type storageScreenState struct {
	sel     int
	overlay storageOverlay
}

func (m *MainModel) initStorageState() {
	m.sto.overlay = storeOverlayNone
	m.sto.sel = 0
}

func (m *MainModel) updateStorageKey(msg tea.KeyMsg) tea.Cmd {
	if m.snap == nil {
		return nil
	}
	n := len(m.snap.Filesystems)
	if n == 0 {
		return nil
	}
	switch msg.String() {
	case "up", "k":
		if m.sto.sel > 0 {
			m.sto.sel--
		}
	case "down", "j":
		if m.sto.sel < n-1 {
			m.sto.sel++
		}
	case "pgup":
		m.sto.sel -= 5
		if m.sto.sel < 0 {
			m.sto.sel = 0
		}
	case "pgdown":
		m.sto.sel += 5
		if m.sto.sel >= n {
			m.sto.sel = n - 1
		}
	case "home":
		m.sto.sel = 0
	case "end":
		m.sto.sel = n - 1
	}
	return nil
}

func (m *MainModel) renderStorage(w, h int, preview bool, lang string) string {
	s := m.styles
	if m.snap == nil {
		if m.snapErr != nil {
			return strings.Join([]string{"", s.danger().Render("  " + i18n.T(lang, "Storage information is unavailable: ", "Speicherinformationen sind nicht verfügbar: ") + shortError(m.snapErr, w-8))}, "\n")
		}
		return strings.Join([]string{"", s.muted().Render("  " + i18n.T(lang, "Collecting storage statistics...", "Speicherstatistiken werden gesammelt..."))}, "\n")
	}
	filesystems := m.snap.Filesystems
	if len(filesystems) == 0 {
		return strings.Join([]string{"", s.warning().Render("  " + i18n.T(lang, "No mounted filesystems were found.", "Keine eingehängten Dateisysteme gefunden."))}, "\n")
	}
	sel := 0
	if !preview {
		sel = m.sto.sel
	}
	if sel < 0 {
		sel = 0
	}
	if sel >= len(filesystems) {
		sel = len(filesystems) - 1
	}
	warn := float64(m.cfg.Storage.WarnThresholdPercent)
	crit := float64(m.cfg.Storage.CriticalThresholdPercent)

	// Details block for the selected filesystem.
	fs := filesystems[sel]
	statusText := i18n.T(lang, "OK", "In Ordnung")
	statusColor := s.T.Success
	if fs.UsedPercent >= crit {
		statusText = i18n.T(lang, "Critical - free space soon exhausted", "Kritisch - wenig freier Speicher")
		statusColor = s.T.Danger
	} else if fs.UsedPercent >= warn {
		statusText = i18n.T(lang, "Warning - storage is filling up", "Warnung - Speicher wird voll")
		statusColor = s.T.Warning
	}
	flags := fs.Type
	if fs.ReadOnly {
		flags += ", " + i18n.T(lang, "read-only", "nur lesbar")
	}
	if fs.Virtual {
		flags += ", " + i18n.T(lang, "virtual", "virtuell")
	}
	detailW := w - 2
	var details []string
	details = append(details, kvLines(i18n.T(lang, "Mount", "Einhängepunkt"), fs.Mount+"  ("+flags+")", 10, w, s)...)
	details = append(details, kvLines(i18n.T(lang, "Device", "Gerät"), fs.Device, 10, w, s)...)
	usage := fmt.Sprintf("%s / %s  (%s %s)", formatBytes(fs.UsedBytes), formatBytes(fs.TotalBytes), formatBytes(fs.FreeBytes), i18n.T(lang, "free", "frei"))
	details = append(details, kvLines(i18n.T(lang, "Usage", "Belegung"), usage, 10, w, s)...)
	barW := detailW - 2
	if barW < 8 {
		barW = 8
	}
	if barW > 48 {
		barW = 48
	}
	details = append(details, "  "+s.bar(fs.UsedPercent, barW, pctColorHex(fs.UsedPercent, warn, crit, s)))
	details = append(details, "  "+s.muted().Render(fit(i18n.T(lang, "Status", "Status"), 10))+" "+lipgloss.NewStyle().Foreground(color(statusColor)).Bold(true).Render(statusText))

	header := "  " + s.muted().Render(fmt.Sprintf(i18n.T(lang, "Mounted: %d  -  warn %d%%, critical %d%%", "Eingehängt: %d  -  Warnung %d%%, kritisch %d%%"), len(filesystems), m.cfg.Storage.WarnThresholdPercent, m.cfg.Storage.CriticalThresholdPercent))
	listSpace := h - 1 - len(details) - 1
	if listSpace < 1 {
		listSpace = 1
	}
	if listSpace > len(filesystems) {
		listSpace = len(filesystems)
	}
	start := windowStart(len(filesystems), listSpace, sel)
	lines := []string{header}
	for i := start; i < len(filesystems) && i < start+listSpace; i++ {
		item := filesystems[i]
		mount := item.Mount
		if len(mount) > 16 {
			mount = truncate(mount, 15) + "~"
		}
		label := fmt.Sprintf("%-16s %4.0f%%  %s / %s", mount, item.UsedPercent, formatBytes(item.UsedBytes), formatBytes(item.TotalBytes))
		lines = append(lines, s.option(label, i == sel && !preview, true, w))
	}
	lines = append(lines, "")
	lines = append(lines, details...)
	if len(lines) > h {
		lines = lines[:h]
	}
	return strings.Join(lines, "\n")
}
