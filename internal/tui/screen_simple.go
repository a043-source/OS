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

// ---------- formatting helper ----------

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

// kvLines renders a label/value pair, wrapping long values onto continuation lines that line up
// under the value column.
func kvLines(label, value string, labelW, width int, s Styles) []string {
	return kvLinesStyled(label, value, labelW, width, s, s.text())
}

// kvLinesStyled is kvLines with a custom style for the value, so error values
// can be shown in red while the label stays muted.
func kvLinesStyled(label, value string, labelW, width int, s Styles, valueStyle lipgloss.Style) []string {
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
			out = append(out, "  "+s.muted().Render(fit(label, labelW))+" "+valueStyle.Render(l))
		} else {
			out = append(out, "  "+strings.Repeat(" ", labelW)+" "+valueStyle.Render(l))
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
			lines = append(lines, s.errorLines(i18n.T(lang, "System statistics are unavailable: ", "Systemstatistiken sind nicht verfügbar: ")+m.snapErr.Error(), w)...)
			lines = append(lines, "", s.muted().Render("  "+i18n.T(lang, "OldPC2Cloud keeps retrying automatically.", "OldPC2Cloud versucht es automatisch erneut.")))
		} else {
			anim := m.cfg.Interface.Animations
			spinner := spinnerText(m.frame, anim)
			lines = append(lines, "  "+s.sectionLabel(spinner+" "+i18n.T(lang, "Collecting real system statistics...", "Echte Systemstatistiken werden gesammelt...")))
			lines = append(lines, "  "+s.searchBar(m.frame, w-8, anim))
		}
		return strings.Join(lines, "\n")
	}
	snap := m.snap
	var lines []string
	lines = append(lines, "  "+s.accentBold().Render(snap.Hostname)+"  "+s.muted().Render(snap.OSName), "")

	// Metric cards: CPU, memory and disk in a responsive row. On narrow
	// panels they stack as full-width bars.
	coresLabel := i18n.T(lang, "cores", "Kerne")
	if snap.CPUCores == 1 {
		coresLabel = i18n.T(lang, "core", "Kern")
	}
	metrics := []metricCard{
		{label: i18n.T(lang, "CPU usage", "CPU-Auslastung"), value: fmt.Sprintf("%d %s", snap.CPUCores, coresLabel), pct: snap.CPUPercent, colorHex: pctColorHex(snap.CPUPercent, 85, 95, s)},
		{label: i18n.T(lang, "Memory", "Arbeitsspeicher"), value: fmt.Sprintf("%s / %s", formatBytes(snap.Memory.UsedBytes), formatBytes(snap.Memory.TotalBytes)), pct: snap.Memory.UsedPercent, colorHex: pctColorHex(snap.Memory.UsedPercent, 85, 95, s)},
	}
	root := snap.RootFilesystem
	if root.TotalBytes > 0 {
		metrics = append(metrics, metricCard{label: i18n.T(lang, "Disk /", "Festplatte /"), value: fmt.Sprintf("%s / %s", formatBytes(root.UsedBytes), formatBytes(root.TotalBytes)), pct: root.UsedPercent, colorHex: pctColorHex(root.UsedPercent, float64(m.cfg.Storage.WarnThresholdPercent), float64(m.cfg.Storage.CriticalThresholdPercent), s)})
	} else {
		metrics = append(metrics, metricCard{label: i18n.T(lang, "Disk /", "Festplatte /"), value: i18n.T(lang, "not available", "nicht verfügbar"), muted: true, colorHex: s.T.Border})
	}

	contentW := w - 2
	if contentW < 1 {
		contentW = 1
	}
	const cardGap = 2
	if contentW >= 56 {
		n := len(metrics)
		avail := contentW - cardGap*(n-1)
		baseW := avail / n
		rem := avail - baseW*n
		cards := make([][]string, n)
		for i, mt := range metrics {
			cw := baseW
			if i < rem {
				cw++
			}
			cards[i] = s.metricCardLines(mt, cw)
		}
		gapSpace := s.onSurface().Render(strings.Repeat(" ", cardGap))
		for row := 0; row < 3; row++ {
			var b strings.Builder
			b.WriteString(s.onSurface().Render("  "))
			for i := 0; i < n; i++ {
				if i > 0 {
					b.WriteString(gapSpace)
				}
				b.WriteString(cards[i][row])
			}
			lines = append(lines, b.String())
		}
	} else {
		for _, mt := range metrics {
			pctText := ""
			if !mt.muted {
				pctText = fmt.Sprintf("%4.0f%%", mt.pct)
			}
			maxValueW := w - 2 - 13 - 1 - 5 - 1
			if maxValueW < 4 {
				maxValueW = 4
			}
			value := truncate(mt.value, maxValueW)
			gap := w - 2 - 13 - ansi.StringWidth(value) - ansi.StringWidth(pctText)
			if gap < 1 {
				gap = 1
			}
			valueStyle := s.text()
			if mt.muted {
				valueStyle = s.muted()
			}
			line := "  " + s.muted().Render(fit(mt.label, 13)) + valueStyle.Render(value) + strings.Repeat(" ", gap)
			if pctText != "" {
				line += s.bold().Render(pctText)
			}
			lines = append(lines, line)
			barW := w - 4
			if barW < 8 {
				barW = 8
			}
			if barW > 44 {
				barW = 44
			}
			lines = append(lines, "  "+s.bar(mt.pct, barW, mt.colorHex))
		}
	}

	// System status: network and a compact two-column info grid.
	lines = append(lines, "", "  "+s.sectionLabel(i18n.T(lang, "System status", "Systemstatus")), "")
	netStyle := s.text()
	netValue := m.networkStatusSummary(lang)
	if m.ifacesErr != nil {
		netStyle = s.danger()
		netValue = "! " + netValue
	}
	lines = append(lines, kvLinesStyled(i18n.T(lang, "Network", "Netzwerk"), netValue, 13, w, s, netStyle)...)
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

	moduleValue := i18n.T(lang, "None installed", "Keine installiert")
	if len(m.modules) > 0 {
		moduleValue = fmt.Sprintf(i18n.T(lang, "%d installed", "%d installiert"), len(m.modules))
	}
	if len(m.moduleIssues) > 0 {
		moduleValue += fmt.Sprintf(i18n.T(lang, ", %d invalid manifest(s)", ", %d ungültige Manifeste"), len(m.moduleIssues))
	}
	updated := snap.CollectedAt.In(m.loc).Format("15:04:05") + fmt.Sprintf(i18n.T(lang, "  ·  every %ds", "  ·  alle %ds"), m.cfg.Interface.RefreshIntervalSeconds)
	load := fmt.Sprintf("%.2f  %.2f  %.2f", snap.Load1, snap.Load5, snap.Load15)

	colGap := 4
	colW := (w - 2 - colGap) / 2
	rightW := w - 2 - colGap - colW
	if colW < 10 {
		colW = 10
	}
	if rightW < 10 {
		rightW = 10
	}
	gridGap := s.onSurface().Render(strings.Repeat(" ", colGap))
	gridRow := func(l1, v1, l2, v2 string) []string {
		a1, a2 := s.infoCell(l1, v1, colW)
		b1, b2 := s.infoCell(l2, v2, rightW)
		indent := s.onSurface().Render("  ")
		return []string{indent + a1 + gridGap + b1, indent + a2 + gridGap + b2}
	}
	lines = append(lines, "")
	lines = append(lines, gridRow(
		i18n.T(lang, "Uptime", "Laufzeit"), formatUptime(snap.Uptime),
		i18n.T(lang, "Modules", "Module"), moduleValue)...)
	lines = append(lines, "")
	lines = append(lines, gridRow(
		i18n.T(lang, "Load average", "Systemlast"), load,
		i18n.T(lang, "Updated", "Aktualisiert"), updated)...)

	offset := 0
	if !preview {
		offset = m.dashScroll
	}
	return strings.Join(sliceForView(lines, h, offset), "\n")
}

// ---------- system info ----------

func (m *MainModel) renderSystemInfo(w, h int, preview bool, lang string) string {
	s := m.styles
	if m.snap == nil && m.snapErr != nil {
		return strings.Join([]string{"", s.errorLine(i18n.T(lang, "System information is unavailable: ", "Systeminformationen sind nicht verfügbar: ") + shortError(m.snapErr, w-8)), "", s.muted().Render("  " + i18n.T(lang, "OldPC2Cloud keeps retrying automatically.", "OldPC2Cloud versucht es automatisch erneut."))}, "\n")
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
	addStyled := func(label, val string, valueStyle lipgloss.Style) {
		if labelW > w-14 {
			labelW = w - 14
		}
		if labelW < 8 {
			labelW = 8
		}
		lines = append(lines, kvLinesStyled(label, val, labelW, w, s, valueStyle)...)
	}
	add := func(label, val string) {
		addStyled(label, val, s.text())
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
	netValue := m.networkStatusSummary(lang)
	if m.ifacesErr != nil {
		addStyled(i18n.T(lang, "Network", "Netzwerk"), "! "+netValue, s.danger())
	} else {
		add(i18n.T(lang, "Network", "Netzwerk"), netValue)
	}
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
			return strings.Join([]string{"", s.errorLine(i18n.T(lang, "Storage information is unavailable: ", "Speicherinformationen sind nicht verfügbar: ") + shortError(m.snapErr, w-8))}, "\n")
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
