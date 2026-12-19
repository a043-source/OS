package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/i18n"
	"oldpc2cloud/internal/network"
	"oldpc2cloud/internal/onboarding"
	"oldpc2cloud/internal/system"
)

type obNetStage int

const (
	netChoose obNetStage = iota
	netEthSelect
	netEthMode
	netEthForm
	netWifiSelect
	netWifiList
	netWifiPassword
)

type obOverlay int

const (
	overlayNone obOverlay = iota
	overlayTimezone
)

type obTickMsg time.Time

type obNetDevicesMsg struct {
	eth  []network.Interface
	wifi []network.Interface
	diag *network.WifiDiagnostic
	err  error
}

type obNetApplyResultMsg struct {
	mode string
	err  error
}

type obWifiScanResultMsg struct {
	device string
	nets   []network.WifiNetwork
	err    error
}

type onboardingFinishedMsg struct {
	cfg   *config.Config
	state onboarding.State
	err   error
}

// OnboardingModel is the first-boot setup wizard.
type OnboardingModel struct {
	env    Env
	cfg    *config.Config
	state  *onboarding.State
	styles Styles
	step   int

	width, height int
	frame         int
	initCmd       tea.Cmd
	stepErr       string

	langIdx int
	kbIdx   int

	// Network step
	netStage   obNetStage
	netFocus   int
	netLoading bool
	netBusy    bool
	netBusyMsg string
	netErr     string
	ethIfaces  []network.Interface
	wifiIfaces []network.Interface
	ethIface   string
	ethMode    int // 0 DHCP, 1 static
	ethFocus   int
	ethAddr    textinput.Model
	ethGateway textinput.Model
	ethDNS     textinput.Model
	wifiDevice string
	wifiNets   []network.WifiNetwork
	wifiSel    int
	wifiOffset int
	wifiScan   bool
	wifiPass   textinput.Model
	wifiTarget network.WifiNetwork
	wifiDiag   *network.WifiDiagnostic

	// Server step
	serverFocus int
	hostInput   textinput.Model
	tzPickIdx   int
	tzOffset    int
	overlay     obOverlay

	// Admin step
	adminFocus    int
	adminUser     textinput.Model
	adminPass     textinput.Model
	adminConfirm  textinput.Model
	adminPassword string // kept in memory only until completion succeeds
	adminErr      string
	adminNote     string

	// Completion
	completing     bool
	completeErr    string
	completeScroll int

	mouse mouseState
}

func newOnboardingModel(env Env, cfg *config.Config, state *onboarding.State) *OnboardingModel {
	if cfg == nil {
		cfg = config.Default()
	}
	if state == nil {
		state = onboarding.NewState()
	}
	m := &OnboardingModel{
		env:    env,
		cfg:    cfg,
		state:  state,
		styles: newStyles(cfg.Interface.Theme, cfg.Interface.Accent),
		width:  100,
		height: 30,
	}
	m.step = onboarding.ResumeStep(state)
	if !state.Completed {
		m.state.Step = m.step
	}
	m.initInputs()
	m.initCmd = m.setupStep(m.step)
	return m
}

// Init returns the initial command (device detection when resuming at network).
func (m *OnboardingModel) Init() tea.Cmd {
	return tea.Batch(m.initCmd, m.idleTick())
}

// obIdleTickMsg drives gentle idle animations in the wizard (selection
// markers and Wi-Fi signal glyphs).
type obIdleTickMsg time.Time

// idleTick schedules the next idle animation tick for the wizard.
func (m *OnboardingModel) idleTick() tea.Cmd {
	if m.cfg == nil || !m.cfg.Interface.Animations {
		return nil
	}
	return tea.Tick(600*time.Millisecond, func(time.Time) tea.Msg { return obIdleTickMsg(time.Now()) })
}

func (m *OnboardingModel) newInput(placeholder string, limit int, hidden bool) textinput.Model {
	ti := textinput.New()
	ti.Prompt = ""
	ti.Placeholder = placeholder
	ti.CharLimit = limit
	ti.Width = 40
	ti.PromptStyle = lipgloss.NewStyle()
	ti.TextStyle = lipgloss.NewStyle().Foreground(color(m.styles.T.Text))
	ti.PlaceholderStyle = lipgloss.NewStyle().Foreground(color(m.styles.T.Muted))
	ti.Cursor.Style = lipgloss.NewStyle().Foreground(color(m.styles.T.Accent))
	if hidden {
		ti.EchoMode = textinput.EchoPassword
		ti.EchoCharacter = '*'
	}
	return ti
}

func (m *OnboardingModel) initInputs() {
	m.ethAddr = m.newInput("192.168.1.50/24", 43, false)
	m.ethGateway = m.newInput("192.168.1.1 (optional)", 15, false)
	m.ethDNS = m.newInput("9.9.9.9, 1.1.1.1", 96, false)
	m.wifiPass = m.newInput("Wi-Fi password", 63, true)
	m.hostInput = m.newInput("oldpc-server", 63, false)
	m.adminUser = m.newInput("administrator name", 32, false)
	m.adminPass = m.newInput("at least 8 characters", 128, true)
	m.adminConfirm = m.newInput("repeat password", 128, true)
	m.resizeInputs()
}

func (m *OnboardingModel) resizeInputs() {
	w := m.width - 38
	if w < 16 {
		w = 16
	}
	if w > 44 {
		w = 44
	}
	for _, ti := range []*textinput.Model{
		&m.ethAddr, &m.ethGateway, &m.ethDNS, &m.wifiPass, &m.hostInput,
		&m.adminUser, &m.adminPass, &m.adminConfirm,
	} {
		ti.Width = w
	}
}

func (m *OnboardingModel) lang() string {
	if m.state == nil {
		return i18n.English
	}
	return i18n.Normalize(m.state.Language)
}

func (m *OnboardingModel) anyBusy() bool {
	return m.netLoading || m.netBusy || m.wifiScan || m.completing
}

func (m *OnboardingModel) busyTick() tea.Cmd {
	if !m.anyBusy() {
		return nil
	}
	return tea.Tick(140*time.Millisecond, func(time.Time) tea.Msg { return obTickMsg(time.Now()) })
}

func (m *OnboardingModel) withBusy(cmd tea.Cmd) tea.Cmd {
	tick := m.busyTick()
	if cmd == nil {
		return tick
	}
	if tick == nil {
		return cmd
	}
	return tea.Batch(cmd, tick)
}

func (m *OnboardingModel) saveProgress() error {
	return onboarding.Save(m.env.Paths.OnboardingFile(), m.state)
}

// goToStep persists the new step and prepares its state. On a persist error the
// wizard stays on the current step and shows the error.
func (m *OnboardingModel) goToStep(step int) tea.Cmd {
	prev := m.state.Step
	m.state.Step = step
	if err := m.saveProgress(); err != nil {
		m.state.Step = prev
		if m.step == onboarding.StepNetwork {
			m.netErr = i18n.T(m.lang(), "Could not save setup progress: ", "Fortschritt konnte nicht gespeichert werden: ") + err.Error()
		} else {
			m.stepErr = i18n.T(m.lang(), "Could not save setup progress: ", "Fortschritt konnte nicht gespeichert werden: ") + err.Error()
		}
		return nil
	}
	m.step = step
	m.stepErr = ""
	m.netErr = ""
	return m.setupStep(step)
}

func indexOf(list []string, value string) int {
	for i, v := range list {
		if v == value {
			return i
		}
	}
	return 0
}

func keyboardIndex(code string) int {
	for i, l := range config.KeyboardLayouts {
		if l.Code == code {
			return i
		}
	}
	return 0
}

// setupStep initializes transient fields for a step and returns any load cmd.
func (m *OnboardingModel) setupStep(step int) tea.Cmd {
	m.overlay = overlayNone
	m.netErr = ""
	m.stepErr = ""
	switch step {
	case onboarding.StepLanguage:
		m.langIdx = indexOf(config.Languages, m.state.Language)
	case onboarding.StepKeyboard:
		m.kbIdx = keyboardIndex(m.state.KeyboardLayout)
	case onboarding.StepNetwork:
		m.wifiPass.Placeholder = i18n.T(m.lang(), "Wi-Fi password", "WLAN-Passwort")
		m.ethGateway.Placeholder = i18n.T(m.lang(), "192.168.1.1 (optional)", "192.168.1.1 (optional)")
		m.netStage = netChoose
		m.netFocus = 0
		m.ethIfaces = nil
		m.wifiIfaces = nil
		m.ethIface = ""
		m.wifiDevice = ""
		m.wifiNets = nil
		m.wifiDiag = nil
		m.netErr = ""
		m.blurAll()
		m.netLoading = true
		return m.withBusy(m.loadNetDevicesCmd())
	case onboarding.StepServer:
		m.serverFocus = 0
		m.hostInput.SetValue(m.state.Hostname)
		m.hostInput.CursorEnd()
		m.overlay = overlayNone
		m.blurAll()
		m.hostInput.Focus()
	case onboarding.StepAdmin:
		m.adminUser.Placeholder = i18n.T(m.lang(), "administrator name", "Administratorname")
		m.adminPass.Placeholder = i18n.T(m.lang(), "at least 8 characters", "mindestens 8 Zeichen")
		m.adminConfirm.Placeholder = i18n.T(m.lang(), "repeat password", "Passwort wiederholen")
		m.adminFocus = 0
		m.adminErr = ""
		m.adminPassword = ""
		m.adminUser.SetValue(m.state.AdminUsername)
		m.adminUser.CursorEnd()
		m.adminPass.SetValue("")
		m.adminConfirm.SetValue("")
		m.blurAll()
		m.adminUser.Focus()
		if m.state.AdminUsername != "" && !m.state.AdminCreated {
			m.adminNote = i18n.T(m.lang(),
				"For security, enter the password again. Passwords are never saved in setup progress.",
				"Aus Sicherheitsgründen gib das Passwort erneut ein. Passwörter werden nie im Einrichtungsfortschritt gespeichert.")
		} else {
			m.adminNote = ""
		}
	case onboarding.StepComplete:
		m.completeErr = ""
		m.completing = false
		m.completeScroll = 0
		m.blurAll()
	}
	return nil
}

// preferredEthMode returns the initial Ethernet addressing mode selected in
// Settings (network.dhcp).
func (m *OnboardingModel) preferredEthMode() int {
	if m.cfg != nil && !m.cfg.Network.DHCP {
		return 1
	}
	return 0
}

func (m *OnboardingModel) blurAll() {
	for _, ti := range []*textinput.Model{
		&m.ethAddr, &m.ethGateway, &m.ethDNS, &m.wifiPass, &m.hostInput,
		&m.adminUser, &m.adminPass, &m.adminConfirm,
	} {
		ti.Blur()
	}
}

// ---------- network commands ----------

func (m *OnboardingModel) loadNetDevicesCmd() tea.Cmd {
	svc := m.env.Network
	return func() tea.Msg {
		if svc == nil {
			return obNetDevicesMsg{err: errors.New("network service is not available")}
		}
		ctx := context.Background()
		diag := svc.PrepareWifi(ctx)
		all, err := svc.Interfaces(ctx)
		if err != nil {
			return obNetDevicesMsg{diag: &diag, err: err}
		}
		var eth, wifi []network.Interface
		for _, iface := range all {
			switch iface.Type {
			case "ethernet":
				eth = append(eth, iface)
			case "wifi":
				wifi = append(wifi, iface)
			}
		}
		return obNetDevicesMsg{eth: eth, wifi: wifi, diag: &diag}
	}
}

func (m *OnboardingModel) scanWifiCmd(device string) tea.Cmd {
	svc := m.env.Network
	return func() tea.Msg {
		if svc == nil {
			return obWifiScanResultMsg{device: device, err: errors.New("network service is not available")}
		}
		nets, err := svc.ScanWifi(context.Background(), device)
		return obWifiScanResultMsg{device: device, nets: nets, err: err}
	}
}

func (m *OnboardingModel) applyNetCmd(mode string, action func(ctx context.Context) error, url string) tea.Cmd {
	svc := m.env.Network
	return func() tea.Msg {
		if svc == nil {
			return obNetApplyResultMsg{mode: mode, err: errors.New("network service is not available")}
		}
		ctx := context.Background()
		if err := action(ctx); err != nil {
			return obNetApplyResultMsg{mode: mode, err: err}
		}
		if err := svc.VerifyConnectivity(ctx, url); err != nil {
			return obNetApplyResultMsg{mode: mode, err: err}
		}
		return obNetApplyResultMsg{mode: mode}
	}
}

func (m *OnboardingModel) startEthernet(mode string, cfg network.IPv4Config) tea.Cmd {
	svc := m.env.Network
	device := m.ethIface
	netMode := "ethernet-dhcp"
	if mode == network.ModeStatic {
		netMode = "ethernet-static"
	}
	url := m.cfg.Network.ConnectivityCheckURL
	m.netBusy = true
	m.netBusyMsg = i18n.T(m.lang(), "Applying network settings and verifying connectivity...", "Netzwerkeinstellungen werden angewendet und Verbindung geprüft...")
	m.netErr = ""
	cmd := m.applyNetCmd(netMode, func(ctx context.Context) error {
		return svc.ConfigureEthernet(ctx, device, mode, cfg)
	}, url)
	return m.withBusy(cmd)
}

func (m *OnboardingModel) startWifiConnect(net network.WifiNetwork, password string) tea.Cmd {
	svc := m.env.Network
	device := m.wifiDevice
	url := m.cfg.Network.ConnectivityCheckURL
	m.netBusy = true
	m.netBusyMsg = i18n.T(m.lang(), "Joining Wi-Fi and verifying internet access...", "WLAN wird verbunden und Internetzugang geprüft...")
	m.netErr = ""
	cmd := m.applyNetCmd("wifi", func(ctx context.Context) error {
		return svc.ConnectWifi(ctx, device, net.SSID, net.Security, password)
	}, url)
	return m.withBusy(cmd)
}

// ---------- Update ----------

func (m *OnboardingModel) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		if m.width < 20 {
			m.width = 20
		}
		if m.height < 10 {
			m.height = 10
		}
		m.resizeInputs()
		return nil
	case tea.MouseMsg:
		return m.updateOnboardingMouse(msg)
	case obIdleTickMsg:
		m.frame++
		return m.idleTick()
	case obTickMsg:
		if m.anyBusy() {
			m.frame++
			return m.busyTick()
		}
		return nil
	case obNetDevicesMsg:
		if m.step != onboarding.StepNetwork {
			return nil
		}
		m.netLoading = false
		m.ethIfaces = msg.eth
		m.wifiIfaces = msg.wifi
		m.wifiDiag = msg.diag
		if msg.err != nil {
			m.netErr = msg.err.Error()
		}
		return nil
	case obNetApplyResultMsg:
		m.netBusy = false
		if m.step != onboarding.StepNetwork {
			return nil
		}
		if msg.err != nil {
			m.netErr = msg.err.Error()
			return nil
		}
		m.state.NetworkMode = msg.mode
		m.state.NetworkSkipped = false
		m.cfg.Network.DHCP = msg.mode != "ethernet-static"
		return m.goToStep(onboarding.StepServer)
	case obWifiScanResultMsg:
		m.wifiScan = false
		if m.step != onboarding.StepNetwork {
			return nil
		}
		if msg.err != nil {
			m.wifiNets = nil
			m.wifiSel = 0
			m.netErr = msg.err.Error()
			return nil
		}
		m.wifiNets = msg.nets
		m.wifiSel = 0
		m.wifiOffset = 0
		m.netErr = ""
		return nil
	case onboardingFinishedMsg:
		m.completing = false
		if msg.err == nil {
			return nil
		}
		if msg.state.Version != 0 {
			m.state = &msg.state
		}
		m.completeErr = msg.err.Error()
		// Bring the error and retry hint into view on small terminals.
		m.completeScroll = 1 << 30
		return nil
	case tea.KeyMsg:
		if m.anyBusy() {
			return nil
		}
		return m.updateKey(msg)
	}
	return nil
}

func (m *OnboardingModel) updateKey(msg tea.KeyMsg) tea.Cmd {
	key := msg.String()
	switch m.step {
	case onboarding.StepWelcome:
		if key == "enter" {
			return m.goToStep(onboarding.StepLanguage)
		}
	case onboarding.StepLanguage:
		return m.updateLanguageKey(key)
	case onboarding.StepKeyboard:
		return m.updateKeyboardKey(key)
	case onboarding.StepNetwork:
		return m.updateNetworkKey(msg)
	case onboarding.StepServer:
		return m.updateServerKey(msg)
	case onboarding.StepAdmin:
		return m.updateAdminKey(msg)
	case onboarding.StepComplete:
		return m.updateCompleteKey(key)
	}
	return nil
}

func (m *OnboardingModel) updateLanguageKey(key string) tea.Cmd {
	switch key {
	case "up", "k":
		if m.langIdx > 0 {
			m.langIdx--
		}
	case "down", "j":
		if m.langIdx < len(config.Languages)-1 {
			m.langIdx++
		}
	case "enter":
		m.state.Language = config.Languages[m.langIdx]
		m.cfg.System.Language = m.state.Language
		return m.goToStep(onboarding.StepKeyboard)
	case "esc":
		return m.goToStep(onboarding.StepWelcome)
	}
	return nil
}

func (m *OnboardingModel) updateKeyboardKey(key string) tea.Cmd {
	switch key {
	case "up", "k":
		if m.kbIdx > 0 {
			m.kbIdx--
		}
	case "down", "j":
		if m.kbIdx < len(config.KeyboardLayouts)-1 {
			m.kbIdx++
		}
	case "enter":
		m.state.KeyboardLayout = config.KeyboardLayouts[m.kbIdx].Code
		return m.goToStep(onboarding.StepNetwork)
	case "esc":
		return m.goToStep(onboarding.StepLanguage)
	}
	return nil
}

func (m *OnboardingModel) updateNetworkKey(msg tea.KeyMsg) tea.Cmd {
	key := msg.String()
	switch m.netStage {
	case netChoose:
		switch key {
		case "up", "k":
			if m.netFocus > 0 {
				m.netFocus--
				m.netErr = ""
			}
		case "down", "j":
			if m.netFocus < 2 {
				m.netFocus++
				m.netErr = ""
			}
		case "enter":
			switch m.netFocus {
			case 0:
				if len(m.ethIfaces) == 0 {
					m.netErr = i18n.T(m.lang(), "No Ethernet adapter was detected.", "Kein Ethernet-Adapter gefunden.")
					return nil
				}
				m.netErr = ""
				if len(m.ethIfaces) == 1 {
					m.ethIface = m.ethIfaces[0].Device
					m.ethMode = m.preferredEthMode()
					m.netStage = netEthMode
					return nil
				}
				m.ethIface = m.ethIfaces[0].Device
				m.netFocus = 0
				m.netStage = netEthSelect
			case 1:
				if len(m.wifiIfaces) == 0 {
					m.netErr = i18n.T(m.lang(), "No Wi-Fi adapter was detected.", "Kein WLAN-Adapter gefunden.")
					return nil
				}
				m.netErr = ""
				if len(m.wifiIfaces) == 1 {
					m.wifiDevice = m.wifiIfaces[0].Device
					return m.beginWifiScan()
				}
				m.wifiDevice = m.wifiIfaces[0].Device
				m.netFocus = 0
				m.netStage = netWifiSelect
			case 2:
				m.state.NetworkMode = "skipped"
				m.state.NetworkSkipped = true
				m.netErr = ""
				return m.goToStep(onboarding.StepServer)
			}
		case "esc":
			return m.goToStep(onboarding.StepKeyboard)
		}
	case netEthSelect:
		switch key {
		case "up", "k":
			if m.netFocus > 0 {
				m.netFocus--
			}
		case "down", "j":
			if m.netFocus < len(m.ethIfaces)-1 {
				m.netFocus++
			}
		case "enter":
			if m.netFocus >= 0 && m.netFocus < len(m.ethIfaces) {
				m.ethIface = m.ethIfaces[m.netFocus].Device
				m.ethMode = m.preferredEthMode()
				m.netStage = netEthMode
				m.netErr = ""
			}
		case "esc":
			m.netStage = netChoose
			m.netErr = ""
		}
	case netEthMode:
		switch key {
		case "up", "k":
			if m.ethMode > 0 {
				m.ethMode--
				m.netErr = ""
			}
		case "down", "j":
			if m.ethMode < 1 {
				m.ethMode++
				m.netErr = ""
			}
		case "enter":
			if m.ethMode == 0 {
				return m.startEthernet(network.ModeDHCP, network.IPv4Config{})
			}
			m.ethAddr.SetValue("")
			m.ethGateway.SetValue("")
			m.ethDNS.SetValue(strings.Join(m.cfg.Network.DNS, ", "))
			m.ethFocus = 0
			m.focusEth(0)
			m.netErr = ""
			m.netStage = netEthForm
		case "esc":
			m.netErr = ""
			if len(m.ethIfaces) > 1 {
				m.netStage = netEthSelect
				m.netFocus = 0
			} else {
				m.netStage = netChoose
				m.netFocus = 0
			}
		}
	case netEthForm:
		return m.updateEthFormKey(msg)
	case netWifiSelect:
		switch key {
		case "up", "k":
			if m.netFocus > 0 {
				m.netFocus--
			}
		case "down", "j":
			if m.netFocus < len(m.wifiIfaces)-1 {
				m.netFocus++
			}
		case "enter":
			if m.netFocus >= 0 && m.netFocus < len(m.wifiIfaces) {
				m.wifiDevice = m.wifiIfaces[m.netFocus].Device
				return m.beginWifiScan()
			}
		case "esc":
			m.netStage = netChoose
			m.netFocus = 0
			m.netErr = ""
		}
	case netWifiList:
		total := len(m.wifiNets) + 1 // last row is "Scan again"
		switch key {
		case "up", "k":
			if m.wifiSel > 0 {
				m.wifiSel--
				m.netErr = ""
			}
		case "down", "j":
			if m.wifiSel < total-1 {
				m.wifiSel++
				m.netErr = ""
			}
		case "enter":
			if len(m.wifiNets) == 0 || m.wifiSel >= len(m.wifiNets) {
				return m.beginWifiScan()
			}
			net := m.wifiNets[m.wifiSel]
			if !net.Supported() {
				m.netErr = i18n.T(m.lang(),
					"This Wi-Fi security type is not supported yet. Use WPA/WPA2/WPA3 personal or an open network.",
					"Dieser WLAN-Sicherheitstyp wird noch nicht unterstützt. Nutze WPA/WPA2/WPA3 Personal oder ein offenes Netzwerk.")
				return nil
			}
			if net.Secured() {
				m.wifiTarget = net
				m.wifiPass.SetValue("")
				m.wifiPass.Focus()
				m.netErr = ""
				m.netStage = netWifiPassword
				return nil
			}
			return m.startWifiConnect(net, "")
		case "esc":
			m.netStage = netChoose
			m.netFocus = 0
			m.netErr = ""
			m.wifiNets = nil
		}
	case netWifiPassword:
		switch key {
		case "enter":
			pw := m.wifiPass.Value()
			if err := network.ValidateWifiCredentials(m.wifiTarget.SSID, m.wifiTarget.Security, pw); err != nil {
				m.netErr = err.Error()
				return nil
			}
			m.wifiPass.Blur()
			return m.startWifiConnect(m.wifiTarget, pw)
		case "esc":
			m.wifiPass.Blur()
			m.wifiPass.SetValue("")
			m.netStage = netWifiList
			m.netErr = ""
		default:
			var cmd tea.Cmd
			m.wifiPass, cmd = m.wifiPass.Update(msg)
			return cmd
		}
	}
	return nil
}

func (m *OnboardingModel) beginWifiScan() tea.Cmd {
	device := m.wifiDevice
	m.netStage = netWifiList
	m.wifiScan = true
	m.wifiNets = nil
	m.wifiSel = 0
	m.wifiOffset = 0
	m.netErr = ""
	return m.withBusy(m.scanWifiCmd(device))
}

func (m *OnboardingModel) focusEth(i int) {
	m.ethAddr.Blur()
	m.ethGateway.Blur()
	m.ethDNS.Blur()
	switch i {
	case 0:
		m.ethAddr.Focus()
	case 1:
		m.ethGateway.Focus()
	case 2:
		m.ethDNS.Focus()
	}
}

func (m *OnboardingModel) moveEthFocus(delta int) {
	next := m.ethFocus + delta
	if next < 0 {
		next = 0
	}
	if next > 2 {
		next = 2
	}
	if next != m.ethFocus {
		m.ethFocus = next
		m.focusEth(next)
		m.netErr = ""
	}
}

func (m *OnboardingModel) updateEthFormKey(msg tea.KeyMsg) tea.Cmd {
	key := msg.String()
	switch key {
	case "up", "shift+tab":
		m.moveEthFocus(-1)
		return nil
	case "down", "tab":
		m.moveEthFocus(1)
		return nil
	case "esc":
		m.blurAll()
		m.netStage = netEthMode
		m.netErr = ""
		return nil
	case "enter":
		if m.ethFocus < 2 {
			m.moveEthFocus(1)
			return nil
		}
		dnsParts := strings.Split(m.ethDNS.Value(), ",")
		var dns []string
		for _, part := range dnsParts {
			part = strings.TrimSpace(part)
			if part != "" {
				dns = append(dns, part)
			}
		}
		normalized, err := network.ValidateStaticConfig(network.IPv4Config{
			Address: m.ethAddr.Value(),
			Gateway: m.ethGateway.Value(),
			DNS:     dns,
		})
		if err != nil {
			m.netErr = err.Error()
			return nil
		}
		m.blurAll()
		return m.startEthernet(network.ModeStatic, normalized)
	}
	var cmd tea.Cmd
	switch m.ethFocus {
	case 0:
		m.ethAddr, cmd = m.ethAddr.Update(msg)
	case 1:
		m.ethGateway, cmd = m.ethGateway.Update(msg)
	case 2:
		m.ethDNS, cmd = m.ethDNS.Update(msg)
	}
	return cmd
}

// ---------- server step ----------

func (m *OnboardingModel) updateServerKey(msg tea.KeyMsg) tea.Cmd {
	key := msg.String()
	if m.overlay == overlayTimezone {
		switch key {
		case "up", "k":
			if m.tzPickIdx > 0 {
				m.tzPickIdx--
			}
		case "down", "j":
			if m.tzPickIdx < len(config.Timezones)-1 {
				m.tzPickIdx++
			}
		case "enter":
			m.state.Timezone = config.Timezones[m.tzPickIdx]
			m.overlay = overlayNone
			m.stepErr = ""
		case "esc":
			m.overlay = overlayNone
		}
		return nil
	}
	switch key {
	case "up", "shift+tab":
		if m.serverFocus > 0 {
			m.hostInput.Blur()
			m.serverFocus--
			m.stepErr = ""
			if m.serverFocus == 0 {
				m.hostInput.Focus()
			}
		}
		return nil
	case "down", "tab":
		if m.serverFocus < 4 {
			m.hostInput.Blur()
			m.serverFocus++
			m.stepErr = ""
			if m.serverFocus == 0 {
				m.hostInput.Focus()
				m.hostInput.CursorEnd()
			}
		}
		return nil
	case "esc":
		m.hostInput.Blur()
		return m.goToStep(onboarding.StepNetwork)
	case "enter":
		switch m.serverFocus {
		case 0:
			host := strings.TrimSpace(m.hostInput.Value())
			if !config.ValidHostname(host) {
				m.stepErr = i18n.T(m.lang(),
					"Hostname must be 1-63 lowercase letters, digits or hyphens, and must not start or end with a hyphen.",
					"Der Hostname muss aus 1-63 Kleinbuchstaben, Ziffern oder Bindestrichen bestehen und darf nicht mit einem Bindestrich beginnen oder enden.")
				return nil
			}
			m.hostInput.SetValue(host)
			m.state.Hostname = host
			m.hostInput.Blur()
			m.serverFocus = 1
			m.stepErr = ""
		case 1:
			m.tzPickIdx = indexOf(config.Timezones, m.state.Timezone)
			m.tzOffset = 0
			m.overlay = overlayTimezone
			m.stepErr = ""
		case 2:
			m.state.StartOnBoot = !m.state.StartOnBoot
		case 3:
			m.state.SSHEnabled = !m.state.SSHEnabled
		case 4:
			host := strings.TrimSpace(m.hostInput.Value())
			if !config.ValidHostname(host) {
				m.serverFocus = 0
				m.hostInput.Focus()
				m.stepErr = i18n.T(m.lang(),
					"Hostname must be 1-63 lowercase letters, digits or hyphens, and must not start or end with a hyphen.",
					"Der Hostname muss aus 1-63 Kleinbuchstaben, Ziffern oder Bindestrichen bestehen und darf nicht mit einem Bindestrich beginnen oder enden.")
				return nil
			}
			m.state.Hostname = host
			m.hostInput.Blur()
			return m.goToStep(onboarding.StepAdmin)
		}
		return nil
	}
	if m.serverFocus == 0 {
		var cmd tea.Cmd
		m.hostInput, cmd = m.hostInput.Update(msg)
		return cmd
	}
	return nil
}

// ---------- admin step ----------

func (m *OnboardingModel) focusAdmin(i int) {
	m.adminUser.Blur()
	m.adminPass.Blur()
	m.adminConfirm.Blur()
	switch i {
	case 0:
		m.adminUser.Focus()
	case 1:
		m.adminPass.Focus()
	case 2:
		m.adminConfirm.Focus()
	}
}

func (m *OnboardingModel) moveAdminFocus(delta int) {
	next := m.adminFocus + delta
	if next < 0 {
		next = 0
	}
	if next > 2 {
		next = 2
	}
	if next != m.adminFocus {
		m.adminFocus = next
		m.focusAdmin(next)
		m.adminErr = ""
	}
}

func (m *OnboardingModel) updateAdminKey(msg tea.KeyMsg) tea.Cmd {
	key := msg.String()
	switch key {
	case "up", "shift+tab":
		m.moveAdminFocus(-1)
		return nil
	case "down", "tab":
		m.moveAdminFocus(1)
		return nil
	case "esc":
		m.blurAll()
		u := strings.TrimSpace(m.adminUser.Value())
		if system.ValidAdminUsername(u) == nil {
			m.state.AdminUsername = u
		}
		return m.goToStep(onboarding.StepServer)
	case "enter":
		if m.adminFocus < 2 {
			m.moveAdminFocus(1)
			return nil
		}
		return m.submitAdmin()
	}
	var cmd tea.Cmd
	switch m.adminFocus {
	case 0:
		m.adminUser, cmd = m.adminUser.Update(msg)
	case 1:
		m.adminPass, cmd = m.adminPass.Update(msg)
	case 2:
		m.adminConfirm, cmd = m.adminConfirm.Update(msg)
	}
	return cmd
}

func (m *OnboardingModel) submitAdmin() tea.Cmd {
	lang := m.lang()
	username := strings.TrimSpace(m.adminUser.Value())
	password := m.adminPass.Value()
	confirm := m.adminConfirm.Value()
	switch {
	case system.ValidAdminUsername(username) != nil:
		m.adminErr = i18n.T(lang,
			"Use 1-32 lowercase letters, digits, underscores or hyphens, starting with a letter or underscore. System names such as root are not allowed.",
			"Nutze 1-32 Kleinbuchstaben, Ziffern, Unterstriche oder Bindestriche, beginnend mit einem Buchstaben oder Unterstrich. Systemnamen wie root sind nicht erlaubt.")
		return nil
	case system.ValidateAdminPassword(username, password) != nil:
		m.adminErr = i18n.T(lang,
			"Use a password with at least 8 characters, including at least one letter and one digit.",
			"Nutze ein Passwort mit mindestens 8 Zeichen, darunter mindestens ein Buchstabe und eine Ziffer.")
		return nil
	case password != confirm:
		m.adminErr = i18n.T(lang, "The passwords do not match.", "Die Passwörter stimmen nicht überein.")
		return nil
	}
	m.adminErr = ""
	m.adminNote = ""
	m.state.AdminUsername = username
	m.state.AdminCreated = false
	m.adminPassword = password
	// Remove the password from the live text inputs; it stays only in memory
	// until setup finishes and is never persisted.
	m.adminPass.SetValue("")
	m.adminConfirm.SetValue("")
	m.blurAll()
	return m.goToStep(onboarding.StepComplete)
}

// ---------- completion ----------

func (m *OnboardingModel) updateCompleteKey(key string) tea.Cmd {
	if m.completeErr != "" {
		switch key {
		case "up", "k":
			if m.completeScroll > 0 {
				m.completeScroll--
			}
			return nil
		case "down", "j":
			m.completeScroll++
			return nil
		case "pgup":
			m.completeScroll -= 6
			if m.completeScroll < 0 {
				m.completeScroll = 0
			}
			return nil
		case "pgdown":
			m.completeScroll += 6
			return nil
		case "home":
			m.completeScroll = 0
			return nil
		case "end":
			m.completeScroll = 1 << 30
			return nil
		}
	}
	switch key {
	case "enter":
		if m.completing {
			return nil
		}
		m.completing = true
		m.completeErr = ""
		return m.withBusy(m.finishCmd())
	case "esc":
		if m.state.AdminCreated {
			m.completeErr = i18n.T(m.lang(),
				"The administrator account has already been created. Press Enter to finish setup.",
				"Das Administratorkonto wurde bereits angelegt. Drücke Eingabe, um die Einrichtung abzuschließen.")
			return nil
		}
		m.adminPassword = ""
		return m.goToStep(onboarding.StepAdmin)
	}
	return nil
}

func (m *OnboardingModel) buildFinalConfig() *config.Config {
	cfg := m.cfg.Clone()
	cfg.System.Language = i18n.Normalize(m.state.Language)
	cfg.System.KeyboardLayout = m.state.KeyboardLayout
	cfg.System.Hostname = m.state.Hostname
	cfg.System.Timezone = m.state.Timezone
	cfg.Boot.StartOnBoot = m.state.StartOnBoot
	cfg.Security.SSHEnabled = m.state.SSHEnabled
	return cfg
}

func (m *OnboardingModel) finishCmd() tea.Cmd {
	env := m.env
	cfgCopy := m.buildFinalConfig()
	progress := *m.state
	password := m.adminPassword
	progressCopy := func() onboarding.State { return progress }
	return func() tea.Msg {
		ctx := context.Background()
		// 1. Validate and save the central configuration.
		if err := config.Save(env.Paths.ConfigFile(), cfgCopy); err != nil {
			return onboardingFinishedMsg{state: progressCopy(), err: fmt.Errorf("save configuration: %w", err)}
		}
		// 2. Apply host identity and service settings.
		if env.System != nil {
			if err := env.System.ApplyOnboarding(ctx, cfgCopy); err != nil {
				return onboardingFinishedMsg{state: progressCopy(), err: err}
			}
		}
		// 3. Create the real administrator account (idempotent via progress flag).
		if !progress.AdminCreated {
			if env.System == nil {
				return onboardingFinishedMsg{state: progressCopy(), err: errors.New("system service is not available")}
			}
			if err := env.System.CreateAdmin(ctx, progress.AdminUsername, password); err != nil {
				return onboardingFinishedMsg{state: progressCopy(), err: err}
			}
			progress.AdminCreated = true
			if err := onboarding.Save(env.Paths.OnboardingFile(), &progress); err != nil {
				return onboardingFinishedMsg{state: progressCopy(), err: fmt.Errorf("administrator created, but progress could not be saved: %w", err)}
			}
		}
		// 4. Mark setup complete only after every real operation succeeded.
		progress.MarkCompleted(time.Now())
		if err := onboarding.Save(env.Paths.OnboardingFile(), &progress); err != nil {
			progress.Completed = false
			progress.CompletedAt = ""
			return onboardingFinishedMsg{state: progressCopy(), err: fmt.Errorf("save completed setup state: %w", err)}
		}
		return onboardingFinishedMsg{cfg: cfgCopy, state: progress}
	}
}
