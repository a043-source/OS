package tui

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/i18n"
)

type settingsMode int

const (
	setModeCategories settingsMode = iota
	setModeFields
)

type settingsOverlayKind int

const (
	setOverlayNone settingsOverlayKind = iota
	setOverlaySelect
	setOverlayInput
	setOverlayDiscard
)

type settingsState struct {
	draft      *config.Config
	cats       []settingCategory
	mode       settingsMode
	catIdx     int
	fieldIdx   int
	dirty      bool
	overlay    settingsOverlayKind
	selectOpts []settingOption
	selectDef  *settingDef
	selectIdx  int
	input      textinput.Model
	inputDef   *settingDef
	inputErr   string
	confirmIdx int
	message    string
	msgLevel   int // 0 info, 1 success, 2 warning, 3 error
	applying   bool
}

type settingsAppliedMsg struct {
	errs []error
}

func (m *MainModel) newSettingsInput() textinput.Model {
	ti := textinput.New()
	ti.Prompt = "> "
	ti.Placeholder = ""
	ti.CharLimit = 512
	ti.Width = 40
	ti.PromptStyle = lipgloss.NewStyle().Foreground(color(m.styles.T.Accent)).Bold(true)
	ti.TextStyle = lipgloss.NewStyle().Foreground(color(m.styles.T.Text))
	ti.Cursor.Style = lipgloss.NewStyle().Foreground(color(m.styles.T.Accent))
	return ti
}

func (m *MainModel) initSettingsState() {
	m.set = settingsState{
		draft: m.cfg.Clone(),
		cats:  allSettingCategories(),
		mode:  setModeCategories,
	}
	m.set.input = m.newSettingsInput()
	m.resizeSettingsInput()
}

func (m *MainModel) resizeSettingsInput() {
	w := m.width - 34
	if w < 18 {
		w = 18
	}
	if w > 48 {
		w = 48
	}
	m.set.input.Width = w
}

func (m *MainModel) settingsCategory() settingCategory {
	cats := m.set.cats
	if len(cats) == 0 {
		cats = allSettingCategories()
	}
	if m.set.catIdx < 0 {
		m.set.catIdx = 0
	}
	if m.set.catIdx >= len(cats) {
		m.set.catIdx = len(cats) - 1
	}
	return cats[m.set.catIdx]
}

func hasEditable(fields []settingDef) bool {
	for _, f := range fields {
		if !f.readOnly {
			return true
		}
	}
	return false
}

func (m *MainModel) recomputeSettingsDirty() {
	m.set.dirty = m.set.draft != nil && !reflect.DeepEqual(m.set.draft, m.cfg)
}

func (m *MainModel) fieldValue(def settingDef, lang string) string {
	raw := def.get(m.set.draft)
	switch raw {
	case "@soon":
		return i18n.T(lang, "Coming Soon", "Bald verfügbar")
	case "@no_soon":
		return i18n.T(lang, "No - Coming Soon", "Nein - bald verfügbar")
	case "@channel":
		return fmt.Sprintf("%s (%s)", m.set.draft.Updates.Channel, i18n.T(lang, "reserved", "reserviert"))
	}
	switch def.kind {
	case settingToggle:
		if raw == "true" {
			return i18n.T(lang, "On", "An")
		}
		return i18n.T(lang, "Off", "Aus")
	case settingSelect:
		if def.options != nil {
			for _, opt := range def.options(m.set.draft) {
				if opt.value == raw {
					return opt.label(lang)
				}
			}
		}
	}
	return raw
}

// updateSettingsMsg handles asynchronous apply results. The bool reports
// whether the message belonged to settings.
func (m *MainModel) updateSettingsMsg(msg tea.Msg) (bool, tea.Cmd) {
	applied, ok := msg.(settingsAppliedMsg)
	if !ok {
		return false, nil
	}
	m.set.applying = false
	lang := m.cfg.System.Language
	if len(applied.errs) > 0 {
		parts := make([]string, 0, len(applied.errs))
		for _, err := range applied.errs {
			if err != nil {
				parts = append(parts, err.Error())
			}
		}
		m.set.msgLevel = 2
		m.set.message = i18n.T(lang,
			"Settings were saved, but some system changes could not be applied: ",
			"Die Einstellungen wurden gespeichert, aber einige Systemänderungen konnten nicht angewendet werden: ") + strings.Join(parts, " | ")
		m.env.logger().Warn("some settings could not be applied", "errors", strings.Join(parts, " | "))
	} else {
		m.set.msgLevel = 1
		m.set.message = i18n.T(lang,
			"Settings saved and applied. Startup-only options take effect at the next boot.",
			"Einstellungen gespeichert und angewendet. Optionen nur für den Start gelten beim nächsten Hochfahren.")
	}
	return true, nil
}

func (m *MainModel) startSaveSettings() tea.Cmd {
	if m.set.draft == nil {
		return nil
	}
	lang := m.cfg.System.Language
	if err := config.Validate(m.set.draft); err != nil {
		m.set.msgLevel = 3
		m.set.message = i18n.T(lang, "Could not save settings: ", "Einstellungen konnten nicht gespeichert werden: ") + err.Error()
		return nil
	}
	oldCfg := m.cfg.Clone()
	newCfg := m.set.draft.Clone()
	if err := config.Save(m.env.Paths.ConfigFile(), newCfg); err != nil {
		m.set.msgLevel = 3
		m.set.message = i18n.T(lang, "Could not save settings: ", "Einstellungen konnten nicht gespeichert werden: ") + err.Error()
		m.env.logger().Error("saving settings failed", "error", err.Error())
		return nil
	}
	// Apply everything the interface owns immediately.
	m.cfg = newCfg
	m.styles = newStyles(newCfg.Interface.Theme, newCfg.Interface.Accent)
	m.loc = loadLocation(newCfg.System.Timezone)
	m.env.applyRuntimeConfig(newCfg)
	m.set.draft = newCfg.Clone()
	m.set.dirty = false
	m.set.message = ""
	m.set.msgLevel = 0
	m.set.applying = true
	m.env.logger().Info("settings saved", "theme", newCfg.Interface.Theme, "accent", newCfg.Interface.Accent, "language", newCfg.System.Language, "hostname", newCfg.System.Hostname)
	env := m.env
	return func() tea.Msg {
		ctx := context.Background()
		var errs []error
		if env.System != nil {
			errs = append(errs, env.System.ApplyChanges(ctx, oldCfg, newCfg)...)
		}
		if env.Network != nil {
			errs = append(errs, env.Network.ApplyChanges(ctx, &oldCfg.Network, &newCfg.Network)...)
		}
		return settingsAppliedMsg{errs: errs}
	}
}

// updateSettingsKey handles keys while the Settings screen is active. back is
// true only when the whole screen should close to the main menu.
func (m *MainModel) updateSettingsKey(msg tea.KeyMsg) (bool, tea.Cmd) {
	if m.set.applying {
		return false, nil
	}
	if m.set.draft == nil {
		m.initSettingsState()
	}
	if m.set.overlay != setOverlayNone {
		return false, m.updateSettingsOverlayKey(msg)
	}
	key := msg.String()
	switch m.set.mode {
	case setModeCategories:
		cats := m.set.cats
		switch key {
		case "up", "k":
			if m.set.catIdx > 0 {
				m.set.catIdx--
			}
		case "down", "j":
			if m.set.catIdx < len(cats)-1 {
				m.set.catIdx++
			}
		case "enter":
			m.set.mode = setModeFields
			m.set.fieldIdx = 0
			m.set.message = ""
		case "esc", "backspace":
			return true, nil
		}
		return false, nil

	case setModeFields:
		cat := m.settingsCategory()
		fields := cat.fields
		editable := hasEditable(fields)
		total := len(fields)
		if editable {
			total++
		}
		if total == 0 {
			if key == "esc" || key == "backspace" {
				m.set.mode = setModeCategories
			}
			return false, nil
		}
		switch key {
		case "up", "k":
			if m.set.fieldIdx > 0 {
				m.set.fieldIdx--
			}
		case "down", "j":
			if m.set.fieldIdx < total-1 {
				m.set.fieldIdx++
			}
		case "pgup":
			m.set.fieldIdx -= 4
			if m.set.fieldIdx < 0 {
				m.set.fieldIdx = 0
			}
		case "pgdown":
			m.set.fieldIdx += 4
			if m.set.fieldIdx > total-1 {
				m.set.fieldIdx = total - 1
			}
		case "home":
			m.set.fieldIdx = 0
		case "end":
			m.set.fieldIdx = total - 1
		case "esc", "backspace":
			if m.set.dirty {
				m.set.overlay = setOverlayDiscard
				m.set.confirmIdx = 0
				m.set.message = ""
				return false, nil
			}
			m.set.mode = setModeCategories
			m.set.fieldIdx = 0
			m.set.message = ""
		case "enter":
			return false, m.activateSettingRow(fields, editable)
		}
		return false, nil
	}
	return false, nil
}

func (m *MainModel) activateSettingRow(fields []settingDef, editable bool) tea.Cmd {
	lang := m.cfg.System.Language
	if editable && m.set.fieldIdx == len(fields) {
		if !m.set.dirty {
			m.set.msgLevel = 0
			m.set.message = i18n.T(lang, "No unsaved changes.", "Keine ungespeicherten Änderungen.")
			return nil
		}
		return m.startSaveSettings()
	}
	if m.set.fieldIdx < 0 || m.set.fieldIdx >= len(fields) {
		return nil
	}
	def := fields[m.set.fieldIdx]
	if def.readOnly {
		m.set.msgLevel = 2
		m.set.message = i18n.T(lang, "Coming Soon - this option cannot be changed yet.", "Bald verfügbar - diese Option kann noch nicht geändert werden.")
		return nil
	}
	switch def.kind {
	case settingToggle:
		current := def.get(m.set.draft) == "true"
		if err := def.set(m.set.draft, boolValue(!current)); err != nil {
			m.set.msgLevel = 3
			m.set.message = err.Error()
			return nil
		}
		m.recomputeSettingsDirty()
		m.set.message = ""
	case settingSelect:
		if def.options == nil {
			return nil
		}
		opts := def.options(m.set.draft)
		if len(opts) == 0 {
			return nil
		}
		defCopy := def
		m.set.selectDef = &defCopy
		m.set.selectOpts = opts
		m.set.selectIdx = 0
		cur := def.get(m.set.draft)
		for i, opt := range opts {
			if opt.value == cur {
				m.set.selectIdx = i
				break
			}
		}
		m.set.overlay = setOverlaySelect
		m.set.message = ""
	case settingText, settingNumber:
		defCopy := def
		m.set.inputDef = &defCopy
		m.set.input.SetValue(def.get(m.set.draft))
		m.set.input.CursorEnd()
		m.resizeSettingsInput()
		m.set.input.Focus()
		m.set.inputErr = ""
		m.set.overlay = setOverlayInput
		m.set.message = ""
	}
	return nil
}

func (m *MainModel) updateSettingsOverlayKey(msg tea.KeyMsg) tea.Cmd {
	key := msg.String()
	switch m.set.overlay {
	case setOverlaySelect:
		if m.set.selectDef == nil || len(m.set.selectOpts) == 0 {
			m.set.overlay = setOverlayNone
			return nil
		}
		opts := m.set.selectOpts
		switch key {
		case "up", "k":
			if m.set.selectIdx > 0 {
				m.set.selectIdx--
			}
		case "down", "j":
			if m.set.selectIdx < len(opts)-1 {
				m.set.selectIdx++
			}
		case "pgup":
			m.set.selectIdx -= 8
			if m.set.selectIdx < 0 {
				m.set.selectIdx = 0
			}
		case "pgdown":
			m.set.selectIdx += 8
			if m.set.selectIdx >= len(opts) {
				m.set.selectIdx = len(opts) - 1
			}
		case "enter":
			if err := m.set.selectDef.set(m.set.draft, opts[m.set.selectIdx].value); err != nil {
				m.set.msgLevel = 3
				m.set.message = err.Error()
			} else {
				m.recomputeSettingsDirty()
				m.set.message = ""
			}
			m.set.overlay = setOverlayNone
		case "esc":
			m.set.overlay = setOverlayNone
		}
		return nil

	case setOverlayInput:
		if m.set.inputDef == nil {
			m.set.overlay = setOverlayNone
			return nil
		}
		switch key {
		case "enter":
			lang := m.cfg.System.Language
			def := *m.set.inputDef
			normalized := ""
			if def.parse != nil {
				var errMsg string
				normalized, errMsg = def.parse(lang, m.set.input.Value())
				if errMsg != "" {
					m.set.inputErr = errMsg
					return nil
				}
			} else {
				normalized = m.set.input.Value()
			}
			if def.set != nil {
				if err := def.set(m.set.draft, normalized); err != nil {
					m.set.inputErr = err.Error()
					return nil
				}
			}
			m.set.overlay = setOverlayNone
			m.set.inputErr = ""
			m.set.input.Blur()
			m.recomputeSettingsDirty()
			m.set.message = ""
			return nil
		case "esc":
			m.set.overlay = setOverlayNone
			m.set.inputErr = ""
			m.set.input.Blur()
			return nil
		default:
			var cmd tea.Cmd
			m.set.input, cmd = m.set.input.Update(msg)
			m.set.inputErr = ""
			return cmd
		}

	case setOverlayDiscard:
		switch key {
		case "left", "right", "up", "down", "tab", "shift+tab":
			m.set.confirmIdx = 1 - m.set.confirmIdx
		case "enter":
			if m.set.confirmIdx == 1 {
				m.set.draft = m.cfg.Clone()
				m.set.dirty = false
				m.set.overlay = setOverlayNone
				m.set.mode = setModeCategories
				m.set.fieldIdx = 0
				m.set.message = ""
				m.set.msgLevel = 0
			} else {
				m.set.overlay = setOverlayNone
			}
		case "esc":
			m.set.overlay = setOverlayNone
		}
		return nil
	}
	return nil
}

// ---------- settings footer ----------

func (m *MainModel) settingsFooter(lang string) string {
	s := m.styles
	if m.set.applying {
		return s.muted().Render(i18n.T(lang, "Saved. Applying system changes...", "Gespeichert. Systemänderungen werden angewendet..."))
	}
	back := i18n.T(lang, "Back", "Zurück")
	switch m.set.overlay {
	case setOverlaySelect:
		return s.keyHints("↑↓|"+i18n.T(lang, "Select", "Auswählen"), "Enter|"+i18n.T(lang, "Confirm", "Bestätigen"), "Esc|"+i18n.T(lang, "Cancel", "Abbrechen"))
	case setOverlayInput:
		return s.keyHints("Enter|"+i18n.T(lang, "Save", "Speichern"), "Esc|"+i18n.T(lang, "Cancel", "Abbrechen"))
	case setOverlayDiscard:
		return s.keyHints("← →|"+i18n.T(lang, "Choose", "Auswählen"), "Enter|"+i18n.T(lang, "Confirm", "Bestätigen"), "Esc|"+i18n.T(lang, "Cancel", "Abbrechen"))
	}
	if m.set.mode == setModeCategories {
		return s.keyHints("↑↓|"+i18n.T(lang, "Select", "Auswählen"), "Enter|"+i18n.T(lang, "Open", "Öffnen"), "Esc|"+back)
	}
	return s.keyHints("↑↓|"+i18n.T(lang, "Select", "Auswählen"), "Enter|"+i18n.T(lang, "Change / Save", "Ändern / Speichern"), "Esc|"+back)
}

// ---------- settings overlays ----------

func (m *MainModel) settingsOverlay(w, bodyH int, lang string) (string, bool) {
	s := m.styles
	if m.set.applying {
		boxW := w - 8
		if boxW > 62 {
			boxW = 62
		}
		if boxW < 26 {
			boxW = w - 4
		}
		textW := boxW - 8
		if textW < 16 {
			textW = 16
		}
		spinner := spinnerFrame(m.frame)
		if !m.cfg.Interface.Animations {
			spinner = spinnerFrame(-1)
		}
		lines := []string{
			s.accentBold().Render("  " + spinner + " " + i18n.T(lang, "Saved. Applying system changes...", "Gespeichert. Systemänderungen werden angewendet...")),
			"",
		}
		for _, l := range wrapText(i18n.T(lang, "Hostname, timezone, keyboard, security and network preferences are being applied with real system tools.", "Hostname, Zeitzone, Tastatur, Sicherheit und Netzwerk-Einstellungen werden mit echten Systemwerkzeugen angewendet."), textW) {
			lines = append(lines, s.muted().Render(l))
		}
		return s.centeredPanel(i18n.T(lang, "Settings", "Einstellungen"), strings.Join(lines, "\n"), w, bodyH, boxW), true
	}
	switch m.set.overlay {
	case setOverlaySelect:
		if m.set.selectDef == nil || len(m.set.selectOpts) == 0 {
			return "", false
		}
		boxW := w - 8
		if boxW > 60 {
			boxW = 60
		}
		if boxW < 24 {
			boxW = w - 4
		}
		vis := bodyH - 2
		if vis < 1 {
			vis = 1
		}
		if vis > len(m.set.selectOpts) {
			vis = len(m.set.selectOpts)
		}
		start := windowStart(len(m.set.selectOpts), vis, m.set.selectIdx)
		optW := boxW - 2
		var rows []string
		for i := start; i < len(m.set.selectOpts) && i < start+vis; i++ {
			rows = append(rows, s.option(m.set.selectOpts[i].label(lang), i == m.set.selectIdx, true, optW))
		}
		return s.centeredPanel(m.set.selectDef.label(lang), strings.Join(rows, "\n"), w, bodyH, boxW), true

	case setOverlayInput:
		if m.set.inputDef == nil {
			return "", false
		}
		def := *m.set.inputDef
		boxW := w - 8
		if boxW > 64 {
			boxW = 64
		}
		if boxW < 26 {
			boxW = w - 4
		}
		textW := boxW - 8
		if textW < 16 {
			textW = 16
		}
		inputW := boxW - 12
		if inputW < 16 {
			inputW = 16
		}
		if inputW > 48 {
			inputW = 48
		}
		m.set.input.Width = inputW
		var lines []string
		for _, l := range wrapText(def.help(lang), textW-2) {
			lines = append(lines, s.muted().Render(l))
		}
		lines = append(lines, "")
		lines = append(lines, "  "+s.accentBold().Render(def.label(lang)))
		lines = append(lines, "  "+m.set.input.View())
		if m.set.inputErr != "" {
			lines = append(lines, "")
			for _, l := range wrapText(m.set.inputErr, textW-2) {
				lines = append(lines, s.danger().Render(l))
			}
		}
		return s.centeredPanel(i18n.T(lang, "Edit setting", "Einstellung bearbeiten"), strings.Join(lines, "\n"), w, bodyH, boxW), true

	case setOverlayDiscard:
		boxW := w - 8
		if boxW > 58 {
			boxW = 58
		}
		if boxW < 24 {
			boxW = w - 4
		}
		textW := boxW - 8
		if textW < 16 {
			textW = 16
		}
		var lines []string
		for _, l := range wrapText(i18n.T(lang, "You have unsaved changes. Discard them and return to the categories?", "Du hast ungespeicherte Änderungen. Verwerfen und zu den Bereichen zurückkehren?"), textW) {
			lines = append(lines, s.text().Render(l))
		}
		lines = append(lines, "")
		optW := boxW - 6
		lines = append(lines,
			s.option(i18n.T(lang, "No, keep editing", "Nein, weiter bearbeiten"), m.set.confirmIdx == 0, true, optW),
			s.option(i18n.T(lang, "Yes, discard changes", "Ja, Änderungen verwerfen"), m.set.confirmIdx == 1, true, optW),
		)
		return s.centeredPanel(i18n.T(lang, "Discard changes?", "Änderungen verwerfen?"), strings.Join(lines, "\n"), w, bodyH, boxW), true
	}
	return "", false
}

// ---------- settings view ----------

func categoryListLabel(cat settingCategory, lang string) string {
	label := cat.label(lang)
	if cat.soon {
		label += "  [" + i18n.T(lang, "SOON", "BALD") + "]"
	}
	return label
}

func (m *MainModel) renderSettings(w, h int, preview bool, lang string) string {
	s := m.styles
	cats := allSettingCategories()
	if preview {
		intro := i18n.T(lang,
			"Settings are validated, saved atomically to /etc/oldpc2cloud/settings.json and applied where supported.",
			"Einstellungen werden geprüft, atomar in /etc/oldpc2cloud/settings.json gespeichert und angewendet, wo es unterstützt wird.")
		lines := []string{""}
		for _, l := range wrapText(intro, w-6) {
			lines = append(lines, "  "+s.muted().Render(l))
		}
		lines = append(lines, "")
		for _, cat := range cats {
			lines = append(lines, s.option(categoryListLabel(cat, lang), false, true, w))
		}
		if len(lines) > h {
			lines = lines[:h]
		}
		return strings.Join(lines, "\n")
	}
	if m.set.draft == nil {
		m.initSettingsState()
	}
	if m.set.cats == nil {
		m.set.cats = cats
	}
	switch m.set.mode {
	case setModeCategories:
		return m.renderSettingsCategories(w, h, lang)
	default:
		return m.renderSettingsFields(w, h, lang)
	}
}

func (m *MainModel) renderSettingsCategories(w, h int, lang string) string {
	s := m.styles
	intro := i18n.T(lang,
		"Choose a category. Changes are only written when you select Save changes.",
		"Wähle einen Bereich. Änderungen werden erst mit „Änderungen speichern“ geschrieben.")
	lines := []string{""}
	for _, l := range wrapText(intro, w-6) {
		lines = append(lines, "  "+s.muted().Render(l))
	}
	lines = append(lines, "")
	avail := h - len(lines)
	if avail < 1 {
		avail = 1
	}
	cats := m.set.cats
	start := windowStart(len(cats), avail, m.set.catIdx)
	for i := start; i < len(cats) && i < start+avail; i++ {
		lines = append(lines, s.option(categoryListLabel(cats[i], lang), i == m.set.catIdx, true, w))
	}
	if len(lines) > h {
		lines = lines[:h]
	}
	return strings.Join(lines, "\n")
}

func (m *MainModel) renderSettingsFields(w, h int, lang string) string {
	s := m.styles
	cat := m.settingsCategory()
	fields := cat.fields
	editable := hasEditable(fields)
	total := len(fields)
	if editable {
		total++
	}
	if m.set.fieldIdx < 0 {
		m.set.fieldIdx = 0
	}
	if m.set.fieldIdx >= total {
		m.set.fieldIdx = total - 1
	}
	if m.set.fieldIdx < 0 {
		m.set.fieldIdx = 0
	}

	title := categoryListLabel(cat, lang)
	header := "  " + s.accentBold().Render(title)
	if m.set.dirty {
		header += s.warning().Render("   * " + i18n.T(lang, "Unsaved changes", "Ungespeicherte Änderungen"))
	}
	base := []string{"", header, ""}

	var helpLines []string
	if m.set.fieldIdx < len(fields) {
		help := fields[m.set.fieldIdx].help(lang)
		if help != "" {
			for _, l := range wrapText(help, w-6) {
				helpLines = append(helpLines, "  "+s.muted().Render(l))
			}
		}
	}
	var msgLines []string
	if m.set.message != "" {
		style := s.muted()
		switch m.set.msgLevel {
		case 1:
			style = s.success()
		case 2:
			style = s.warning()
		case 3:
			style = s.danger()
		}
		for _, l := range wrapText(m.set.message, w-6) {
			msgLines = append(msgLines, "  "+style.Render(l))
		}
	}

	reserve := 0
	if len(helpLines) > 0 {
		reserve += 1 + len(helpLines)
	}
	if len(msgLines) > 0 {
		reserve += 1 + len(msgLines)
	}
	listH := h - len(base) - reserve
	if listH < 1 {
		listH = 1
	}
	if listH > total {
		listH = total
	}
	start := windowStart(total, listH, m.set.fieldIdx)
	lines := append([]string{}, base...)
	for i := start; i < total && i < start+listH; i++ {
		selected := i == m.set.fieldIdx
		if i < len(fields) {
			def := fields[i]
			row := def.label(lang) + ":  " + m.fieldValue(def, lang)
			lines = append(lines, s.option(row, selected, !def.readOnly, w))
		} else {
			label := i18n.T(lang, "Save changes", "Änderungen speichern")
			if m.set.dirty {
				label += "  *"
			}
			lines = append(lines, s.option(label, selected, true, w))
		}
	}
	if len(helpLines) > 0 {
		lines = append(lines, "")
		lines = append(lines, helpLines...)
	}
	if len(msgLines) > 0 {
		lines = append(lines, "")
		lines = append(lines, msgLines...)
	}
	if len(lines) > h {
		lines = lines[:h]
	}
	return strings.Join(lines, "\n")
}
