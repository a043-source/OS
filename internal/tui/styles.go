package tui

import (
	"encoding/json"
	"fmt"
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

func defaultTheme() Theme {
	return Theme{
		Name: "dark", Background: "#0B1220", Surface: "#111A2B", Elevated: "#17233A",
		Border: "#2A3B58", Text: "#E6EDF7", Muted: "#8FA1BA", Accent: "#2DD4BF",
		AccentText: "#042F2E", AccentSoft: "#123F3C", Success: "#4ADE80",
		Warning: "#FBBF24", Danger: "#F87171",
	}
}

func loadTheme(name string) Theme {
	t := defaultTheme()
	if data, err := assets.ThemeJSON(name); err == nil {
		var parsed Theme
		if json.Unmarshal(data, &parsed) == nil && parsed.Background != "" && parsed.Text != "" && parsed.Accent != "" {
			if parsed.Name == "" {
				parsed.Name = name
			}
			applyThemeDefaults(&parsed, t)
			return parsed
		}
	}
	if name != "" && name != "dark" {
		return loadTheme("dark")
	}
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

func newStyles(themeName string) Styles {
	return Styles{T: loadTheme(themeName)}
}

func color(hex string) lipgloss.Color { return lipgloss.Color(hex) }

func (s Styles) base() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(color(s.T.Text)).Background(color(s.T.Background))
}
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
func (s Styles) success() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(color(s.T.Success))
}
func (s Styles) warning() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(color(s.T.Warning))
}
func (s Styles) danger() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(color(s.T.Danger))
}
func (s Styles) borderChar(ch string) string {
	return lipgloss.NewStyle().Foreground(color(s.T.Border)).Render(ch)
}
func (s Styles) selected(text string) string {
	return lipgloss.NewStyle().Foreground(color(s.T.AccentText)).Background(color(s.T.Accent)).Bold(true).Render(text)
}
func (s Styles) selectedSoft(text string) string {
	return lipgloss.NewStyle().Foreground(color(s.T.Text)).Background(color(s.T.AccentSoft)).Bold(true).Render(text)
}
func (s Styles) badge(text string) string {
	return lipgloss.NewStyle().Foreground(color(s.T.Warning)).Background(color(s.T.Elevated)).Bold(true).Render(" " + text + " ")
}
func (s Styles) pill(text string) string {
	return lipgloss.NewStyle().Foreground(color(s.T.Background)).Background(color(s.T.Accent)).Bold(true).Render(" " + text + " ")
}
func (s Styles) pillMuted(text string) string {
	return lipgloss.NewStyle().Foreground(color(s.T.Muted)).Background(color(s.T.Elevated)).Render(" " + text + " ")
}

// topBar renders a one-line bar with left and right content separated by
// background-colored space.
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
	return s.screenLine(" "+left+strings.Repeat(" ", gap)+right+" ", width)
}

// option renders a menu row of exactly width cells. Selected enabled rows use
// the accent bar; disabled rows are muted and cannot be activated.
func (s Styles) option(label string, selected, enabled bool, width int) string {
	if width < 4 {
		return truncate(label, width)
	}
	if selected && enabled {
		return s.selected(fit("> "+label, width))
	}
	if selected {
		return lipgloss.NewStyle().Foreground(color(s.T.Warning)).Background(color(s.T.Elevated)).Bold(true).Render(fit("> "+label, width))
	}
	if !enabled {
		return s.muted().Render(fit("  "+label, width))
	}
	return fit("  "+label, width)
}

func (s Styles) key(key string) string {
	return lipgloss.NewStyle().Foreground(color(s.T.Text)).Background(color(s.T.Elevated)).Bold(true).Render(" " + key + " ")
}
func (s Styles) path(text string) string {
	return lipgloss.NewStyle().Foreground(color(s.T.Accent)).Render(text)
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

func itoa(n int) string { return fmt.Sprintf("%d", n) }
