package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"oldpc2cloud/internal/network"
)

// TestMouseMovementDoesNotDrawPointer makes sure the interface no longer
// overlays a pointer or cursor glyph when the mouse moves.
func TestMouseMovementDoesNotDrawPointer(t *testing.T) {
	env, _ := newTestEnv(t, nil)
	m := seedMain(t, env, nil)
	m.snap = sampleSnapshot()
	before := stripANSI(m.View(100, 30))
	if strings.Contains(before, "●") {
		t.Fatalf("main view unexpectedly contains a pointer glyph:\n%s", before)
	}
	m.Update(tea.MouseMsg{X: 12, Y: 6, Action: tea.MouseActionMotion, Button: tea.MouseButtonNone})
	m.Update(tea.MouseMsg{X: 40, Y: 14, Action: tea.MouseActionMotion, Button: tea.MouseButtonNone})
	after := stripANSI(m.View(100, 30))
	if after != before {
		t.Fatal("mouse movement changed the rendered screen; the pointer overlay is still active")
	}
}

// TestThemeSemanticColorsAndPill verifies the theme contract: themes keep their
// own semantic status colors and pills use the contrast text color.
func TestThemeSemanticColorsAndPill(t *testing.T) {
	dark := newStyles("dark", "blue")
	if dark.T.Danger != "#F87171" || dark.T.Success != "#34D399" || dark.T.Warning != "#FBBF24" {
		t.Fatalf("dark semantic colors = danger %q success %q warning %q", dark.T.Danger, dark.T.Success, dark.T.Warning)
	}
	light := newStyles("light", "amber")
	if light.T.Background != "#FFFFFF" || light.T.Danger != "#DC2626" || light.T.Success != "#15803D" || light.T.Warning != "#B45309" {
		t.Fatalf("light theme = background %q danger %q success %q warning %q", light.T.Background, light.T.Danger, light.T.Success, light.T.Warning)
	}
	for _, st := range []Styles{dark, newStyles("dark", "white"), light, newStyles("light", "white")} {
		want := lipgloss.NewStyle().Foreground(color(st.T.AccentText)).Background(color(st.T.Accent)).Bold(true).Render(" OLDPC2CLOUD ")
		if got := st.pill("OLDPC2CLOUD"); got != want {
			t.Errorf("pill for theme %q accent %q does not use AccentText: got %q want %q", st.T.Name, st.T.Accent, got, want)
		}
	}
}

// TestDashboardRendersAcrossSizes renders the dashboard at narrow, normal and
// very wide sizes and checks that every row keeps the terminal width.
func TestDashboardRendersAcrossSizes(t *testing.T) {
	env, _ := newTestEnv(t, nil)
	m := seedMain(t, env, nil)
	m.snap = sampleSnapshot()
	m.ifaces = []network.Interface{
		{Device: "eth0", Type: "ethernet", State: "connected", IPv4: []string{"192.168.1.50/24"}, Gateway: "192.168.1.1"},
	}
	m.focusContent = true
	m.activeTarget = targetDashboard
	m.dashScroll = 0

	sizes := [][2]int{{60, 18}, {80, 24}, {100, 30}, {140, 40}, {240, 50}}
	for _, size := range sizes {
		w, h := size[0], size[1]
		view := m.View(w, h)
		plain := stripANSI(view)
		for _, want := range []string{"CPU usage", "Memory", "Disk /", "System status", "Network", "Uptime", "Modules"} {
			mustContain(t, plain, want, "dashboard view")
		}
		rows := strings.Split(view, "\n")
		if len(rows) != h {
			t.Errorf("%dx%d: got %d rows, want %d", w, h, len(rows), h)
		}
		for i, row := range rows {
			if got := ansi.StringWidth(row); got != w {
				t.Errorf("%dx%d: row %d width = %d, want %d", w, h, i, got, w)
			}
		}
	}
}
