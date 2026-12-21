package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"oldpc2cloud/internal/i18n"
	"oldpc2cloud/internal/sysrun"
	"oldpc2cloud/internal/users"
)

type usersView int

const (
	usersViewList usersView = iota
	usersViewDetail
	usersViewForm
	usersViewPassword
	usersViewModules
)

type usersOverlayKind int

const (
	usersOverlayNone usersOverlayKind = iota
	usersOverlayDelete
)

// usersState is the state of the User Management tab. The tab edits the
// shared users.json that every module reads to log users in.
type usersState struct {
	file    *users.File
	loadErr string
	view    usersView

	listIdx   int
	selName   string
	detailIdx int

	formFocus     int
	usernameInput textinput.Model
	passwordInput textinput.Model
	confirmInput  textinput.Model
	formErr       string

	pwFocus int
	pwErr   string

	moduleIdx int

	overlay    usersOverlayKind
	confirmIdx int
	notice     string
	errMsg     string
}

func (m *MainModel) newUsersInput(placeholder string, limit int, hidden bool) textinput.Model {
	ti := textinput.New()
	ti.Prompt = ""
	ti.Placeholder = placeholder
	ti.CharLimit = limit
	ti.Width = 36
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

func (m *MainModel) resetUsersInputs() {
	lang := m.cfg.System.Language
	m.usr.usernameInput = m.newUsersInput(i18n.T(lang, "username", "Benutzername"), 32, false)
	m.usr.passwordInput = m.newUsersInput(i18n.T(lang, "at least 8 characters", "mindestens 8 Zeichen"), 128, true)
	m.usr.confirmInput = m.newUsersInput(i18n.T(lang, "repeat password", "Passwort wiederholen"), 128, true)
	m.resizeUsersInputs()
}

func (m *MainModel) resizeUsersInputs() {
	w := m.width - 42
	if w < 16 {
		w = 16
	}
	if w > 44 {
		w = 44
	}
	m.usr.usernameInput.Width = w
	m.usr.passwordInput.Width = w
	m.usr.confirmInput.Width = w
}

func (m *MainModel) initUsersState() tea.Cmd {
	m.usr = usersState{view: usersViewList}
	m.resetUsersInputs()
	m.reloadUsers()
	return nil
}

func (m *MainModel) reloadUsers() {
	f, err := users.Load(m.env.Paths.UsersFile())
	if err != nil {
		m.usr.file = nil
		m.usr.loadErr = err.Error()
		return
	}
	m.usr.file = f
	m.usr.loadErr = ""
}

func (m *MainModel) saveUsers() error {
	if err := users.Save(m.env.Paths.UsersFile(), m.usr.file); err != nil {
		return err
	}
	m.reloadUsers()
	return nil
}

// usersList returns the accounts in display order: administrator first, then
// alphabetically.
func (m *MainModel) usersList() []users.User {
	if m.usr.file == nil {
		return nil
	}
	list := append([]users.User(nil), m.usr.file.Users...)
	sort.SliceStable(list, func(i, j int) bool {
		ai, aj := list[i].Role == users.RoleAdmin, list[j].Role == users.RoleAdmin
		if ai != aj {
			return ai
		}
		return list[i].Username < list[j].Username
	})
	return list
}

func (m *MainModel) clampUsersListIdx() {
	maxIdx := len(m.usersList())
	if maxIdx < 0 {
		maxIdx = 0
	}
	if m.usr.listIdx < 0 {
		m.usr.listIdx = 0
	}
	if m.usr.listIdx > maxIdx {
		m.usr.listIdx = maxIdx
	}
}

func userRoleLabel(role, lang string) string {
	if role == users.RoleAdmin {
		return i18n.T(lang, "Administrator", "Administrator")
	}
	return i18n.T(lang, "User", "Benutzer")
}

func userAllowedModulesLabel(u users.User, lang string) string {
	if u.Role == users.RoleAdmin {
		return i18n.T(lang, "All modules", "Alle Module")
	}
	for _, mod := range u.Modules {
		if mod == users.AllModules {
			return i18n.T(lang, "All modules", "Alle Module")
		}
	}
	if len(u.Modules) == 0 {
		return i18n.T(lang, "No modules", "Keine Module")
	}
	return strings.Join(u.Modules, ", ")
}

func (m *MainModel) userActionLabels(lang string) []string {
	return []string{
		i18n.T(lang, "Set password", "Passwort setzen"),
		i18n.T(lang, "Manage modules", "Module verwalten"),
		i18n.T(lang, "Delete user", "Benutzer löschen"),
	}
}

func (m *MainModel) userActionEnabled(u users.User, idx int) bool {
	if u.Role == users.RoleAdmin {
		// The server administrator always has access to all modules and
		// cannot be deleted. Only the password can be changed.
		return idx == 0
	}
	return idx >= 0 && idx <= 2
}

type userModuleOption struct {
	id        string
	name      string
	installed bool
	allowed   bool
}

func (m *MainModel) userModuleOptions(u users.User) []userModuleOption {
	allowed := map[string]bool{}
	for _, id := range u.Modules {
		allowed[id] = true
	}
	opts := make([]userModuleOption, 0, len(m.modules)+len(u.Modules))
	seen := map[string]bool{}
	for _, mod := range m.modules {
		seen[mod.ID] = true
		opts = append(opts, userModuleOption{
			id:        mod.ID,
			name:      mod.Name,
			installed: true,
			allowed:   allowed[mod.ID],
		})
	}
	// Keep permissions for modules that are currently not installed visible
	// so they can be reviewed and removed.
	for _, id := range u.Modules {
		if id == users.AllModules || seen[id] {
			continue
		}
		seen[id] = true
		opts = append(opts, userModuleOption{id: id, installed: false, allowed: allowed[id]})
	}
	sort.SliceStable(opts, func(i, j int) bool {
		if opts[i].installed != opts[j].installed {
			return opts[i].installed
		}
		ni, nj := strings.ToLower(opts[i].name), strings.ToLower(opts[j].name)
		if ni == "" {
			ni = opts[i].id
		}
		if nj == "" {
			nj = opts[j].id
		}
		if ni != nj {
			return ni < nj
		}
		return opts[i].id < opts[j].id
	})
	return opts
}

func (m *MainModel) openCreateUser(lang string) {
	m.usr.view = usersViewForm
	m.usr.formFocus = 0
	m.usr.formErr = ""
	m.usr.notice = ""
	m.usr.errMsg = ""
	m.usr.usernameInput.SetValue("")
	m.usr.passwordInput.SetValue("")
	m.usr.confirmInput.SetValue("")
	m.focusUserForm(0)
}

func (m *MainModel) openUserDetail(name string) {
	m.usr.selName = name
	m.usr.view = usersViewDetail
	m.usr.detailIdx = 0
	m.usr.notice = ""
	m.usr.errMsg = ""
}

func (m *MainModel) focusUserForm(i int) {
	if i < 0 {
		i = 0
	}
	if i > 2 {
		i = 2
	}
	m.usr.formFocus = i
	m.usr.usernameInput.Blur()
	m.usr.passwordInput.Blur()
	m.usr.confirmInput.Blur()
	switch i {
	case 0:
		m.usr.usernameInput.Focus()
	case 1:
		m.usr.passwordInput.Focus()
	case 2:
		m.usr.confirmInput.Focus()
	}
}

func (m *MainModel) focusUserPassword(i int) {
	m.usr.pwFocus = i & 1
	m.usr.usernameInput.Blur()
	m.usr.passwordInput.Blur()
	m.usr.confirmInput.Blur()
	if m.usr.pwFocus == 0 {
		m.usr.passwordInput.Focus()
	} else {
		m.usr.confirmInput.Focus()
	}
}

func (m *MainModel) openUserPassword(lang string) {
	m.usr.view = usersViewPassword
	m.usr.pwErr = ""
	m.usr.passwordInput.SetValue("")
	m.usr.confirmInput.SetValue("")
	m.focusUserPassword(0)
}

func (m *MainModel) blurUsersInputs() {
	m.usr.usernameInput.Blur()
	m.usr.passwordInput.Blur()
	m.usr.confirmInput.Blur()
}

func (m *MainModel) submitCreateUser(lang string) tea.Cmd {
	username := strings.TrimSpace(m.usr.usernameInput.Value())
	password := m.usr.passwordInput.Value()
	confirm := m.usr.confirmInput.Value()
	switch {
	case users.ValidateUsername(username) != nil:
		m.usr.formErr = i18n.T(lang,
			"Use 1-32 lowercase letters, digits, underscores or hyphens, starting with a letter or underscore. System names such as root are not allowed.",
			"Nutze 1-32 Kleinbuchstaben, Ziffern, Unterstriche oder Bindestriche, beginnend mit einem Buchstaben oder Unterstrich. Systemnamen wie root sind nicht erlaubt.")
		return nil
	case m.usr.file != nil:
		if _, exists := m.usr.file.Find(username); exists {
			m.usr.formErr = i18n.T(lang, "This username is already in use.", "Dieser Benutzername ist bereits vergeben.")
			return nil
		}
	}
	if users.ValidatePassword(username, password) != nil {
		m.usr.formErr = i18n.T(lang,
			"Use a password with at least 8 characters, including at least one letter and one digit.",
			"Nutze ein Passwort mit mindestens 8 Zeichen, darunter mindestens ein Buchstabe und eine Ziffer.")
		return nil
	}
	if password != confirm {
		m.usr.formErr = i18n.T(lang, "The passwords do not match.", "Die Passwörter stimmen nicht überein.")
		return nil
	}
	if m.usr.file == nil {
		m.usr.formErr = i18n.T(lang, "The user list is not available.", "Die Benutzerliste ist nicht verfügbar.")
		return nil
	}
	if _, err := m.usr.file.AddUser(username, password, nil); err != nil {
		m.usr.formErr = shortError(err, 160)
		return nil
	}
	if err := m.saveUsers(); err != nil {
		m.reloadUsers()
		m.usr.formErr = i18n.T(lang, "The user could not be saved: ", "Der Benutzer konnte nicht gespeichert werden: ") + shortError(err, 160)
		return nil
	}
	m.usr.usernameInput.SetValue("")
	m.usr.passwordInput.SetValue("")
	m.usr.confirmInput.SetValue("")
	m.blurUsersInputs()
	m.openUserDetail(username)
	m.usr.notice = fmt.Sprintf(i18n.T(lang,
		"User %s was created. Choose the modules the user may use.",
		"Benutzer %s wurde erstellt. Lege jetzt fest, welche Module er nutzen darf."), username)
	return nil
}

func (m *MainModel) submitUserPassword(lang, username string) tea.Cmd {
	password := m.usr.passwordInput.Value()
	confirm := m.usr.confirmInput.Value()
	if users.ValidatePassword(username, password) != nil {
		m.usr.pwErr = i18n.T(lang,
			"Use a password with at least 8 characters, including at least one letter and one digit.",
			"Nutze ein Passwort mit mindestens 8 Zeichen, darunter mindestens ein Buchstabe und eine Ziffer.")
		return nil
	}
	if password != confirm {
		m.usr.pwErr = i18n.T(lang, "The passwords do not match.", "Die Passwörter stimmen nicht überein.")
		return nil
	}
	if m.usr.file == nil {
		m.usr.pwErr = i18n.T(lang, "The user list is not available.", "Die Benutzerliste ist nicht verfügbar.")
		return nil
	}
	u, ok := m.usr.file.Find(username)
	if !ok {
		m.usr.pwErr = i18n.T(lang, "The user no longer exists.", "Der Benutzer existiert nicht mehr.")
		return nil
	}
	if u.Role == users.RoleAdmin && m.env.System != nil && m.env.Runner != nil {
		if _, guarded := m.env.Runner.(sysrun.GuardedRunner); !guarded {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := m.env.System.SetAdminPassword(ctx, username, password); err != nil {
				m.usr.pwErr = i18n.T(lang, "The system password could not be changed: ", "Das Systempasswort konnte nicht geändert werden: ") + shortError(err, 160)
				return nil
			}
		}
	}
	if err := m.usr.file.SetPassword(username, password); err != nil {
		m.usr.pwErr = shortError(err, 160)
		return nil
	}
	if err := m.saveUsers(); err != nil {
		m.reloadUsers()
		m.usr.pwErr = i18n.T(lang, "The password could not be saved: ", "Das Passwort konnte nicht gespeichert werden: ") + shortError(err, 160)
		return nil
	}
	m.usr.passwordInput.SetValue("")
	m.usr.confirmInput.SetValue("")
	m.blurUsersInputs()
	m.usr.view = usersViewDetail
	m.usr.notice = fmt.Sprintf(i18n.T(lang, "The password for %s was updated.", "Das Passwort für %s wurde geändert."), username)
	m.usr.errMsg = ""
	return nil
}

func (m *MainModel) toggleUserModule(lang, username string) tea.Cmd {
	if m.usr.file == nil {
		return nil
	}
	u, ok := m.usr.file.Find(username)
	if !ok || u.Role == users.RoleAdmin {
		return nil
	}
	opts := m.userModuleOptions(*u)
	if m.usr.moduleIdx < 0 || m.usr.moduleIdx >= len(opts) {
		return nil
	}
	opt := opts[m.usr.moduleIdx]
	mods := make([]string, 0, len(u.Modules)+1)
	for _, id := range u.Modules {
		if id == users.AllModules {
			continue
		}
		if id == opt.id && opt.allowed {
			continue
		}
		mods = append(mods, id)
	}
	if !opt.allowed {
		mods = append(mods, opt.id)
	}
	if err := m.usr.file.SetModules(username, mods); err != nil {
		m.usr.errMsg = shortError(err, 160)
		return nil
	}
	if err := m.saveUsers(); err != nil {
		m.reloadUsers()
		m.usr.errMsg = i18n.T(lang, "The permissions could not be saved: ", "Die Berechtigungen konnten nicht gespeichert werden: ") + shortError(err, 160)
		return nil
	}
	m.usr.notice = i18n.T(lang, "Permissions saved.", "Berechtigungen gespeichert.")
	m.usr.errMsg = ""
	return nil
}

func (m *MainModel) deleteSelectedUser(lang string) tea.Cmd {
	username := m.usr.selName
	m.usr.overlay = usersOverlayNone
	if m.usr.file == nil {
		return nil
	}
	if err := m.usr.file.DeleteUser(username); err != nil {
		m.usr.errMsg = i18n.T(lang, "The user cannot be deleted: ", "Der Benutzer kann nicht gelöscht werden: ") + shortError(err, 160)
		return nil
	}
	if err := m.saveUsers(); err != nil {
		m.reloadUsers()
		m.usr.errMsg = i18n.T(lang, "The user could not be deleted: ", "Der Benutzer konnte nicht gelöscht werden: ") + shortError(err, 160)
		return nil
	}
	m.usr.view = usersViewList
	m.usr.selName = ""
	m.usr.detailIdx = 0
	m.clampUsersListIdx()
	m.usr.errMsg = ""
	m.usr.notice = fmt.Sprintf(i18n.T(lang, "User %s was deleted.", "Benutzer %s wurde gelöscht."), username)
	return nil
}

// updateUsersKey handles keys of the User Management tab. back=true asks to
// leave the tab.
func (m *MainModel) updateUsersKey(msg tea.KeyMsg) (bool, tea.Cmd) {
	lang := m.cfg.System.Language
	key := msg.String()

	if m.usr.loadErr != "" {
		if key == "esc" || key == "backspace" {
			return true, nil
		}
		return false, nil
	}

	if m.usr.overlay == usersOverlayDelete {
		switch key {
		case "left", "right", "up", "down", "tab", "shift+tab":
			m.usr.confirmIdx = 1 - m.usr.confirmIdx
		case "enter":
			if m.usr.confirmIdx == 0 {
				m.usr.overlay = usersOverlayNone
				return false, nil
			}
			return false, m.deleteSelectedUser(lang)
		case "esc":
			m.usr.overlay = usersOverlayNone
		}
		return false, nil
	}

	switch m.usr.view {
	case usersViewList:
		list := m.usersList()
		total := len(list) + 1 // synthetic "Create new user" row
		m.clampUsersListIdx()
		switch key {
		case "up", "k":
			if m.usr.listIdx > 0 {
				m.usr.listIdx--
			}
		case "down", "j":
			if m.usr.listIdx < total-1 {
				m.usr.listIdx++
			}
		case "enter":
			m.usr.notice = ""
			m.usr.errMsg = ""
			if m.usr.listIdx >= len(list) {
				m.openCreateUser(lang)
				return false, nil
			}
			m.openUserDetail(list[m.usr.listIdx].Username)
		case "esc", "backspace":
			return true, nil
		}
		return false, nil

	case usersViewDetail:
		u, ok := m.usr.file.Find(m.usr.selName)
		if !ok {
			m.usr.view = usersViewList
			m.usr.selName = ""
			return false, nil
		}
		switch key {
		case "up", "k":
			if m.usr.detailIdx > 0 {
				m.usr.detailIdx--
				m.usr.errMsg = ""
				m.usr.notice = ""
			}
		case "down", "j":
			if m.usr.detailIdx < 2 {
				m.usr.detailIdx++
				m.usr.errMsg = ""
				m.usr.notice = ""
			}
		case "enter":
			m.usr.notice = ""
			m.usr.errMsg = ""
			if !m.userActionEnabled(*u, m.usr.detailIdx) {
				m.usr.errMsg = i18n.T(lang,
					"The server administrator always has access to all modules and cannot be deleted.",
					"Der Server-Administrator hat immer Zugriff auf alle Module und kann nicht gelöscht werden.")
				return false, nil
			}
			switch m.usr.detailIdx {
			case 0:
				m.openUserPassword(lang)
			case 1:
				m.usr.view = usersViewModules
				m.usr.moduleIdx = 0
				m.usr.notice = ""
				m.usr.errMsg = ""
			case 2:
				m.usr.overlay = usersOverlayDelete
				m.usr.confirmIdx = 0
			}
		case "esc", "backspace":
			m.usr.view = usersViewList
			m.usr.selName = ""
			m.usr.detailIdx = 0
			m.usr.notice = ""
			m.usr.errMsg = ""
		}
		return false, nil

	case usersViewForm:
		switch key {
		case "esc", "backspace":
			m.usr.formErr = ""
			m.blurUsersInputs()
			m.usr.view = usersViewList
			return false, nil
		case "up", "shift+tab":
			m.usr.formErr = ""
			m.focusUserForm(m.usr.formFocus - 1)
			return false, nil
		case "down", "tab":
			m.usr.formErr = ""
			m.focusUserForm(m.usr.formFocus + 1)
			return false, nil
		case "enter":
			if m.usr.formFocus < 2 {
				m.usr.formErr = ""
				m.focusUserForm(m.usr.formFocus + 1)
				return false, nil
			}
			return false, m.submitCreateUser(lang)
		}
		var cmd tea.Cmd
		switch m.usr.formFocus {
		case 0:
			m.usr.usernameInput, cmd = m.usr.usernameInput.Update(msg)
		case 1:
			m.usr.passwordInput, cmd = m.usr.passwordInput.Update(msg)
		case 2:
			m.usr.confirmInput, cmd = m.usr.confirmInput.Update(msg)
		}
		return false, cmd

	case usersViewPassword:
		switch key {
		case "esc", "backspace":
			m.usr.pwErr = ""
			m.usr.passwordInput.SetValue("")
			m.usr.confirmInput.SetValue("")
			m.blurUsersInputs()
			m.usr.view = usersViewDetail
			return false, nil
		case "up", "shift+tab", "down", "tab":
			m.usr.pwErr = ""
			m.focusUserPassword(m.usr.pwFocus + 1)
			return false, nil
		case "enter":
			if m.usr.pwFocus == 0 {
				m.usr.pwErr = ""
				m.focusUserPassword(1)
				return false, nil
			}
			return false, m.submitUserPassword(lang, m.usr.selName)
		}
		var cmd tea.Cmd
		if m.usr.pwFocus == 0 {
			m.usr.passwordInput, cmd = m.usr.passwordInput.Update(msg)
		} else {
			m.usr.confirmInput, cmd = m.usr.confirmInput.Update(msg)
		}
		return false, cmd

	case usersViewModules:
		u, ok := m.usr.file.Find(m.usr.selName)
		if !ok {
			m.usr.view = usersViewList
			m.usr.selName = ""
			return false, nil
		}
		opts := m.userModuleOptions(*u)
		switch key {
		case "up", "k":
			if m.usr.moduleIdx > 0 {
				m.usr.moduleIdx--
				m.usr.errMsg = ""
			}
		case "down", "j":
			if m.usr.moduleIdx < len(opts)-1 {
				m.usr.moduleIdx++
				m.usr.errMsg = ""
			}
		case " ", "enter", "x":
			return false, m.toggleUserModule(lang, u.Username)
		case "esc", "backspace":
			m.usr.view = usersViewDetail
			m.usr.notice = ""
			m.usr.errMsg = ""
			m.usr.detailIdx = 0
			return false, nil
		}
		return false, nil
	}
	return false, nil
}

func (m *MainModel) usersFormRow(label string, input *textinput.Model, focused bool, labelW int) string {
	s := m.styles
	marker := "  "
	labelStyled := s.muted().Render(fit(label, labelW-1))
	if focused {
		marker = s.accentBold().Render("> ")
		labelStyled = s.accentBold().Render(fit(label, labelW-1))
	}
	return marker + labelStyled + " " + input.View()
}

func (m *MainModel) renderUsers(w, h int, preview bool, lang string) string {
	s := m.styles
	if preview {
		lines := []string{""}
		intro := i18n.T(lang,
			"Create users, set passwords and choose which modules each user may use. The server administrator from first-time setup is always an administrator for all modules.",
			"Lege Benutzer an, setze Passwörter und bestimme, welche Module jeder Benutzer nutzen darf. Der Server-Administrator aus der Ersteinrichtung ist immer Administrator für alle Module.")
		for _, l := range wrapText(intro, w-6) {
			lines = append(lines, "  "+s.muted().Render(l))
		}
		lines = append(lines, "")
		for _, l := range wrapText(i18n.T(lang, "Shared list for modules: ", "Gemeinsame Liste für Module: ")+m.env.Paths.UsersFile(), w-6) {
			lines = append(lines, "  "+s.text().Render(l))
		}
		lines = append(lines, "")
		for _, l := range wrapText(i18n.T(lang,
			"Press Enter to open User Management.",
			"Drücke die Eingabetaste, um die Benutzerverwaltung zu öffnen."), w-6) {
			lines = append(lines, "  "+s.muted().Render(l))
		}
		return strings.Join(lines, "\n")
	}
	if m.usr.loadErr != "" {
		lines := []string{
			"",
			"  " + s.danger().Render(i18n.T(lang, "The shared user list could not be read:", "Die gemeinsame Benutzerliste konnte nicht gelesen werden:")),
		}
		for _, l := range wrapText(m.usr.loadErr, w-6) {
			lines = append(lines, "  "+s.danger().Render(l))
		}
		for _, l := range wrapText(i18n.T(lang, "The file was not changed. Fix or remove the file, then open this tab again.", "Die Datei wurde nicht verändert. Repariere oder entferne die Datei und öffne diesen Tab erneut."), w-6) {
			lines = append(lines, "", "  "+s.muted().Render(l))
		}
		return strings.Join(lines, "\n")
	}
	if m.usr.file == nil {
		return "  " + s.muted().Render(i18n.T(lang, "Loading users...", "Benutzer werden geladen..."))
	}
	switch m.usr.view {
	case usersViewDetail:
		return m.renderUserDetail(w, h, lang)
	case usersViewForm:
		return m.renderUserForm(w, h, lang)
	case usersViewPassword:
		return m.renderUserPassword(w, h, lang)
	case usersViewModules:
		return m.renderUserModules(w, h, lang)
	default:
		return m.renderUsersList(w, h, lang)
	}
}

func (m *MainModel) renderUsersList(w, h int, lang string) string {
	s := m.styles
	list := m.usersList()
	total := len(list) + 1
	m.clampUsersListIdx()

	header := "  " + s.muted().Render(fmt.Sprintf(i18n.T(lang, "Users (%d)", "Benutzer (%d)"), len(list)))
	var info []string
	if m.usr.notice != "" {
		for _, l := range wrapText(m.usr.notice, w-6) {
			info = append(info, "  "+s.success().Render(l))
		}
	}
	if m.usr.errMsg != "" {
		for _, l := range wrapText(m.usr.errMsg, w-6) {
			info = append(info, "  "+s.danger().Render(l))
		}
	}
	info = append(info, "")
	for _, l := range wrapText(i18n.T(lang,
		"Users log in to the installed modules with this username and password. Choose for each user which modules are allowed.",
		"Benutzer melden sich bei den installierten Modulen mit diesem Benutzernamen und Passwort an. Lege für jeden Benutzer fest, welche Module erlaubt sind."), w-6) {
		info = append(info, "  "+s.muted().Render(l))
	}
	for _, l := range wrapText(i18n.T(lang, "Shared list for modules: ", "Gemeinsame Liste für Module: ")+m.env.Paths.UsersFile(), w-6) {
		info = append(info, "  "+s.muted().Render(l))
	}

	listH := h - 1 - len(info) - 1
	if listH < 1 {
		listH = 1
	}
	if listH > total {
		listH = total
	}
	start := windowStart(total, listH, m.usr.listIdx)
	lines := []string{header}
	for i := start; i < total && i < start+listH; i++ {
		if i < len(list) {
			u := list[i]
			label := fmt.Sprintf("%s  [%s]  %s", u.Username, userRoleLabel(u.Role, lang), userAllowedModulesLabel(u, lang))
			lines = append(lines, s.option(label, i == m.usr.listIdx, true, w))
		} else {
			lines = append(lines, s.option(i18n.T(lang, "Create new user", "Neuen Benutzer erstellen"), i == m.usr.listIdx, true, w))
		}
	}
	lines = append(lines, info...)
	if len(lines) > h {
		lines = lines[:h]
	}
	return strings.Join(lines, "\n")
}

func (m *MainModel) renderUserDetail(w, h int, lang string) string {
	s := m.styles
	u, ok := m.usr.file.Find(m.usr.selName)
	if !ok {
		return m.renderUsersList(w, h, lang)
	}
	lines := []string{
		"",
		"  " + s.bold().Render(u.Username) + "  " + s.muted().Render("["+userRoleLabel(u.Role, lang)+"]"),
		"",
	}
	passwordState := i18n.T(lang, "set", "gesetzt")
	if u.PasswordHash == "" {
		passwordState = i18n.T(lang, "not set yet", "noch nicht gesetzt")
	}
	labelW := 12
	lines = append(lines, kvLines(i18n.T(lang, "Password", "Passwort"), passwordState, labelW, w, s)...)
	lines = append(lines, kvLines(i18n.T(lang, "Modules", "Module"), userAllowedModulesLabel(*u, lang), labelW, w, s)...)
	if u.Role == users.RoleAdmin {
		lines = append(lines, "")
		for _, l := range wrapText(i18n.T(lang,
			"The server administrator always has access to all modules. This account cannot be deleted.",
			"Der Server-Administrator hat immer Zugriff auf alle Module. Dieses Konto kann nicht gelöscht werden."), w-6) {
			lines = append(lines, "  "+s.muted().Render(l))
		}
	}
	lines = append(lines, "")
	for i, label := range m.userActionLabels(lang) {
		lines = append(lines, s.option(label, i == m.usr.detailIdx, m.userActionEnabled(*u, i), w))
	}
	if m.usr.notice != "" {
		lines = append(lines, "")
		for _, l := range wrapText(m.usr.notice, w-6) {
			lines = append(lines, "  "+s.success().Render(l))
		}
	}
	if m.usr.errMsg != "" {
		lines = append(lines, "")
		for _, l := range wrapText(m.usr.errMsg, w-6) {
			lines = append(lines, "  "+s.danger().Render(l))
		}
	}
	if len(lines) > h {
		lines = lines[:h]
	}
	return strings.Join(lines, "\n")
}

func (m *MainModel) renderUserForm(w, h int, lang string) string {
	s := m.styles
	lines := []string{
		"",
		"  " + s.bold().Render(i18n.T(lang, "Create new user", "Neuen Benutzer erstellen")),
		"",
	}
	labelW := 21
	lines = append(lines,
		m.usersFormRow(i18n.T(lang, "Username", "Benutzername"), &m.usr.usernameInput, m.usr.formFocus == 0, labelW),
		m.usersFormRow(i18n.T(lang, "Password", "Passwort"), &m.usr.passwordInput, m.usr.formFocus == 1, labelW),
		m.usersFormRow(i18n.T(lang, "Repeat password", "Passwort wiederholen"), &m.usr.confirmInput, m.usr.formFocus == 2, labelW),
		"",
	)
	for _, l := range wrapText(i18n.T(lang,
		"At least 8 characters with a letter and a digit. Input is hidden. The new user starts without module access; you choose the modules next.",
		"Mindestens 8 Zeichen mit einem Buchstaben und einer Ziffer. Die Eingabe ist verborgen. Der neue Benutzer startet ohne Modulzugriff; die Module wählst du als Nächstes."), w-6) {
		lines = append(lines, "  "+s.muted().Render(l))
	}
	if m.usr.formErr != "" {
		lines = append(lines, "")
		for _, l := range wrapText(m.usr.formErr, w-6) {
			lines = append(lines, "  "+s.danger().Render(l))
		}
	}
	if len(lines) > h {
		lines = lines[:h]
	}
	return strings.Join(lines, "\n")
}

func (m *MainModel) renderUserPassword(w, h int, lang string) string {
	s := m.styles
	lines := []string{
		"",
		"  " + s.bold().Render(fmt.Sprintf(i18n.T(lang, "Set a new password for %s", "Neues Passwort für %s festlegen"), m.usr.selName)),
		"",
	}
	labelW := 21
	lines = append(lines,
		m.usersFormRow(i18n.T(lang, "New password", "Neues Passwort"), &m.usr.passwordInput, m.usr.pwFocus == 0, labelW),
		m.usersFormRow(i18n.T(lang, "Repeat password", "Passwort wiederholen"), &m.usr.confirmInput, m.usr.pwFocus == 1, labelW),
		"",
	)
	for _, l := range wrapText(i18n.T(lang,
		"At least 8 characters with a letter and a digit. Input is hidden.",
		"Mindestens 8 Zeichen mit einem Buchstaben und einer Ziffer. Die Eingabe ist verborgen."), w-6) {
		lines = append(lines, "  "+s.muted().Render(l))
	}
	if m.usr.selName != "" {
		if u, ok := m.usr.file.Find(m.usr.selName); ok && u.Role == users.RoleAdmin {
			for _, l := range wrapText(i18n.T(lang,
				"The password of the server administrator is also updated for the system account.",
				"Das Passwort des Server-Administrators wird auch für das Systemkonto aktualisiert."), w-6) {
				lines = append(lines, "  "+s.muted().Render(l))
			}
		}
	}
	if m.usr.pwErr != "" {
		lines = append(lines, "")
		for _, l := range wrapText(m.usr.pwErr, w-6) {
			lines = append(lines, "  "+s.danger().Render(l))
		}
	}
	if len(lines) > h {
		lines = lines[:h]
	}
	return strings.Join(lines, "\n")
}

func (m *MainModel) renderUserModules(w, h int, lang string) string {
	s := m.styles
	u, ok := m.usr.file.Find(m.usr.selName)
	if !ok {
		return m.renderUsersList(w, h, lang)
	}
	lines := []string{
		"",
		"  " + s.bold().Render(fmt.Sprintf(i18n.T(lang, "Modules for %s", "Module für %s"), u.Username)),
		"",
	}
	opts := m.userModuleOptions(*u)
	if len(opts) == 0 {
		for _, l := range wrapText(i18n.T(lang,
			"No modules are installed. Install modules in the App Store first.",
			"Es sind keine Module installiert. Installiere zuerst Module im App Store."), w-6) {
			lines = append(lines, "  "+s.muted().Render(l))
		}
	} else {
		if m.usr.moduleIdx < 0 {
			m.usr.moduleIdx = 0
		}
		if m.usr.moduleIdx >= len(opts) {
			m.usr.moduleIdx = len(opts) - 1
		}
		for i, opt := range opts {
			box := "[ ] "
			if opt.allowed {
				box = "[x] "
			}
			name := opt.name
			if name == "" {
				name = opt.id
			}
			label := box + name + " (" + opt.id + ")"
			if !opt.installed {
				label += "  -  " + i18n.T(lang, "not installed", "nicht installiert")
			}
			lines = append(lines, s.option(label, i == m.usr.moduleIdx, true, w))
		}
		lines = append(lines, "")
		for _, l := range wrapText(i18n.T(lang,
			"Enter or Space switches access on or off and saves immediately. Without a check mark the user cannot log in to that module.",
			"Eingabe oder Leertaste schaltet den Zugriff ein oder aus und speichert sofort. Ohne Haken kann sich der Benutzer nicht bei diesem Modul anmelden."), w-6) {
			lines = append(lines, "  "+s.muted().Render(l))
		}
	}
	if m.usr.notice != "" {
		lines = append(lines, "")
		for _, l := range wrapText(m.usr.notice, w-6) {
			lines = append(lines, "  "+s.success().Render(l))
		}
	}
	if m.usr.errMsg != "" {
		lines = append(lines, "")
		for _, l := range wrapText(m.usr.errMsg, w-6) {
			lines = append(lines, "  "+s.danger().Render(l))
		}
	}
	if len(lines) > h {
		lines = lines[:h]
	}
	return strings.Join(lines, "\n")
}

// usersOverlay renders the delete confirmation modal.
func (m *MainModel) usersOverlay(w, bodyH int, lang string) (string, bool) {
	if m.usr.overlay != usersOverlayDelete {
		return "", false
	}
	s := m.styles
	boxW := w - 8
	if boxW > 64 {
		boxW = 64
	}
	if boxW < 28 {
		boxW = w - 4
	}
	textW := boxW - 8
	if textW < 16 {
		textW = 16
	}
	var lines []string
	for _, l := range wrapText(fmt.Sprintf(i18n.T(lang, "Delete user %s?", "Benutzer %s löschen?"), m.usr.selName), textW) {
		lines = append(lines, s.bold().Render(l))
	}
	lines = append(lines, "")
	for _, l := range wrapText(i18n.T(lang,
		"The user is removed from the shared list and can no longer log in to any module. This cannot be undone.",
		"Der Benutzer wird aus der gemeinsamen Liste entfernt und kann sich bei keinem Modul mehr anmelden. Das kann nicht rückgängig gemacht werden."), textW) {
		lines = append(lines, s.text().Render(l))
	}
	lines = append(lines, "")
	optW := boxW - 6
	lines = append(lines,
		s.option(i18n.T(lang, "No, keep the user", "Nein, Benutzer behalten"), m.usr.confirmIdx == 0, true, optW),
		s.option(i18n.T(lang, "Yes, delete the user", "Ja, Benutzer löschen"), m.usr.confirmIdx == 1, true, optW),
	)
	return s.centeredPanel(i18n.T(lang, "Delete user?", "Benutzer löschen?"), strings.Join(lines, "\n"), w, bodyH, boxW), true
}

func (m *MainModel) usersFooter(lang string) string {
	s := m.styles
	if m.usr.loadErr != "" {
		return s.keyHints("Esc|" + i18n.T(lang, "Back", "Zurück"))
	}
	if m.usr.overlay == usersOverlayDelete {
		return s.keyHints(
			"← →|"+i18n.T(lang, "Choose", "Auswählen"),
			"Enter|"+i18n.T(lang, "Confirm", "Bestätigen"),
			"Esc|"+i18n.T(lang, "Cancel", "Abbrechen"),
		)
	}
	back := i18n.T(lang, "Back", "Zurück")
	switch m.usr.view {
	case usersViewList:
		return s.keyHints(
			"↑↓|"+i18n.T(lang, "Select", "Auswählen"),
			"Enter|"+i18n.T(lang, "Open / Create", "Öffnen / Erstellen"),
			"Esc|"+back,
		)
	case usersViewDetail:
		return s.keyHints(
			"↑↓|"+i18n.T(lang, "Select", "Auswählen"),
			"Enter|"+i18n.T(lang, "Run", "Ausführen"),
			"Esc|"+back,
		)
	case usersViewForm:
		return s.keyHints(
			"↑↓|"+i18n.T(lang, "Field", "Feld"),
			"Enter|"+i18n.T(lang, "Next / Create", "Weiter / Erstellen"),
			"Esc|"+i18n.T(lang, "Cancel", "Abbrechen"),
		)
	case usersViewPassword:
		return s.keyHints(
			"↑↓|"+i18n.T(lang, "Field", "Feld"),
			"Enter|"+i18n.T(lang, "Next / Save", "Weiter / Speichern"),
			"Esc|"+i18n.T(lang, "Cancel", "Abbrechen"),
		)
	case usersViewModules:
		return s.keyHints(
			"↑↓|"+i18n.T(lang, "Select", "Auswählen"),
			"Enter / Space|"+i18n.T(lang, "Toggle", "Umschalten"),
			"Esc|"+back,
		)
	}
	return s.keyHints("Esc|" + back)
}
