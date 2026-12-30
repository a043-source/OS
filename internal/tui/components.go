package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"oldpc2cloud/internal/i18n"
	"oldpc2cloud/internal/network"
)

// glyphs is a compact 5-row block font for the OldPC2Cloud wordmark. Glyphs
// use U+2588 FULL BLOCK, which is present in the Linux VGA console font.
var logoGlyphs = map[rune][5]string{
	'O': {"████", "█  █", "█  █", "█  █", "████"},
	'L': {"█   ", "█   ", "█   ", "█   ", "████"},
	'D': {"███ ", "█  █", "█  █", "█  █", "███ "},
	'P': {"████", "█  █", "████", "█   ", "█   "},
	'C': {" ███", "█   ", "█   ", "█   ", " ███"},
	'2': {"████", "   █", "████", "█   ", "████"},
	'U': {"█  █", "█  █", "█  █", "█  █", "████"},
}

// logoArt builds the block wordmark "OLDPC2 CLOUD". It returns nil when width
// is too small for the 56-cell artwork.
func logoArt(width int) []string {
	words := []string{"OLDPC2", "CLOUD"}
	const glyphW = 4
	rows := make([]string, 5)
	for row := 0; row < 5; row++ {
		var b strings.Builder
		for wi, word := range words {
			if wi > 0 {
				b.WriteString("   ")
			}
			for i, r := range word {
				if i > 0 {
					b.WriteString(" ")
				}
				g, ok := logoGlyphs[r]
				if !ok {
					b.WriteString("    ")
					continue
				}
				b.WriteString(g[row])
			}
		}
		rows[row] = b.String()
	}
	if width > 0 && ansi.StringWidth(rows[0]) > width {
		return nil
	}
	return rows
}

// bodyHeight returns the height of the body area between the header and the
// footer. The setup screen and the normal screen share this layout.
func bodyHeight(h int) int {
	bodyH := h - 4
	if bodyH < 3 {
		bodyH = 3
	}
	return bodyH
}

// panel draws a bordered surface panel with a title embedded in the top border.
// body may contain fewer lines than height; it is padded and clipped.
func (s Styles) panel(title, body string, width, height int) string {
	if width < 6 || height < 3 {
		return s.screenLine("", width)
	}
	innerW := width - 2
	innerH := height - 2
	border := s.borderChar("─")
	vertical := s.borderChar("│")
	topLeft := s.borderChar("┌")
	topRight := s.borderChar("┐")
	bottomLeft := s.borderChar("└")
	bottomRight := s.borderChar("┘")

	plainTitle := strings.ReplaceAll(title, "\n", " ")
	maxTitleW := innerW - 4
	if maxTitleW < 0 {
		maxTitleW = 0
	}
	plainTitle = truncate(plainTitle, maxTitleW)
	titleText := "▌ " + plainTitle + " "
	titleW := ansi.StringWidth(titleText)
	fill := innerW - 1 - titleW
	if fill < 0 {
		fill = 0
	}
	top := topLeft + border + s.accentBold().Render(titleText) + s.borderChar(strings.Repeat("─", fill)) + topRight
	if ansi.StringWidth(top) < width {
		top += s.borderChar(strings.Repeat("─", width-ansi.StringWidth(top)-1)) + topRight
	}
	lines := make([]string, 0, height)
	lines = append(lines, top)
	bodyLines := strings.Split(body, "\n")
	for i := 0; i < innerH; i++ {
		line := ""
		if i < len(bodyLines) {
			line = bodyLines[i]
		}
		lines = append(lines, vertical+s.surfaceLine(line, innerW)+vertical)
	}
	lines = append(lines, bottomLeft+s.borderChar(strings.Repeat("─", innerW))+bottomRight)
	return strings.Join(lines, "\n")
}

// centeredPanel draws an already-formatted panel body centered in a
// width x height area. Every returned line is exactly width cells wide.
func (s Styles) centeredPanel(title, body string, width, height, preferredWidth int) string {
	if width < 6 || height < 3 {
		return s.screenLine("", width)
	}
	boxW := preferredWidth
	if boxW <= 0 || boxW > width-4 {
		boxW = width - 4
	}
	if boxW > width {
		boxW = width
	}
	bodyLines := strings.Split(body, "\n")
	// Drop trailing empty lines so dialogs stay compact.
	for len(bodyLines) > 0 && bodyLines[len(bodyLines)-1] == "" {
		bodyLines = bodyLines[:len(bodyLines)-1]
	}
	boxH := len(bodyLines) + 2
	if boxH > height {
		boxH = height
	}
	box := s.panel(title, strings.Join(bodyLines, "\n"), boxW, boxH)
	boxLines := strings.Split(box, "\n")
	top := (height - len(boxLines)) / 2
	if top < 0 {
		top = 0
	}
	left := (width - boxW) / 2
	if left < 0 {
		left = 0
	}
	pad := strings.Repeat(" ", left)
	out := make([]string, 0, height)
	for i := 0; i < height; i++ {
		line := ""
		if i >= top && i < top+len(boxLines) {
			line = pad + boxLines[i-top]
		}
		out = append(out, s.screenLine(line, width))
	}
	return strings.Join(out, "\n")
}

// dialog draws an auto-height panel centered in a width x height area. Every
// line in the result is exactly width cells wide.
func (s Styles) dialog(title, body string, width, height int) string {
	if width < 4 || height < 1 {
		return ""
	}
	boxW := width - 8
	if boxW > 68 {
		boxW = 68
	}
	if boxW < 24 {
		boxW = width - 2
	}
	innerW := boxW - 2
	lines := wrapText(body, innerW-2)
	boxH := len(lines) + 4 // borders + one padding row top/bottom
	if boxH > height {
		boxH = height
	}
	// Add breathing room around the text.
	var padded []string
	padded = append(padded, "")
	for _, l := range lines {
		padded = append(padded, " "+l)
	}
	padded = append(padded, "")
	box := s.panel(title, strings.Join(padded, "\n"), boxW, boxH)
	boxLines := strings.Split(box, "\n")
	topPad := (height - len(boxLines)) / 2
	if topPad < 0 {
		topPad = 0
	}
	leftPad := (width - boxW) / 2
	if leftPad < 0 {
		leftPad = 0
	}
	var out []string
	for i := 0; i < height; i++ {
		line := ""
		if i >= topPad && i < topPad+len(boxLines) {
			line = strings.Repeat(" ", leftPad) + boxLines[i-topPad]
		}
		out = append(out, s.screenLine(line, width))
	}
	return strings.Join(out, "\n")
}

// bar renders a fixed-width usage bar with filled and empty cells on the panel
// surface.
func (s Styles) bar(percent float64, width int, fillHex string) string {
	return s.barOn(percent, width, fillHex, s.T.Surface)
}

// barOn renders a usage bar on a specific background color, for example on a
// dashboard card.
func (s Styles) barOn(percent float64, width int, fillHex, bgHex string) string {
	if width < 1 {
		return ""
	}
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	filled := int(percent/100*float64(width) + 0.5)
	if filled > width {
		filled = width
	}
	bg := lipgloss.NewStyle().Background(color(bgHex))
	fill := bg.Foreground(color(colorOr(fillHex, s.T.Accent))).Render(strings.Repeat("█", filled))
	rest := bg.Foreground(color(s.T.Border)).Render(strings.Repeat("░", width-filled))
	return fill + rest
}

func colorOr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// metricCard is one dashboard KPI card: a label, a value, a percentage and the
// bar color.
type metricCard struct {
	label    string
	value    string
	pct      float64
	colorHex string
	muted    bool
}

// metricCardLines renders a three-line card of exactly width cells on the
// elevated surface: label with percentage, value and usage bar.
func (s Styles) metricCardLines(c metricCard, width int) []string {
	inner := width - 2
	if inner < 4 {
		inner = 4
	}
	base := s.onElevated()
	pad := func(n int) string {
		if n <= 0 {
			return ""
		}
		return base.Render(strings.Repeat(" ", n))
	}
	labelStyle := base.Foreground(color(s.T.Muted)).Bold(true)
	pctHex := c.colorHex
	if c.muted {
		pctHex = s.T.Muted
	}
	pctStyle := base.Foreground(color(pctHex)).Bold(true)
	pctText := ""
	if !c.muted {
		pctText = fmt.Sprintf("%.0f%%", c.pct)
	}
	labelW := inner - ansi.StringWidth(pctText)
	if labelW < 1 {
		labelW = inner
	}
	label := truncate(c.label, labelW)
	gap := inner - ansi.StringWidth(label) - ansi.StringWidth(pctText)
	if gap < 0 {
		gap = 0
	}
	line1 := base.Render(" ") + labelStyle.Render(label) + pad(gap) + pctStyle.Render(pctText) + base.Render(" ")
	valStyle := base.Foreground(color(s.T.Text))
	if c.muted {
		valStyle = base.Foreground(color(s.T.Muted))
	}
	val := truncate(c.value, inner)
	line2 := base.Render(" ") + valStyle.Render(val) + pad(inner-ansi.StringWidth(val)) + base.Render(" ")
	line3 := base.Render(" ") + s.barOn(c.pct, inner, c.colorHex, s.T.Elevated) + base.Render(" ")
	return []string{line1, line2, line3}
}

// infoCell renders a label and value cell padded to width for two-column info
// grids.
func (s Styles) infoCell(label, value string, width int) (string, string) {
	l := lipgloss.NewStyle().Foreground(color(s.T.Muted)).Bold(true).Render(label)
	v := s.text().Render(truncate(value, width))
	return fit(l, width), fit(v, width)
}

// keyHints renders footer hints. Each hint is "key|label".
func (s Styles) keyHints(pairs ...string) string {
	var parts []string
	for _, p := range pairs {
		k, label, ok := strings.Cut(p, "|")
		if !ok {
			label = ""
		}
		if label == "" {
			parts = append(parts, s.key(k))
		} else {
			parts = append(parts, s.key(k)+" "+s.muted().Render(label))
		}
	}
	return strings.Join(parts, s.muted().Render("  ·  "))
}

// lineList renders the visible window of lines around selected and returns
// the rendered rows together with the applied window start.
func lineList(lines []string, selected, height int, render func(i int, line string, sel bool) string) ([]string, int) {
	if height < 1 {
		height = 1
	}
	start := windowStart(len(lines), height, selected)
	end := start + height
	if end > len(lines) {
		end = len(lines)
	}
	out := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		out = append(out, render(i, lines[i], i == selected))
	}
	return out, start
}

// loader renders an indeterminate loading bar of width cells. A short bright
// segment moves back and forth; frame is an incrementing counter and 0 gives a
// static bar for the first frame or when animations are off.
func (s Styles) loader(frame, width int) string {
	if width < 4 {
		width = 4
	}
	const seg = 4
	span := width - seg
	pos := 0
	if span > 0 && frame > 0 {
		phase := frame % (2 * span)
		if phase > span {
			phase = 2*span - phase
		}
		pos = phase
	}
	head := pos + seg - 1
	var b strings.Builder
	for i := 0; i < width; i++ {
		switch {
		case i == head:
			b.WriteString(s.accentBold().Render("█"))
		case i == head-1:
			b.WriteString(s.accent().Render("▓"))
		case i == head-2:
			b.WriteString(s.accent().Render("▒"))
		case i == head-3:
			b.WriteString(s.muted().Render("▒"))
		default:
			b.WriteString(s.borderChar("░"))
		}
	}
	return b.String()
}

// spinnerFrame returns a rotating spinner frame made of block characters, so
// every console font can draw it. frame is an incrementing counter;
// animations off can pass -1 to use the static first frame.
func spinnerFrame(frame int) string {
	frames := []string{"▖", "▘", "▝", "▗"}
	if frame < 0 {
		return frames[0]
	}
	return frames[frame%len(frames)]
}

// spinnerText returns the current spinner glyph. With animations disabled it
// returns the static first frame.
func spinnerText(frame int, animations bool) string {
	if !animations || frame < 0 {
		return spinnerFrame(-1)
	}
	return spinnerFrame(frame)
}

// searchBar renders a moving loading bar for search and busy lines. The bar
// stays still when animations are disabled or the frame is 0.
func (s Styles) searchBar(frame, width int, animations bool) string {
	if width > 32 {
		width = 32
	}
	if width < 8 {
		width = 8
	}
	if !animations || frame < 0 {
		frame = 0
	}
	return s.loader(frame, width)
}

// pulseGlyph returns the accent or muted style for a small marker that blinks
// gently. frame is an incrementing counter; when animations are off (frame < 0)
// or the counter is on the off beat the marker uses the muted style.
func (s Styles) pulseGlyph(glyph string, frame int) string {
	if frame < 0 || frame%4 == 3 {
		return s.muted().Render(glyph)
	}
	return s.accentBold().Render(glyph)
}

// scrollHint renders "↑ more above" and/or "↓ more below" when a windowed
// list has lines hidden outside the visible area. Lines above the window use
// the accent style; lines below it use the muted style.
func (s Styles) scrollHint(above, below int, lang string) []string {
	var out []string
	if above > 0 {
		out = append(out, s.accent().Render("  ↑ ")+s.muted().Render(pluralMore(above, lang)))
	}
	if below > 0 {
		out = append(out, s.muted().Render("  ↓ "+pluralMore(below, lang)))
	}
	return out
}

// pluralMore returns "N more" in English and "N weitere" in German.
func pluralMore(n int, lang string) string {
	return i18n.T(lang, fmt.Sprintf("%d more lines", n), fmt.Sprintf("%d weitere Zeilen", n))
}

// interfaceLines renders the network interface list for the Network screen and
// dashboard. Interface names, types, states and addresses are real values from
// NetworkManager. Wi-Fi interfaces get a small pulsing signal glyph.
func (s Styles) interfaceLines(ifaces []network.Interface, width int, lang string, frame int) []string {
	var out []string
	for _, iface := range ifaces {
		typeLabel := iface.Type
		if iface.Type == "ethernet" {
			typeLabel = i18n.T(lang, "Ethernet", "Ethernet")
		} else if iface.Type == "wifi" {
			typeLabel = i18n.T(lang, "Wi-Fi", "WLAN")
		}
		glyph := "●"
		if iface.Type == "wifi" {
			glyph = "(((•)))"
		}
		state := iface.State
		if iface.Connected() {
			state = i18n.T(lang, "connected", "verbunden")
		}
		line1 := "  " + s.pulseGlyph(glyph, frame) + " " + s.accentBold().Render(iface.Device) + "  " + s.muted().Render(typeLabel+" - "+state)
		out = append(out, line1)
		ip := i18n.T(lang, "none", "keine")
		if len(iface.IPv4) > 0 {
			ip = strings.Join(iface.IPv4, ", ")
		}
		gw := iface.Gateway
		if gw == "" {
			gw = "-"
		}
		line2 := "     " + s.muted().Render(i18n.T(lang, "IPv4 ", "IPv4 ")) + s.text().Render(ip) + s.muted().Render("   "+i18n.T(lang, "Gateway ", "Gateway ")) + s.text().Render(gw)
		if iface.Connection != "" && iface.Connection != "--" {
			line2 += s.muted().Render("   " + iface.Connection)
		}
		out = append(out, truncate(line2, width))
	}
	return out
}
