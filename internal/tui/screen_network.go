package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"oldpc2cloud/internal/i18n"
	"oldpc2cloud/internal/network"
)

type networkStage int

const (
	netScreenMain networkStage = iota
	netScreenEthSelect
	netScreenEthMode
	netScreenEthForm
	netScreenWifiSelect
	netScreenWifiList
	netScreenWifiPassword
)

type networkScreenState struct {
	stage     networkStage
	ifaces    []network.Interface
	errMsg    string
	notice    string
	busy      bool
	busyMsg   string
	actionIdx int

	focus int

	ethIfaces  []network.Interface
	ethIface   string
	ethMode    int // 0 DHCP, 1 static
	ethFocus   int
	ethAddr    textinput.Model
	ethGateway textinput.Model
	ethDNS     textinput.Model

	wifiIfaces []network.Interface
	wifiDevice string
	wifiNets   []network.WifiNetwork
	wifiTarget network.WifiNetwork
	wifiSel    int
	wifiPass   textinput.Model
	wifiDiag   *network.WifiDiagnostic
	wifiRetry  bool
}

type netTickMsg time.Time
type netLoadedMsg struct {
	ifaces []network.Interface
	diag   *network.WifiDiagnostic
	err    error
}
type netVerifyMsg struct{ err error }
type netEthResultMsg struct {
	ifaces []network.Interface
	err    error
}
type netWifiScanMsg struct {
	device string
	nets   []network.WifiNetwork
	err    error
}
type netWifiResultMsg struct {
	ifaces []network.Interface
	err    error
}

func (m *MainModel) newNetInput(placeholder string, limit int, hidden bool) textinput.Model {
	ti := textinput.New()
	ti.Prompt = ""
	ti.Placeholder = placeholder
	ti.CharLimit = limit
	ti.Width = 32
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

func (m *MainModel) contentInnerWidth() int {
	w := m.width
	if w <= 0 {
		w = 100
	}
	if w >= 72 {
		return w - sidebarWidth(w) - 4
	}
	return w - 2
}

func (m *MainModel) resizeNetworkInputs() {
	iw := m.contentInnerWidth() - 23
	if iw < 14 {
		iw = 14
	}
	if iw > 44 {
		iw = 44
	}
	for _, ti := range []*textinput.Model{&m.net.ethAddr, &m.net.ethGateway, &m.net.ethDNS, &m.net.wifiPass} {
		ti.Width = iw
	}
}

func (m *MainModel) netTickCmd() tea.Cmd {
	return tea.Tick(140*time.Millisecond, func(time.Time) tea.Msg { return netTickMsg(time.Now()) })
}

func (m *MainModel) beginNetBusy(msg string, cmd tea.Cmd) tea.Cmd {
	m.net.busy = true
	m.net.busyMsg = msg
	m.net.errMsg = ""
	m.net.notice = ""
	if cmd == nil {
		return m.netTickCmd()
	}
	return tea.Batch(cmd, m.netTickCmd())
}

func (m *MainModel) initNetworkState() tea.Cmd {
	m.net = networkScreenState{
		stage:      netScreenMain,
		ethAddr:    m.newNetInput("192.168.1.50/24", 43, false),
		ethGateway: m.newNetInput("192.168.1.1 (optional)", 15, false),
		ethDNS:     m.newNetInput("9.9.9.9, 1.1.1.1", 96, false),
		wifiPass:   m.newNetInput("Wi-Fi password", 63, true),
	}
	m.resizeNetworkInputs()
	return m.startIfacesLoad()
}

func (m *MainModel) ifacesLoadCmd() tea.Cmd {
	svc := m.env.Network
	return func() tea.Msg {
		if svc == nil {
			return netLoadedMsg{err: fmt.Errorf("network service is not available")}
		}
		ctx := context.Background()
		diag := svc.PrepareWifi(ctx)
		ifaces, err := svc.Interfaces(ctx)
		return netLoadedMsg{ifaces: ifaces, diag: &diag, err: err}
	}
}

func (m *MainModel) startIfacesLoad() tea.Cmd {
	return m.beginNetBusy(i18n.T(m.cfg.System.Language, "Loading network interfaces...", "Netzwerkschnittstellen werden geladen..."), m.ifacesLoadCmd())
}

// beginWifiFlow opens the Wi-Fi scan or adapter selection for the detected
// adapters. Without an adapter it shows the real detection message.
func (m *MainModel) beginWifiFlow(wifi []network.Interface) tea.Cmd {
	lang := m.cfg.System.Language
	if len(wifi) == 0 {
		m.net.errMsg = i18n.T(lang, "No Wi-Fi adapter was detected. Connect one and refresh.", "Kein WLAN-Adapter erkannt. Schließe einen an und aktualisiere.")
		return nil
	}
	m.net.wifiIfaces = wifi
	if len(wifi) == 1 {
		m.net.wifiDevice = wifi[0].Device
		m.net.wifiTarget = network.WifiNetwork{}
		return m.startNetScan(wifi[0].Device)
	}
	m.net.focus = 0
	m.net.stage = netScreenWifiSelect
	return nil
}

func (m *MainModel) startNetScan(device string) tea.Cmd {
	svc := m.env.Network
	lang := m.cfg.System.Language
	m.net.stage = netScreenWifiList
	m.net.wifiNets = nil
	m.net.wifiSel = 0
	cmd := func() tea.Msg {
		if svc == nil {
			return netWifiScanMsg{device: device, err: fmt.Errorf("network service is not available")}
		}
		nets, err := svc.ScanWifi(context.Background(), device)
		return netWifiScanMsg{device: device, nets: nets, err: err}
	}
	return m.beginNetBusy(i18n.T(lang, "Scanning for Wi-Fi networks on ", "Suche nach WLAN-Netzwerken auf ")+device+"...", cmd)
}

func (m *MainModel) startVerifyConnectivity() tea.Cmd {
	svc := m.env.Network
	url := m.cfg.Network.ConnectivityCheckURL
	lang := m.cfg.System.Language
	cmd := func() tea.Msg {
		if svc == nil {
			return netVerifyMsg{err: fmt.Errorf("network service is not available")}
		}
		return netVerifyMsg{err: svc.VerifyConnectivity(context.Background(), url)}
	}
	return m.beginNetBusy(i18n.T(lang, "Verifying internet connectivity...", "Internetverbindung wird geprüft..."), cmd)
}

func (m *MainModel) startEthApply(mode string, cfg network.IPv4Config) tea.Cmd {
	svc := m.env.Network
	device := m.net.ethIface
	url := m.cfg.Network.ConnectivityCheckURL
	lang := m.cfg.System.Language
	cmd := func() tea.Msg {
		if svc == nil {
			return netEthResultMsg{err: fmt.Errorf("network service is not available")}
		}
		ctx := context.Background()
		if err := svc.ConfigureEthernet(ctx, device, mode, cfg); err != nil {
			return netEthResultMsg{err: err}
		}
		if err := svc.VerifyConnectivity(ctx, url); err != nil {
			return netEthResultMsg{err: err}
		}
		ifaces, err := svc.Interfaces(ctx)
		if err != nil {
			return netEthResultMsg{err: err}
		}
		return netEthResultMsg{ifaces: ifaces}
	}
	return m.beginNetBusy(i18n.T(lang, "Applying Ethernet settings and verifying connectivity...", "Ethernet-Einstellungen werden angewendet und Verbindung geprüft..."), cmd)
}

func (m *MainModel) startWifiApply(net network.WifiNetwork, password string) tea.Cmd {
	svc := m.env.Network
	device := m.net.wifiDevice
	url := m.cfg.Network.ConnectivityCheckURL
	lang := m.cfg.System.Language
	cmd := func() tea.Msg {
		if svc == nil {
			return netWifiResultMsg{err: fmt.Errorf("network service is not available")}
		}
		ctx := context.Background()
		if err := svc.ConnectWifi(ctx, device, net.SSID, net.Security, password); err != nil {
			return netWifiResultMsg{err: err}
		}
		if err := svc.VerifyConnectivity(ctx, url); err != nil {
			return netWifiResultMsg{err: err}
		}
		ifaces, err := svc.Interfaces(ctx)
		if err != nil {
			return netWifiResultMsg{err: err}
		}
		return netWifiResultMsg{ifaces: ifaces}
	}
	return m.beginNetBusy(i18n.T(lang, "Joining Wi-Fi and verifying internet access...", "WLAN wird verbunden und Internetzugang geprüft..."), cmd)
}

func (m *MainModel) cacheIfaces(ifaces []network.Interface) {
	m.ifaces = ifaces
	m.ifacesErr = nil
	m.ifacesLoading = false
	m.lastIfaceStart = time.Now()
}

// updateNetworkMsg handles asynchronous network messages.
func (m *MainModel) updateNetworkMsg(msg tea.Msg) (bool, tea.Cmd) {
	lang := m.cfg.System.Language
	switch msg := msg.(type) {
	case netTickMsg:
		if m.net.busy {
			m.frame++
			return true, m.netTickCmd()
		}
		return true, nil
	case netLoadedMsg:
		m.net.busy = false
		m.net.wifiDiag = msg.diag
		if msg.err != nil {
			m.net.wifiRetry = false
			m.net.errMsg = msg.err.Error()
			m.net.notice = ""
			m.net.ifaces = nil
			m.ifaces = nil
			m.ifacesErr = msg.err
			return true, nil
		}
		m.net.errMsg = ""
		m.net.ifaces = msg.ifaces
		m.cacheIfaces(msg.ifaces)
		if m.net.wifiRetry {
			m.net.wifiRetry = false
			return true, m.beginWifiFlow(wifiIfacesFrom(msg.ifaces))
		}
		return true, nil
	case netVerifyMsg:
		m.net.busy = false
		if msg.err != nil {
			m.net.errMsg = msg.err.Error()
			m.net.notice = ""
		} else {
			m.net.errMsg = ""
			m.net.notice = i18n.T(lang, "Connectivity verified: ", "Verbindung bestätigt: ") + m.cfg.Network.ConnectivityCheckURL + i18n.T(lang, " is reachable.", " ist erreichbar.")
		}
		return true, nil
	case netEthResultMsg:
		m.net.busy = false
		if msg.err != nil {
			m.net.errMsg = msg.err.Error()
			m.net.notice = ""
			return true, nil
		}
		m.net.errMsg = ""
		m.net.notice = fmt.Sprintf(i18n.T(lang, "Ethernet interface %s configured and internet connectivity verified.", "Ethernet-Schnittstelle %s konfiguriert und Internetverbindung bestätigt."), m.net.ethIface)
		m.net.stage = netScreenMain
		m.net.actionIdx = 0
		m.blurNetInputs()
		if msg.ifaces != nil {
			m.net.ifaces = msg.ifaces
			m.cacheIfaces(msg.ifaces)
		}
		return true, nil
	case netWifiScanMsg:
		m.net.busy = false
		if msg.err != nil {
			m.net.errMsg = msg.err.Error()
			m.net.notice = ""
			m.net.wifiNets = nil
			m.net.wifiSel = 0
			return true, nil
		}
		m.net.errMsg = ""
		m.net.wifiNets = msg.nets
		m.net.wifiSel = 0
		return true, nil
	case netWifiResultMsg:
		m.net.busy = false
		if msg.err != nil {
			m.net.errMsg = msg.err.Error()
			m.net.notice = ""
			return true, nil
		}
		m.net.errMsg = ""
		m.net.notice = fmt.Sprintf(i18n.T(lang, "Connected to \"%s\" and internet connectivity verified.", "Mit \"%s\" verbunden und Internetverbindung bestätigt."), m.net.wifiTarget.SSID)
		m.net.stage = netScreenMain
		m.net.actionIdx = 1
		m.net.wifiPass.SetValue("")
		m.blurNetInputs()
		if msg.ifaces != nil {
			m.net.ifaces = msg.ifaces
			m.cacheIfaces(msg.ifaces)
		}
		return true, nil
	}
	return false, nil
}

// preferredEthMode returns the initial Ethernet addressing mode selected in
// Settings (network.dhcp).
func (m *MainModel) preferredEthMode() int {
	if m.cfg != nil && !m.cfg.Network.DHCP {
		return 1
	}
	return 0
}

func (m *MainModel) blurNetInputs() {
	m.net.ethAddr.Blur()
	m.net.ethGateway.Blur()
	m.net.ethDNS.Blur()
	m.net.wifiPass.Blur()
}

func (m *MainModel) focusEthInput(i int) {
	m.net.ethAddr.Blur()
	m.net.ethGateway.Blur()
	m.net.ethDNS.Blur()
	switch i {
	case 0:
		m.net.ethAddr.Focus()
	case 1:
		m.net.ethGateway.Focus()
	case 2:
		m.net.ethDNS.Focus()
	}
}

func (m *MainModel) moveEthInput(delta int) {
	next := m.net.ethFocus + delta
	if next < 0 {
		next = 0
	}
	if next > 2 {
		next = 2
	}
	if next != m.net.ethFocus {
		m.net.ethFocus = next
		m.focusEthInput(next)
		m.net.errMsg = ""
	}
}

func ethIfacesFrom(list []network.Interface) []network.Interface {
	var out []network.Interface
	for _, i := range list {
		if i.Type == "ethernet" {
			out = append(out, i)
		}
	}
	return out
}

func wifiIfacesFrom(list []network.Interface) []network.Interface {
	var out []network.Interface
	for _, i := range list {
		if i.Type == "wifi" {
			out = append(out, i)
		}
	}
	return out
}

// updateNetworkKey handles keys while the Network screen is active.
func (m *MainModel) updateNetworkKey(msg tea.KeyMsg) (bool, tea.Cmd) {
	if m.net.busy {
		return false, nil
	}
	lang := m.cfg.System.Language
	key := msg.String()
	switch m.net.stage {
	case netScreenMain:
		switch key {
		case "up", "k":
			if m.net.actionIdx > 0 {
				m.net.actionIdx--
			}
		case "down", "j":
			if m.net.actionIdx < 3 {
				m.net.actionIdx++
			}
		case "esc", "backspace":
			return true, nil
		case "enter":
			m.net.errMsg = ""
			m.net.notice = ""
			switch m.net.actionIdx {
			case 0:
				eth := ethIfacesFrom(m.net.ifaces)
				if len(eth) == 0 {
					m.net.errMsg = i18n.T(lang, "No Ethernet adapter was detected. Connect one and refresh.", "Kein Ethernet-Adapter erkannt. Schließe einen an und aktualisiere.")
					return false, nil
				}
				m.net.ethIfaces = eth
				if len(eth) == 1 {
					m.net.ethIface = eth[0].Device
					m.net.ethMode = m.preferredEthMode()
					m.net.focus = 0
					m.net.stage = netScreenEthMode
					return false, nil
				}
				m.net.focus = 0
				m.net.stage = netScreenEthSelect
				return false, nil
			case 1:
				if wifi := wifiIfacesFrom(m.net.ifaces); len(wifi) > 0 {
					return false, m.beginWifiFlow(wifi)
				}
				// No adapter in the cached list: check the real hardware again,
				// load the driver if needed and reload the interfaces.
				m.net.wifiRetry = true
				return false, m.beginNetBusy(i18n.T(lang, "Checking Wi-Fi adapter and driver...", "WLAN-Adapter und Treiber werden geprüft..."), m.ifacesLoadCmd())
			case 2:
				return false, m.startVerifyConnectivity()
			case 3:
				return false, m.startIfacesLoad()
			}
		}
		return false, nil

	case netScreenEthSelect:
		switch key {
		case "up", "k":
			if m.net.focus > 0 {
				m.net.focus--
			}
		case "down", "j":
			if m.net.focus < len(m.net.ethIfaces)-1 {
				m.net.focus++
			}
		case "enter":
			if m.net.focus >= 0 && m.net.focus < len(m.net.ethIfaces) {
				m.net.ethIface = m.net.ethIfaces[m.net.focus].Device
				m.net.ethMode = m.preferredEthMode()
				m.net.stage = netScreenEthMode
				m.net.errMsg = ""
			}
		case "esc":
			m.net.stage = netScreenMain
			m.net.errMsg = ""
		}
		return false, nil

	case netScreenEthMode:
		switch key {
		case "up", "k":
			if m.net.ethMode > 0 {
				m.net.ethMode--
				m.net.errMsg = ""
			}
		case "down", "j":
			if m.net.ethMode < 1 {
				m.net.ethMode++
				m.net.errMsg = ""
			}
		case "enter":
			if m.net.ethMode == 0 {
				return false, m.startEthApply(network.ModeDHCP, network.IPv4Config{})
			}
			m.net.ethAddr.SetValue("")
			m.net.ethGateway.SetValue("")
			m.net.ethDNS.SetValue(strings.Join(m.cfg.Network.DNS, ", "))
			m.net.ethFocus = 0
			m.focusEthInput(0)
			m.net.stage = netScreenEthForm
			m.net.errMsg = ""
		case "esc":
			m.net.errMsg = ""
			if len(m.net.ethIfaces) > 1 {
				m.net.focus = 0
				m.net.stage = netScreenEthSelect
			} else {
				m.net.stage = netScreenMain
			}
		}
		return false, nil

	case netScreenEthForm:
		switch key {
		case "up", "shift+tab":
			m.moveEthInput(-1)
			return false, nil
		case "down", "tab":
			m.moveEthInput(1)
			return false, nil
		case "esc":
			m.blurNetInputs()
			m.net.stage = netScreenEthMode
			m.net.errMsg = ""
			return false, nil
		case "enter":
			if m.net.ethFocus < 2 {
				m.moveEthInput(1)
				return false, nil
			}
			var dns []string
			for _, p := range strings.Split(m.net.ethDNS.Value(), ",") {
				p = strings.TrimSpace(p)
				if p != "" {
					dns = append(dns, p)
				}
			}
			normalized, err := network.ValidateStaticConfig(network.IPv4Config{
				Address: m.net.ethAddr.Value(), Gateway: m.net.ethGateway.Value(), DNS: dns,
			})
			if err != nil {
				m.net.errMsg = err.Error()
				return false, nil
			}
			m.blurNetInputs()
			return false, m.startEthApply(network.ModeStatic, normalized)
		}
		var cmd tea.Cmd
		switch m.net.ethFocus {
		case 0:
			m.net.ethAddr, cmd = m.net.ethAddr.Update(msg)
		case 1:
			m.net.ethGateway, cmd = m.net.ethGateway.Update(msg)
		case 2:
			m.net.ethDNS, cmd = m.net.ethDNS.Update(msg)
		}
		return false, cmd

	case netScreenWifiSelect:
		switch key {
		case "up", "k":
			if m.net.focus > 0 {
				m.net.focus--
			}
		case "down", "j":
			if m.net.focus < len(m.net.wifiIfaces)-1 {
				m.net.focus++
			}
		case "enter":
			if m.net.focus >= 0 && m.net.focus < len(m.net.wifiIfaces) {
				m.net.wifiDevice = m.net.wifiIfaces[m.net.focus].Device
				m.net.wifiTarget = network.WifiNetwork{}
				return false, m.startNetScan(m.net.wifiDevice)
			}
		case "esc":
			m.net.stage = netScreenMain
			m.net.errMsg = ""
		}
		return false, nil

	case netScreenWifiList:
		total := len(m.net.wifiNets) + 1 // rescan row
		switch key {
		case "up", "k":
			if m.net.wifiSel > 0 {
				m.net.wifiSel--
				m.net.errMsg = ""
			}
		case "down", "j":
			if m.net.wifiSel < total-1 {
				m.net.wifiSel++
				m.net.errMsg = ""
			}
		case "enter":
			if len(m.net.wifiNets) == 0 || m.net.wifiSel >= len(m.net.wifiNets) {
				return false, m.startNetScan(m.net.wifiDevice)
			}
			target := m.net.wifiNets[m.net.wifiSel]
			if !target.Supported() {
				m.net.errMsg = i18n.T(lang, "This Wi-Fi security type is not supported yet. Use WPA/WPA2/WPA3 personal or an open network.", "Dieser WLAN-Sicherheitstyp wird noch nicht unterstützt. Nutze WPA/WPA2/WPA3 Personal oder ein offenes Netzwerk.")
				return false, nil
			}
			if target.Secured() {
				m.net.wifiTarget = target
				m.net.wifiPass.SetValue("")
				m.net.wifiPass.Focus()
				m.net.errMsg = ""
				m.net.notice = ""
				m.net.stage = netScreenWifiPassword
				return false, nil
			}
			m.net.wifiTarget = target
			return false, m.startWifiApply(target, "")
		case "esc":
			m.net.stage = netScreenMain
			m.net.errMsg = ""
			m.net.wifiNets = nil
		}
		return false, nil

	case netScreenWifiPassword:
		switch key {
		case "enter":
			pw := m.net.wifiPass.Value()
			if err := network.ValidateWifiCredentials(m.net.wifiTarget.SSID, m.net.wifiTarget.Security, pw); err != nil {
				m.net.errMsg = err.Error()
				return false, nil
			}
			m.net.wifiPass.Blur()
			return false, m.startWifiApply(m.net.wifiTarget, pw)
		case "esc":
			m.net.wifiPass.Blur()
			m.net.wifiPass.SetValue("")
			m.net.stage = netScreenWifiList
			m.net.errMsg = ""
			return false, nil
		default:
			var cmd tea.Cmd
			m.net.wifiPass, cmd = m.net.wifiPass.Update(msg)
			m.net.errMsg = ""
			return false, cmd
		}
	}
	return false, nil
}

func (m *MainModel) networkFooter(lang string) string {
	s := m.styles
	if m.net.busy {
		return s.muted().Render(i18n.T(lang, "Please wait - network operation in progress.", "Bitte warten - Netzwerkvorgang läuft."))
	}
	back := i18n.T(lang, "Back", "Zurück")
	switch m.net.stage {
	case netScreenEthForm:
		return s.keyHints("↑↓|"+i18n.T(lang, "Field", "Feld"), "Enter|"+i18n.T(lang, "Next / Apply", "Weiter / Anwenden"), "Esc|"+back)
	case netScreenWifiPassword:
		return s.keyHints("Enter|"+i18n.T(lang, "Connect", "Verbinden"), "Esc|"+back)
	case netScreenMain:
		return s.keyHints("↑↓|"+i18n.T(lang, "Select", "Auswählen"), "Enter|"+i18n.T(lang, "Run", "Ausführen"), "Esc|"+back)
	default:
		return s.keyHints("↑↓|"+i18n.T(lang, "Select", "Auswählen"), "Enter|"+i18n.T(lang, "Confirm", "Bestätigen"), "Esc|"+back)
	}
}

func (m *MainModel) netMessageLines(w int, lang string) []string {
	s := m.styles
	var out []string
	if m.net.errMsg != "" {
		for _, l := range wrapText(m.net.errMsg, w-6) {
			out = append(out, "  "+s.danger().Render("! "+l))
		}
	}
	if m.net.notice != "" {
		for _, l := range wrapText(m.net.notice, w-6) {
			out = append(out, "  "+s.success().Render(l))
		}
	}
	return out
}

func (m *MainModel) netInputRow(label string, input *textinput.Model, focused bool, labelW int) string {
	s := m.styles
	marker := "  "
	labelStyled := s.muted().Render(fit(label, labelW-1))
	if focused {
		marker = s.accentBold().Render("> ")
		labelStyled = s.accentBold().Render(fit(label, labelW-1))
	}
	return marker + labelStyled + " " + input.View()
}

func (m *MainModel) netIfaceLines(ifaces []network.Interface, w int, lang string) []string {
	s := m.styles
	var out []string
	for _, iface := range ifaces {
		typeLabel := iface.Type
		if iface.Type == "ethernet" {
			typeLabel = i18n.T(lang, "Ethernet", "Ethernet")
		} else if iface.Type == "wifi" {
			typeLabel = i18n.T(lang, "Wi-Fi", "WLAN")
		}
		line1 := "  " + s.accentBold().Render(iface.Device) + "  " + s.muted().Render(typeLabel+" - "+iface.State)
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
		out = append(out, truncate(line2, w))
	}
	return out
}

func (m *MainModel) renderNetwork(w, h int, preview bool, lang string) string {
	s := m.styles
	if preview {
		var lines []string
		lines = append(lines, "")
		for _, l := range wrapText(i18n.T(lang, "Ethernet and Wi-Fi are managed through NetworkManager. Press Enter to change connections and verify real internet connectivity.", "Ethernet und WLAN werden über NetworkManager verwaltet. Drücke die Eingabetaste, um Verbindungen zu ändern und die echte Internetverbindung zu prüfen."), w-6) {
			lines = append(lines, "  "+s.muted().Render(l))
		}
		lines = append(lines, "")
		if m.ifacesErr != nil {
			for _, l := range wrapText(m.networkStatusSummary(lang), w-6) {
				lines = append(lines, "  "+s.warning().Render(l))
			}
		} else if len(m.ifaces) == 0 {
			lines = append(lines, "  "+s.muted().Render(m.networkStatusSummary(lang)))
		} else {
			lines = append(lines, m.netIfaceLines(m.ifaces, w, lang)...)
		}
		if len(lines) > h {
			lines = lines[:h]
		}
		return strings.Join(lines, "\n")
	}

	if m.net.busy {
		spinner := spinnerFrame(m.frame)
		if !m.cfg.Interface.Animations {
			spinner = "|"
		}
		lines := []string{"", "  " + s.accentBold().Render(spinner+" "+m.net.busyMsg), ""}
		for _, l := range wrapText(i18n.T(lang, "NetworkManager is applying a real configuration and the connectivity check fetches the configured URL. This can take a few seconds.", "NetworkManager wendet eine echte Konfiguration an und die Verbindungsprüfung ruft die konfigurierte URL ab. Das kann einige Sekunden dauern."), w-6) {
			lines = append(lines, "  "+s.muted().Render(l))
		}
		return strings.Join(lines, "\n")
	}

	switch m.net.stage {
	case netScreenMain:
		msgLines := m.netMessageLines(w, lang)
		actions := []string{
			i18n.T(lang, "Configure Ethernet (DHCP or manual IPv4)", "Ethernet konfigurieren (DHCP oder manuelles IPv4)"),
			i18n.T(lang, "Connect to Wi-Fi", "Mit WLAN verbinden"),
			i18n.T(lang, "Verify internet connectivity", "Internetverbindung prüfen"),
			i18n.T(lang, "Refresh interfaces", "Schnittstellen aktualisieren"),
		}
		tail := []string{"", "  " + s.accentBold().Render(i18n.T(lang, "Actions", "Aktionen"))}
		for i, a := range actions {
			tail = append(tail, s.option(a, i == m.net.actionIdx, true, w))
		}
		if len(msgLines) > 0 {
			tail = append(tail, "")
			tail = append(tail, msgLines...)
		}
		head := []string{"", "  " + s.accentBold().Render(i18n.T(lang, "Network interfaces", "Netzwerkschnittstellen"))}
		var ifaceBlock []string
		if len(m.net.ifaces) == 0 {
			ifaceBlock = []string{"  " + s.muted().Render(i18n.T(lang, "No Ethernet or Wi-Fi adapters were detected.", "Keine Ethernet- oder WLAN-Adapter erkannt."))}
		} else {
			ifaceBlock = m.netIfaceLines(m.net.ifaces, w, lang)
		}
		if len(wifiIfacesFrom(m.net.ifaces)) == 0 && m.net.wifiDiag != nil {
			if diag := wifiDiagnosisLines(m.net.wifiDiag, lang); len(diag) > 0 {
				ifaceBlock = append(ifaceBlock, "", "  "+s.accentBold().Render(i18n.T(lang, "Wi-Fi diagnosis", "WLAN-Diagnose")))
				for _, dl := range diag {
					for _, l := range wrapText(dl, w-6) {
						ifaceBlock = append(ifaceBlock, "  "+s.muted().Render(l))
					}
				}
			}
		}
		space := h - len(head) - len(tail)
		if space < 1 {
			space = 1
		}
		if len(ifaceBlock) > space {
			hidden := len(ifaceBlock) - (space - 1)
			ifaceBlock = ifaceBlock[:space-1]
			ifaceBlock = append(ifaceBlock, "  "+s.muted().Render(fmt.Sprintf(i18n.T(lang, "+ %d more line(s) - open Refresh or enlarge the window", "+ %d weitere Zeile(n) - aktualisiere oder vergrößere das Fenster"), hidden)))
		}
		lines := append(head, ifaceBlock...)
		lines = append(lines, tail...)
		if len(lines) > h {
			lines = lines[:h]
		}
		return strings.Join(lines, "\n")

	case netScreenEthSelect:
		lines := []string{"", "  " + s.accentBold().Render(i18n.T(lang, "Select the Ethernet interface", "Wähle die Ethernet-Schnittstelle")), ""}
		for i, iface := range m.net.ethIfaces {
			lines = append(lines, s.option(ifaceLabel(iface), i == m.net.focus, true, w))
		}
		if msg := m.netMessageLines(w, lang); len(msg) > 0 {
			lines = append(lines, "")
			lines = append(lines, msg...)
		}
		return strings.Join(sliceForView(lines, h, 0), "\n")

	case netScreenEthMode:
		lines := []string{"", "  " + s.accentBold().Render(fmt.Sprintf(i18n.T(lang, "Configure %s", "%s konfigurieren"), m.net.ethIface)), ""}
		lines = append(lines, "  "+s.muted().Render(i18n.T(lang, "Interface: ", "Schnittstelle: ")+ifaceLabelByDevice(m.net.ethIfaces, m.net.ethIface)), "")
		lines = append(lines,
			s.option(i18n.T(lang, "Automatic (DHCP)", "Automatisch (DHCP)"), m.net.ethMode == 0, true, w),
			s.option(i18n.T(lang, "Manual IPv4 configuration", "Manuelle IPv4-Konfiguration"), m.net.ethMode == 1, true, w),
			"",
		)
		if msg := m.netMessageLines(w, lang); len(msg) > 0 {
			lines = append(lines, msg...)
			lines = append(lines, "")
		}
		for _, l := range wrapText(i18n.T(lang, "After applying, OldPC2Cloud verifies real internet connectivity using the configured check URL.", "Nach dem Anwenden prüft OldPC2Cloud die echte Internetverbindung über die konfigurierte Prüf-URL."), w-6) {
			lines = append(lines, "  "+s.muted().Render(l))
		}
		return strings.Join(sliceForView(lines, h, 0), "\n")

	case netScreenEthForm:
		lines := []string{"", "  " + s.accentBold().Render(fmt.Sprintf(i18n.T(lang, "Manual IPv4 configuration for %s", "Manuelle IPv4-Konfiguration für %s"), m.net.ethIface)), ""}
		lw := 18
		lines = append(lines,
			m.netInputRow(i18n.T(lang, "Address (CIDR)", "Adresse (CIDR)"), &m.net.ethAddr, m.net.ethFocus == 0, lw),
			m.netInputRow(i18n.T(lang, "Gateway", "Gateway"), &m.net.ethGateway, m.net.ethFocus == 1, lw),
			m.netInputRow(i18n.T(lang, "DNS servers", "DNS-Server"), &m.net.ethDNS, m.net.ethFocus == 2, lw),
			"",
		)
		for _, l := range wrapText(i18n.T(lang, "Example: 192.168.1.50/24. Separate multiple DNS servers with commas. Gateway may be left empty for a local-only link.", "Beispiel: 192.168.1.50/24. Trenne mehrere DNS-Server mit Kommas. Das Gateway kann für eine reine lokale Verbindung leer bleiben."), w-6) {
			lines = append(lines, "  "+s.muted().Render(l))
		}
		if msg := m.netMessageLines(w, lang); len(msg) > 0 {
			lines = append(lines, "")
			lines = append(lines, msg...)
		}
		return strings.Join(sliceForView(lines, h, 0), "\n")

	case netScreenWifiSelect:
		lines := []string{"", "  " + s.accentBold().Render(i18n.T(lang, "Select the Wi-Fi interface", "Wähle die WLAN-Schnittstelle")), ""}
		for i, iface := range m.net.wifiIfaces {
			lines = append(lines, s.option(ifaceLabel(iface), i == m.net.focus, true, w))
		}
		if msg := m.netMessageLines(w, lang); len(msg) > 0 {
			lines = append(lines, "")
			lines = append(lines, msg...)
		}
		return strings.Join(sliceForView(lines, h, 0), "\n")

	case netScreenWifiList:
		lines := []string{"", "  " + s.accentBold().Render(fmt.Sprintf(i18n.T(lang, "Wi-Fi networks on %s", "WLAN-Netzwerke auf %s"), m.net.wifiDevice)), ""}
		for _, l := range m.netMessageLines(w, lang) {
			lines = append(lines, l)
		}
		if len(lines) > 3 {
			lines = append(lines, "")
		}
		if len(m.net.wifiNets) == 0 && m.net.errMsg == "" {
			lines = append(lines, "  "+s.muted().Render(i18n.T(lang, "No Wi-Fi networks were found nearby.", "Keine WLAN-Netzwerke in der Nähe gefunden.")))
		}
		entries := make([]string, 0, len(m.net.wifiNets)+1)
		enabled := make([]bool, 0, len(m.net.wifiNets)+1)
		for _, n := range m.net.wifiNets {
			entries = append(entries, fmt.Sprintf("%s  %3d%%  %s", n.SSID, n.Signal, wifiSecurityLabel(n, lang)))
			enabled = append(enabled, n.Supported())
		}
		entries = append(entries, i18n.T(lang, "Scan again", "Erneut suchen"))
		enabled = append(enabled, true)
		if m.net.wifiSel >= len(entries) {
			m.net.wifiSel = len(entries) - 1
		}
		visible := h - len(lines)
		if visible < 1 {
			visible = 1
		}
		if visible > len(entries) {
			visible = len(entries)
		}
		start := windowStart(len(entries), visible, m.net.wifiSel)
		for i := start; i < len(entries) && i < start+visible; i++ {
			lines = append(lines, s.option(entries[i], i == m.net.wifiSel, enabled[i], w))
		}
		return strings.Join(sliceForView(lines, h, 0), "\n")

	case netScreenWifiPassword:
		lines := []string{"", "  " + s.accentBold().Render(fmt.Sprintf(i18n.T(lang, "Join \"%s\"", "\"%s\" beitreten"), m.net.wifiTarget.SSID)), ""}
		lines = append(lines, "  "+s.muted().Render(i18n.T(lang, "Device: ", "Gerät: ")+m.net.wifiDevice+"   "+i18n.T(lang, "Security: ", "Sicherheit: ")+wifiSecurityLabel(m.net.wifiTarget, lang)), "")
		lines = append(lines, m.netInputRow(i18n.T(lang, "Password", "Passwort"), &m.net.wifiPass, true, 18), "")
		for _, l := range wrapText(i18n.T(lang, "The password stays hidden while typing. NetworkManager stores it in a root-only (0600) keyfile, never in settings.json.", "Das Passwort bleibt bei der Eingabe verborgen. NetworkManager speichert es in einer nur für root lesbaren (0600) Datei, nie in settings.json."), w-6) {
			lines = append(lines, "  "+s.muted().Render(l))
		}
		if msg := m.netMessageLines(w, lang); len(msg) > 0 {
			lines = append(lines, "")
			lines = append(lines, msg...)
		}
		return strings.Join(sliceForView(lines, h, 0), "\n")
	}
	return ""
}
