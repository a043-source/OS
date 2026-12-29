package tui

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"oldpc2cloud/assets"
)

// Theme is one interface color palette, loaded from assets/themes/<name>.json.
type Theme struct {
	Name       string `json:"name"`
	Background string `json:"background"`
	Surface    string `json:"surface"`
	Elevated   string `json:"elevated"`
	Border     string `json:"border"`
	Text       string `json:"text"`
	Muted      string `json:"muted"`
	Accent     string `json:"accent"`
	AccentText string `json:"accent_text"`
	AccentSoft string `json:"accent_soft"`
	Success    string `json:"success"`
	Warning    string `json:"warning"`
	Danger     string `json:"danger"`
}

// dangerRed is the fixed error color. Errors always stay red so they are easy
// to recognize, regardless of the selected theme and accent color.
const dangerRed = "#DC2626"

// defaultTheme is the neutral black-and-white dark palette: black surfaces
// with white text. Only the status colors add color.
func defaultTheme() Theme {
	return Theme{
		Name: "dark", Background: "#000000", Surface: "#0A0A0A", Elevated: "#1A1A1A",
		Border: "#5C5C5C", Text: "#FFFFFF", Muted: "#FFFFFF", Accent: "#FFFFFF",
		AccentText: "#000000", AccentSoft: "#2B2B2B", Success: "#34D399",
		Warning: "#FBBF24", Danger: dangerRed,
	}
}

// accentPalette maps the selectable accent names to normal, non-neon colors.
// The names match config.Accents.
var accentPalette = map[string]string{
	"white":  "#FFFFFF",
	"amber":  "#D99A2B",
	"orange": "#D97706",
	"red":    "#DC2626",
	"green":  "#2E9E4F",
	"blue":   "#2563EB",
	"purple": "#7C3AED",
}

func parseHex(hex string) (int, int, int, bool) {
	hex = strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(hex) != 6 {
		return 0, 0, 0, false
	}
	v, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return int(v >> 16 & 0xff), int(v >> 8 & 0xff), int(v & 0xff), true
}

// hexLuminance returns a 0-255 brightness value for a #RRGGBB color.
func hexLuminance(hex string) float64 {
	r, g, b, ok := parseHex(hex)
	if !ok {
		return 0
	}
	return 0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b)
}

func contrastText(hex string) string {
	if hexLuminance(hex) > 105 {
		return "#000000"
	}
	return "#FFFFFF"
}

// mixHex blends accent over base. ratio is the share of accent (0-1).
func mixHex(accent, base string, ratio float64) string {
	ar, ag, ab, ok := parseHex(accent)
	br, bg, bb, ok2 := parseHex(base)
	if !ok || !ok2 {
		return base
	}
	mix := func(a, b int) int { return int(float64(a)*ratio + float64(b)*(1-ratio) + 0.5) }
	return fmt.Sprintf("#%02X%02X%02X", mix(ar, br), mix(ag, bg), mix(ab, bb))
}

// applyThemeAccent replaces the theme accent placeholders with the selected
// accent color. Success, warning and error keep their semantic colors.
func applyThemeAccent(t *Theme, accent string) {
	hex, ok := accentPalette[accent]
	if !ok {
		hex = accentPalette["white"]
	}
	// On the white background theme "white" is drawn as black so it stays visible.
	if hexLuminance(t.Background) > 0.5 && hex == "#FFFFFF" {
		hex = "#000000"
	}
	t.Accent = hex
	t.AccentText = contrastText(hex)
	t.AccentSoft = mixHex(hex, t.Background, 0.22)
	// Success, warning and danger keep their semantic colors from the theme so
	// health states stay readable with every accent color.
}

func loadTheme(name, accent string) Theme {
	t := defaultTheme()
	if data, err := assets.ThemeJSON(name); err == nil {
		var parsed Theme
		if json.Unmarshal(data, &parsed) == nil && parsed.Background != "" && parsed.Text != "" && parsed.Accent != "" {
			if parsed.Name == "" {
				parsed.Name = name
			}
			applyThemeDefaults(&parsed, t)
			applyThemeAccent(&parsed, accent)
			return parsed
		}
	}
	if name != "" && name != "dark" {
		return loadTheme("dark", accent)
	}
	applyThemeAccent(&t, accent)
	return t
}

func applyThemeDefaults(t *Theme, d Theme) {
	if t.Surface == "" {
		t.Surface = d.Surface
	}
	if t.Elevated == "" {
		t.Elevated = d.Elevated
	}
	if t.Border == "" {
		t.Border = d.Border
	}
	if t.Muted == "" {
		t.Muted = d.Muted
	}
	if t.AccentText == "" {
		t.AccentText = d.AccentText
	}
	if t.AccentSoft == "" {
		t.AccentSoft = d.AccentSoft
	}
	if t.Success == "" {
		t.Success = d.Success
	}
	if t.Warning == "" {
		t.Warning = d.Warning
	}
	if t.Danger == "" {
		t.Danger = d.Danger
	}
}

// Styles renders interface elements from the active theme.
type Styles struct {
	T Theme
}

func newStyles(themeName, accentName string) Styles {
	return Styles{T: loadTheme(themeName, accentName)}
}

func color(hex string) lipgloss.Color { return lipgloss.Color(hex) }

func (s Styles) screen() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(color(s.T.Text)).Background(color(s.T.Background))
}
func (s Styles) surfaceBg() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(color(s.T.Text)).Background(color(s.T.Surface))
}
func (s Styles) text() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(color(s.T.Text))
}
func (s Styles) bold() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(color(s.T.Text)).Bold(true)
}
func (s Styles) muted() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(color(s.T.Muted))
}
func (s Styles) accent() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(color(s.T.Accent))
}
func (s Styles) accentBold() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(color(s.T.Accent)).Bold(true)
}
func (s Styles) onElevated() lipgloss.Style {
	return lipgloss.NewStyle().Background(color(s.T.Elevated))
}
func (s Styles) onSurface() lipgloss.Style {
	return lipgloss.NewStyle().Background(color(s.T.Surface))
}
func (s Styles) success() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(color(s.T.Success))
}
func (s Styles) warning() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(color(s.T.Warning))
}
func (s Styles) danger() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(color(s.T.Danger))
}

// errorLine renders one error line red with a red "!" marker in front.
func (s Styles) errorLine(text string) string {
	return s.danger().Render("  ! " + text)
}

// errorLines wraps error text to width and renders every line red with a red
// "!" marker in front. The marker counts toward width.
func (s Styles) errorLines(text string, width int) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	wrapped := wrapText(text, width-4)
	out := make([]string, 0, len(wrapped))
	for _, l := range wrapped {
		out = append(out, s.errorLine(l))
	}
	return out
}

func (s Styles) borderChar(ch string) string {
	return lipgloss.NewStyle().Foreground(color(s.T.Border)).Render(ch)
}
func (s Styles) selected(text string) string {
	return lipgloss.NewStyle().Foreground(color(s.T.AccentText)).Background(color(s.T.Accent)).Bold(true).Render(text)
}

// marker is the accent bar in front of a focused row.
func (s Styles) marker() string {
	return s.accentBold().Render("▌ ")
}

// sectionLabel renders an in-panel section heading with an accent bar.
func (s Styles) sectionLabel(text string) string {
	return s.accent().Render("▌ ") + s.accentBold().Render(text)
}

// sidebarHeading renders a muted uppercase group heading in the sidebar.
func (s Styles) sidebarHeading(text string) string {
	return lipgloss.NewStyle().Foreground(color(s.T.Muted)).Bold(true).Render("  " + text)
}

// statChip renders a small header chip with a muted label and an accent value.
func (s Styles) statChip(label, value string) string {
	bg := lipgloss.NewStyle().Background(color(s.T.Elevated))
	return bg.Foreground(color(s.T.Muted)).Render(" "+label+" ") +
		bg.Foreground(color(s.T.Accent)).Bold(true).Render(value+" ")
}
func (s Styles) pill(text string) string {
	return lipgloss.NewStyle().Foreground(color(s.T.AccentText)).Background(color(s.T.Accent)).Bold(true).Render(" " + text + " ")
}

// topBar renders a one-line surface bar with left and right content separated
// by background-colored space.
func (s Styles) topBar(left, right string, width int) string {
	if width <= 0 {
		return ""
	}
	lw := ansi.StringWidth(left)
	rw := ansi.StringWidth(right)
	if lw+rw+3 > width {
		maxRight := width - lw - 3
		if maxRight < 0 {
			maxRight = 0
		}
		right = truncate(right, maxRight)
		rw = ansi.StringWidth(right)
	}
	gap := width - lw - rw - 2
	if gap < 0 {
		gap = 0
	}
	return s.surfaceLine(" "+left+strings.Repeat(" ", gap)+right+" ", width)
}

// footerBar renders the footer hints on a surface bar with a small accent
// marker in front.
func (s Styles) footerBar(hints string, width int) string {
	if width <= 0 {
		return ""
	}
	return s.surfaceLine(" "+s.accentBold().Render("▌")+hints, width)
}

// option renders a menu row of exactly width cells with a soft accent bar for
// the selected row. Disabled rows use the neutral border color as a dim cue
// and cannot be activated.
func (s Styles) option(label string, selected, enabled bool, width int) string {
	if width < 4 {
		return truncate(label, width)
	}
	if selected && enabled {
		return s.optionRow(label, width, s.T.Accent, s.T.AccentSoft, s.T.Text)
	}
	if selected {
		return s.optionRow(label, width, s.T.Warning, s.T.Elevated, s.T.Warning)
	}
	if !enabled {
		return lipgloss.NewStyle().Foreground(color(s.T.Border)).Render(fit("  "+label, width))
	}
	return fit("  "+label, width)
}

// optionRow renders a selected row with an accent marker and a tinted
// background across the full row width.
func (s Styles) optionRow(label string, width int, markerHex, bgHex, textHex string) string {
	bodyW := width - 2
	if bodyW < 1 {
		return truncate(label, width)
	}
	body := fit(label, bodyW)
	marker := lipgloss.NewStyle().Foreground(color(markerHex)).Background(color(bgHex)).Bold(true).Render("▌ ")
	content := lipgloss.NewStyle().Foreground(color(textHex)).Background(color(bgHex)).Bold(true).Render(body)
	return marker + content
}

// optionSoft highlights the selected sidebar entry while the content panel has
// focus. It sits on the elevated surface so the eye stays on the open screen.
func (s Styles) optionSoft(label string, width int) string {
	return s.optionRow(label, width, s.T.Accent, s.T.Elevated, s.T.Text)
}

func (s Styles) key(key string) string {
	return lipgloss.NewStyle().Foreground(color(s.T.Accent)).Background(color(s.T.Elevated)).Bold(true).Render(" " + key + " ")
}
func (s Styles) bgSpace(n int) string {
	if n <= 0 {
		return ""
	}
	return s.screen().Render(strings.Repeat(" ", n))
}
func (s Styles) surfaceLine(line string, width int) string {
	if width <= 0 {
		return ""
	}
	return s.surfaceBg().Render(fit(line, width))
}
func (s Styles) screenLine(line string, width int) string {
	if width <= 0 {
		return ""
	}
	return s.screen().Render(fit(line, width))
}

// fit truncates or pads a single line to exactly width terminal cells.
func fit(line string, width int) string {
	if width <= 0 {
		return ""
	}
	line = strings.ReplaceAll(line, "\t", "    ")
	line = strings.ReplaceAll(line, "\n", " ")
	if ansi.StringWidth(line) > width {
		if width <= 2 {
			line = ansi.Truncate(line, width, "")
		} else {
			line = ansi.Truncate(line, width, "..")
		}
	}
	if pad := width - ansi.StringWidth(line); pad > 0 {
		line += strings.Repeat(" ", pad)
	}
	return line
}

// truncate shortens a single line to at most width cells.
func truncate(line string, width int) string {
	if width <= 0 {
		return ""
	}
	line = strings.ReplaceAll(line, "\t", "    ")
	line = strings.ReplaceAll(line, "\n", " ")
	if ansi.StringWidth(line) <= width {
		return line
	}
	if width <= 2 {
		return ansi.Truncate(line, width, "")
	}
	return ansi.Truncate(line, width, "..")
}

// wrapValue wraps a single value to width. Long tokens such as service unit
// names, paths or addresses are split at punctuation ("-", ".", "/", ...)
// before a hard break, so they stay readable in narrow panels.
func wrapValue(text string, width int) []string {
	if width < 4 {
		width = 4
	}
	var lines []string
	cur := ""
	flush := func() {
		if cur != "" {
			lines = append(lines, cur)
			cur = ""
		}
	}
	add := func(piece string, spaceBefore bool) {
		if piece == "" {
			return
		}
		pw := ansi.StringWidth(piece)
		if cur != "" {
			sepW := 0
			if spaceBefore {
				sepW = 1
			}
			if ansi.StringWidth(cur)+sepW+pw <= width {
				if spaceBefore {
					cur += " "
				}
				cur += piece
				return
			}
			flush()
		}
		cur = piece
	}
	for _, word := range strings.Fields(text) {
		parts := []string{word}
		if ansi.StringWidth(word) > width {
			parts = breakValueToken(word, width)
		}
		for i, part := range parts {
			add(part, i == 0)
		}
	}
	flush()
	if len(lines) == 0 {
		lines = append(lines, "")
	}
	return lines
}

// breakValueToken splits one long token into pieces of at most width cells,
// preferring punctuation as break points.
func breakValueToken(token string, width int) []string {
	var parts []string
	for ansi.StringWidth(token) > width {
		cut := 0
		cells := 0
		for i, r := range token {
			rw := ansi.StringWidth(string(r))
			if cells+rw > width {
				break
			}
			cells += rw
			switch r {
			case '-', '.', '/', '_', ':', ',', '?', '&':
				if i > 0 {
					cut = i + len(string(r))
				}
			}
		}
		if cut <= 0 {
			cut = len(ansi.Truncate(token, width, ""))
		}
		if cut <= 0 {
			break
		}
		parts = append(parts, token[:cut])
		token = token[cut:]
	}
	if token != "" {
		parts = append(parts, token)
	}
	return parts
}

// wrapText wraps plain (unstyled) text to width. Newlines are preserved.
func wrapText(text string, width int) []string {
	if width < 4 {
		width = 4
	}
	var out []string
	for _, para := range strings.Split(text, "\n") {
		words := strings.Fields(para)
		if len(words) == 0 {
			out = append(out, "")
			continue
		}
		line := ""
		for _, w := range words {
			for ansi.StringWidth(w) > width {
				if line != "" {
					out = append(out, line)
					line = ""
				}
				out = append(out, ansi.Truncate(w, width, ""))
				w = ansi.TruncateLeft(w, width, "")
			}
			if line == "" {
				line = w
			} else if ansi.StringWidth(line)+1+ansi.StringWidth(w) <= width {
				line += " " + w
			} else {
				out = append(out, line)
				line = w
			}
		}
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}
