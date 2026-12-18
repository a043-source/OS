package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/i18n"
	"oldpc2cloud/internal/onboarding"
)

type appPhase int

const (
	phaseSplash appPhase = iota
	phaseOnboarding
	phaseMain
	phaseError
)

type splashDoneMsg struct{}
type splashTickMsg struct{}
type startupSoundMsg struct{ err error }

// App is the top-level Bubble Tea model. It owns the startup splash, error
// recovery, onboarding and the main interface.
type App struct {
	env    Env
	width  int
	height int
	phase  appPhase
	styles Styles

	cfg  *config.Config
	ob   *OnboardingModel
	main *MainModel

	splashFrame int

	errKind  string // "config" or "onboarding"
	err      error
	errFocus int
	errNote  string
}

// NewApp creates the application and loads settings from disk.
func NewApp(env Env) *App {
	a := &App{env: env, width: 100, height: 30}
	a.loadAndPrepare()
	return a
}

// loadAndPrepare loads configuration and onboarding progress. Invalid files
// are never overwritten; the app shows an explicit recovery screen instead.
func (a *App) loadAndPrepare() bool {
	cfg, err := config.Load(a.env.Paths.ConfigFile())
	if err != nil {
		a.setError("config", err)
		return false
	}
	state, err := onboarding.Load(a.env.Paths.OnboardingFile())
	if err != nil {
		a.setError("onboarding", err)
		return false
	}
	a.env.applyRuntimeConfig(cfg)
	a.cfg = cfg
	a.styles = newStyles(cfg.Interface.Theme, cfg.Interface.Accent)
	if state.Completed {
		a.ob = nil
		a.main = newMainModel(a.env, cfg)
	} else {
		a.ob = newOnboardingModel(a.env, cfg.Clone(), state)
		a.main = nil
	}
	a.phase = phaseSplash
	a.splashFrame = 0
	a.err = nil
	a.errNote = ""
	return true
}

func (a *App) setError(kind string, err error) {
	a.errKind = kind
	a.err = err
	a.errFocus = 0
	a.errNote = ""
	a.phase = phaseError
	a.styles = newStyles("dark", "white")
	a.ob = nil
	a.main = nil
}

// Init starts the splash timer, startup sound and first animation tick.
func (a *App) Init() tea.Cmd {
	switch a.phase {
	case phaseSplash:
		return a.splashCommands()
	case phaseOnboarding:
		if a.ob != nil {
			return a.ob.Init()
		}
	case phaseMain:
		if a.main != nil {
			return a.main.Init()
		}
	}
	return nil
}

func (a *App) splashCommands() tea.Cmd {
	if a.cfg == nil {
		return nil
	}
	duration := time.Duration(a.cfg.Boot.StartupDelay) * time.Second
	if duration <= 0 {
		// Render the splash briefly even when the delay is zero.
		duration = 150 * time.Millisecond
	}
	cmds := []tea.Cmd{
		tea.Tick(duration, func(time.Time) tea.Msg { return splashDoneMsg{} }),
	}
	if a.cfg.Interface.Animations {
		cmds = append(cmds, a.splashTickCmd())
	}
	if a.cfg.Sound.Enabled && a.cfg.Sound.Startup.Enabled && a.env.Sound != nil {
		soundCfg := a.cfg.Sound
		player := a.env.Sound
		cmds = append(cmds, func() tea.Msg {
			err := player.PlayStartup(context.Background(), &soundCfg)
			return startupSoundMsg{err: err}
		})
	}
	return tea.Batch(cmds...)
}

func (a *App) splashTickCmd() tea.Cmd {
	return tea.Tick(180*time.Millisecond, func(time.Time) tea.Msg { return splashTickMsg{} })
}

func (a *App) enterMain(cfg *config.Config, state *onboarding.State) {
	a.env.applyRuntimeConfig(cfg)
	a.cfg = cfg
	a.styles = newStyles(cfg.Interface.Theme, cfg.Interface.Accent)
	a.ob = nil
	a.main = newMainModel(a.env, cfg)
	a.phase = phaseMain
	attrs := []any{"hostname", cfg.System.Hostname}
	if state != nil {
		attrs = append(attrs, "admin", state.AdminUsername)
	}
	a.env.logger().Info("first-boot onboarding completed", attrs...)
}

// Update implements tea.Model.
func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.width, a.height = msg.Width, msg.Height
		switch a.phase {
		case phaseOnboarding:
			if a.ob != nil {
				return a, a.ob.Update(msg)
			}
		case phaseMain:
			if a.main != nil {
				return a, a.main.Update(msg)
			}
		}
		return a, nil

	case startupSoundMsg:
		if msg.err != nil {
			a.env.logger().Warn("startup sound unavailable; continuing without audio", "error", msg.err.Error())
		} else {
			a.env.logger().Debug("startup sound finished")
		}
		return a, nil

	case splashTickMsg:
		if a.phase == phaseSplash && a.cfg != nil && a.cfg.Interface.Animations {
			a.splashFrame++
			return a, a.splashTickCmd()
		}
		return a, nil

	case splashDoneMsg:
		if a.phase != phaseSplash {
			return a, nil
		}
		if a.ob != nil {
			a.phase = phaseOnboarding
			a.env.logger().Info("showing first-boot onboarding")
			return a, a.ob.Init()
		}
		if a.main != nil {
			a.phase = phaseMain
			a.env.logger().Info("entering main interface")
			return a, a.main.Init()
		}
		return a, nil

	case onboardingFinishedMsg:
		if msg.err == nil && msg.cfg != nil {
			state := msg.state
			a.enterMain(msg.cfg, &state)
			return a, a.main.Init()
		}
		if a.ob != nil {
			return a, a.ob.Update(msg)
		}
		return a, nil

	case tea.KeyMsg:
		key := msg.String()
		if key == "ctrl+c" {
			// In production the interface never exits to a shell. Ctrl+C is only
			// an exit for an alternate-root preview session.
			if a.env.Paths.IsAltRoot() {
				return a, tea.Quit
			}
			return a, nil
		}
		switch a.phase {
		case phaseError:
			return a, a.updateErrorKey(msg)
		case phaseOnboarding:
			if a.ob != nil {
				return a, a.ob.Update(msg)
			}
		case phaseMain:
			if a.main != nil {
				return a, a.main.Update(msg)
			}
		}
		return a, nil
	}

	// Forward asynchronous messages to the active child.
	switch a.phase {
	case phaseOnboarding:
		if a.ob != nil {
			return a, a.ob.Update(msg)
		}
	case phaseMain:
		if a.main != nil {
			return a, a.main.Update(msg)
		}
	}
	return a, nil
}

func (a *App) updateErrorKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "up", "k":
		a.errFocus = 0
	case "down", "j":
		a.errFocus = 1
	case "enter":
		if a.errFocus == 0 {
			return a.retryLoad()
		}
		return a.recoverAndRetry()
	}
	return nil
}

func (a *App) retryLoad() tea.Cmd {
	if !a.loadAndPrepare() {
		return nil
	}
	a.env.logger().Info("configuration loaded after retry")
	return a.Init()
}

func (a *App) recoverAndRetry() tea.Cmd {
	switch a.errKind {
	case "config":
		backup, err := config.Recover(a.env.Paths.ConfigFile())
		if err != nil {
			a.errNote = err.Error()
			return nil
		}
		if err := config.Save(a.env.Paths.ConfigFile(), config.Default()); err != nil {
			a.errNote = err.Error()
			return nil
		}
		a.env.logger().Warn("invalid configuration backed up; defaults restored", "backup", backup)
	case "onboarding":
		backup, err := onboarding.Recover(a.env.Paths.OnboardingFile())
		if err != nil {
			a.errNote = err.Error()
			return nil
		}
		a.env.logger().Warn("invalid onboarding progress backed up; setup restarts", "backup", backup)
	}
	return a.retryLoad()
}

// View implements tea.Model.
func (a *App) View() string {
	w, h := safeSize(a.width, a.height)
	switch a.phase {
	case phaseError:
		return a.viewError(w, h)
	case phaseOnboarding:
		if a.ob != nil {
			return a.ob.View(w, h)
		}
	case phaseMain:
		if a.main != nil {
			return a.main.View(w, h)
		}
	}
	return a.viewSplash(w, h)
}

func (a *App) viewSplash(w, h int) string {
	s := a.styles
	if a.cfg == nil {
		s = newStyles("dark", "white")
	}
	lang := i18n.English
	if a.cfg != nil {
		lang = a.cfg.System.Language
	}
	var logo []string
	if a.cfg != nil && a.cfg.Boot.ShowLogo {
		if art := logoArt(w - 4); art != nil {
			for _, row := range art {
				logo = append(logo, s.accentBold().Render(row))
			}
		}
	}
	if len(logo) == 0 {
		logo = []string{s.accentBold().Render("O L D P C 2 C L O U D")}
	}
	tagline := s.muted().Render(strings.ToUpper(i18n.T(lang, "YOUR HOME SERVER. SIMPLIFIED.", "DEIN HEIMSERVER. GANZ EINFACH.")))

	spinner := "-"
	if a.cfg == nil || a.cfg.Interface.Animations {
		spinner = spinnerFrame(a.splashFrame)
	}
	dots := "..."
	if a.cfg != nil && a.cfg.Interface.Animations {
		dots = strings.Repeat(".", a.splashFrame%4)
	}
	status := s.accentBold().Render("["+spinner+"]") + " " + s.text().Render(i18n.T(lang, "Starting OldPC2Cloud", "OldPC2Cloud wird gestartet")+dots)
	sub := i18n.T(lang, "Preparing your server console", "Server-Konsole wird vorbereitet")
	if a.ob != nil {
		sub = i18n.T(lang, "Preparing first-time setup", "Ersteinrichtung wird vorbereitet")
	} else if a.main != nil {
		host := ""
		if a.cfg != nil {
			host = a.cfg.System.Hostname
		}
		sub = i18n.T(lang, "Loading the console for ", "Konsole wird geladen für ") + host
	}

	block := []string{""}
	block = append(block, logo...)
	block = append(block, "", tagline, "", status, s.muted().Render(sub), "", s.muted().Render("v"+a.env.Version))
	top := (h - len(block)) / 2
	if top < 0 {
		top = 0
	}
	lines := make([]string, 0, h)
	for i := 0; i < h; i++ {
		line := ""
		if i >= top && i-top < len(block) {
			line = block[i-top]
		}
		if line != "" {
			lines = append(lines, s.screenLine(centerANSI(line, w), w))
		} else {
			lines = append(lines, s.screenLine("", w))
		}
	}
	return strings.Join(lines, "\n")
}

func (a *App) viewError(w, h int) string {
	s := a.styles
	boxW := w - 4
	if boxW > 82 {
		boxW = 82
	}
	if boxW < 20 {
		boxW = 20
	}
	textW := boxW - 10
	if textW < 12 {
		textW = 12
	}
	var body []string
	title := "Configuration problem"
	explain := "OldPC2Cloud could not load its configuration. The file on disk was not changed. Fix the file and retry, or let OldPC2Cloud back it up and start from defaults."
	if a.errKind == "onboarding" {
		title = "Setup progress problem"
		explain = "OldPC2Cloud could not read the saved setup progress. Retry, or back up the invalid progress file and start setup again."
	}
	for _, l := range wrapText(explain, textW) {
		body = append(body, s.text().Render(l))
	}
	body = append(body, "")
	errLines := wrapText(errString(a.err), textW)
	if len(errLines) > 6 {
		errLines = append(errLines[:5], "...")
	}
	for _, l := range errLines {
		body = append(body, s.danger().Render(l))
	}
	body = append(body, "")
	optW := boxW - 6
	if optW < 10 {
		optW = 10
	}
	retryLabel := "Retry loading"
	recoverLabel := "Back up the invalid settings file and restore defaults"
	note := "The invalid file is renamed, never deleted, before defaults are written."
	if a.errKind == "onboarding" {
		recoverLabel = "Back up the invalid progress file and start setup again"
		note = "The invalid file is renamed, never deleted. Setup restarts from the welcome screen."
	}
	body = append(body,
		s.option(retryLabel, a.errFocus == 0, true, optW),
		s.option(recoverLabel, a.errFocus == 1, true, optW),
		"",
	)
	for _, l := range wrapText(note, textW) {
		body = append(body, s.muted().Render(l))
	}
	if a.errNote != "" {
		for _, l := range wrapText("Recovery failed: "+a.errNote, textW) {
			body = append(body, s.warning().Render(l))
		}
	}
	body = append(body, "", s.muted().Render("↑↓ Select   Enter Confirm"))
	panel := s.centeredPanel(title, strings.Join(body, "\n"), w, h, boxW)
	return panel
}

func errString(err error) string {
	if err == nil {
		return "unknown error"
	}
	if errors.Is(err, config.ErrInvalidExisting) {
		return fmt.Sprintf("%v", err)
	}
	return err.Error()
}
