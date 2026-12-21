package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/testutil"
	"oldpc2cloud/internal/users"
)

func usersMenuIndex(m *MainModel) int {
	for i, it := range m.menuItems() {
		if it.target == targetUsers {
			return i
		}
	}
	return -1
}

func openUsersTabFromMenu(t *testing.T, m *MainModel, checkPreview string) {
	t.Helper()
	idx := usersMenuIndex(m)
	if idx < 0 {
		t.Fatal("menu has no User Management entry")
	}
	keys := make([]tea.KeyType, 0, idx+1)
	for i := 0; i < idx; i++ {
		keys = append(keys, tea.KeyDown)
	}
	pressKeys(m, keys...)
	if checkPreview != "" {
		mustContain(t, stripANSI(m.View(100, 30)), checkPreview, "user management preview")
	}
	pressKeys(m, tea.KeyEnter)
	if !m.focusContent || m.activeTarget != targetUsers {
		t.Fatalf("user management not open: focus=%v target=%v", m.focusContent, m.activeTarget)
	}
}

func TestUserManagementLifecycle(t *testing.T) {
	runner := &testutil.FakeRunner{}
	env, p := newTestEnv(t, runner)
	writeAccountFiles(t, p)
	if err := os.WriteFile(p.Host("/etc/passwd"), []byte("root:x:0:0:root:/root:/bin/bash\nalice:x:1000:1000::/home/alice:/bin/bash\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeTestModule(t, p, "file-cloud", "File Cloud", "1.0.0", nil, true, false)
	writeTestModule(t, p, "notes", "Notes", "1.0.0", nil, true, false)
	m := seedMain(t, env, func(c *config.Config) { c.System.Language = config.LanguageGerman })

	// Starting the app keeps the server administrator in the shared list.
	f, err := users.Load(p.UsersFile())
	if err != nil {
		t.Fatalf("load shared user list: %v", err)
	}
	admin, ok := f.Find("alice")
	if !ok || admin.Role != users.RoleAdmin || len(admin.Modules) != 1 || admin.Modules[0] != users.AllModules {
		t.Fatalf("startup admin record = %+v", admin)
	}

	openUsersTabFromMenu(t, m, "Gemeinsame Liste für Module:")
	listView := stripANSI(m.View(100, 30))
	for _, want := range []string{"Benutzer (1)", "alice", "Administrator", "Alle Module", "Neuen Benutzer erstellen", "users.json"} {
		mustContain(t, listView, want, "users list view")
	}

	// The administrator cannot lose module access and cannot be deleted.
	pressKeys(m, tea.KeyEnter)
	if m.usr.view != usersViewDetail || m.usr.selName != "alice" {
		t.Fatalf("admin detail state: view=%v name=%q", m.usr.view, m.usr.selName)
	}
	detailView := stripANSI(m.View(100, 30))
	for _, want := range []string{"Passwort setzen", "Module verwalten", "Benutzer löschen", "immer Zugriff auf alle Module"} {
		mustContain(t, detailView, want, "admin detail")
	}
	pressKeys(m, tea.KeyDown, tea.KeyEnter) // Manage modules (disabled)
	if !strings.Contains(m.usr.errMsg, "Server-Administrator") || m.usr.view != usersViewDetail {
		t.Fatalf("admin module management: view=%v err=%q", m.usr.view, m.usr.errMsg)
	}
	pressKeys(m, tea.KeyDown, tea.KeyEnter) // Delete user (disabled)
	if !strings.Contains(m.usr.errMsg, "nicht gelöscht") || m.usr.view != usersViewDetail {
		t.Fatalf("admin delete: view=%v err=%q", m.usr.view, m.usr.errMsg)
	}
	pressKeys(m, tea.KeyEsc)
	if m.usr.view != usersViewList {
		t.Fatalf("Esc from admin detail: view=%v", m.usr.view)
	}

	// Create a new user with validation.
	pressKeys(m, tea.KeyDown)
	if m.usr.listIdx != 1 {
		t.Fatalf("listIdx = %d, want create row 1", m.usr.listIdx)
	}
	pressKeys(m, tea.KeyEnter)
	if m.usr.view != usersViewForm || m.usr.formFocus != 0 {
		t.Fatalf("create form state: view=%v focus=%d", m.usr.view, m.usr.formFocus)
	}
	mustContain(t, stripANSI(m.View(100, 30)), "Neuen Benutzer erstellen", "create form")
	pressRunes(m, "bob")
	pressKeys(m, tea.KeyEnter)
	pressRunes(m, "BobPass123")
	pressKeys(m, tea.KeyEnter)
	pressRunes(m, "BobPass124")
	pressKeys(m, tea.KeyEnter)
	if m.usr.view != usersViewForm || !strings.Contains(m.usr.formErr, "stimmen nicht") {
		t.Fatalf("mismatched password accepted: view=%v err=%q", m.usr.view, m.usr.formErr)
	}
	pressKeys(m, tea.KeyCtrlU)
	pressRunes(m, "BobPass123")
	pressKeys(m, tea.KeyEnter)
	if m.usr.view != usersViewDetail || m.usr.selName != "bob" || !strings.Contains(m.usr.notice, "erstellt") {
		t.Fatalf("after create: view=%v sel=%q notice=%q err=%q", m.usr.view, m.usr.selName, m.usr.notice, m.usr.formErr)
	}
	f, err = users.Load(p.UsersFile())
	if err != nil {
		t.Fatalf("load after create: %v", err)
	}
	bob, ok := f.Find("bob")
	if !ok {
		t.Fatal("bob missing in shared user list")
	}
	if bob.Role != users.RoleUser || !users.CheckPassword(bob, "BobPass123") || users.CheckPassword(bob, "WrongPass1") {
		t.Fatalf("bob record wrong: %+v", bob)
	}
	if len(bob.Modules) != 0 || users.Allowed(bob, "file-cloud") {
		t.Fatalf("new user must start without module access: %+v", bob)
	}
	raw, err := os.ReadFile(p.UsersFile())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "BobPass123") {
		t.Fatal("users.json contains the plain password")
	}

	// Choose modules for bob: toggle on, on, then off again.
	pressKeys(m, tea.KeyDown) // detailIdx 1: Manage modules
	if m.usr.detailIdx != 1 {
		t.Fatalf("detailIdx = %d, want 1", m.usr.detailIdx)
	}
	pressKeys(m, tea.KeyEnter)
	if m.usr.view != usersViewModules {
		t.Fatalf("modules view = %v", m.usr.view)
	}
	modView := stripANSI(m.View(100, 30))
	for _, want := range []string{"Module für bob", "[ ] File Cloud (file-cloud)", "[ ] Notes (notes)", "nicht installiert"} {
		if want == "nicht installiert" {
			mustNotContain(t, modView, want, "installed modules view")
			continue
		}
		mustContain(t, modView, want, "modules view")
	}
	pressKeys(m, tea.KeyEnter) // File Cloud on
	if m.usr.notice != "Berechtigungen gespeichert." {
		t.Fatalf("toggle notice = %q err=%q", m.usr.notice, m.usr.errMsg)
	}
	pressKeys(m, tea.KeyDown, tea.KeyEnter) // Notes on
	f, _ = users.Load(p.UsersFile())
	bob, _ = f.Find("bob")
	if strings.Join(bob.Modules, ",") != "file-cloud,notes" {
		t.Fatalf("bob modules = %v, want file-cloud,notes", bob.Modules)
	}
	if !users.Allowed(bob, "file-cloud") || !users.Allowed(bob, "notes") {
		t.Fatal("bob should be allowed for both modules")
	}
	pressKeys(m, tea.KeyEnter) // Notes off
	f, _ = users.Load(p.UsersFile())
	bob, _ = f.Find("bob")
	if strings.Join(bob.Modules, ",") != "file-cloud" || users.Allowed(bob, "notes") {
		t.Fatalf("bob modules after toggle off = %v", bob.Modules)
	}
	mustContain(t, stripANSI(m.View(100, 30)), "[ ] Notes (notes)", "modules view after toggle off")
	pressKeys(m, tea.KeyEsc)
	if m.usr.view != usersViewDetail {
		t.Fatalf("Esc from modules: view=%v", m.usr.view)
	}
	pressKeys(m, tea.KeyEsc) // back to list

	// Set a new password for bob.
	mustContain(t, stripANSI(m.View(100, 30)), "file-cloud", "list shows allowed modules")
	if m.usr.listIdx != 1 {
		t.Fatalf("listIdx = %d, want bob at 1", m.usr.listIdx)
	}
	pressKeys(m, tea.KeyEnter)
	if m.usr.view != usersViewDetail || m.usr.selName != "bob" {
		t.Fatalf("bob detail: view=%v sel=%q", m.usr.view, m.usr.selName)
	}
	pressKeys(m, tea.KeyEnter) // Set password
	if m.usr.view != usersViewPassword || m.usr.pwFocus != 0 {
		t.Fatalf("password view: view=%v focus=%d", m.usr.view, m.usr.pwFocus)
	}
	pressRunes(m, "NewPass456")
	pressKeys(m, tea.KeyEnter)
	pressRunes(m, "NewPass456")
	pressKeys(m, tea.KeyEnter)
	if m.usr.view != usersViewDetail || !strings.Contains(m.usr.notice, "geändert") {
		t.Fatalf("after password change: view=%v notice=%q err=%q", m.usr.view, m.usr.notice, m.usr.pwErr)
	}
	f, _ = users.Load(p.UsersFile())
	bob, _ = f.Find("bob")
	if users.CheckPassword(bob, "BobPass123") || !users.CheckPassword(bob, "NewPass456") {
		t.Fatal("bob password was not updated in the shared list")
	}

	// Delete bob: decline first, then confirm.
	pressKeys(m, tea.KeyDown, tea.KeyDown)
	if m.usr.detailIdx != 2 {
		t.Fatalf("detailIdx = %d, want delete 2", m.usr.detailIdx)
	}
	pressKeys(m, tea.KeyEnter)
	if m.usr.overlay != usersOverlayDelete || m.usr.confirmIdx != 0 {
		t.Fatalf("delete overlay: overlay=%v confirm=%d", m.usr.overlay, m.usr.confirmIdx)
	}
	deleteView := stripANSI(m.View(100, 30))
	mustContain(t, deleteView, "Benutzer bob löschen?", "delete confirmation")
	mustContain(t, deleteView, "Nein, Benutzer behalten", "delete confirmation")
	pressKeys(m, tea.KeyEnter) // decline
	if m.usr.overlay != usersOverlayNone || m.usr.view != usersViewDetail {
		t.Fatalf("declined delete: overlay=%v view=%v", m.usr.overlay, m.usr.view)
	}
	pressKeys(m, tea.KeyEnter) // reopen
	pressKeys(m, tea.KeyRight)
	if m.usr.confirmIdx != 1 {
		t.Fatalf("confirmIdx = %d, want 1", m.usr.confirmIdx)
	}
	pressKeys(m, tea.KeyEnter)
	if m.usr.view != usersViewList || m.usr.overlay != usersOverlayNone || !strings.Contains(m.usr.notice, "gelöscht") {
		t.Fatalf("after delete: view=%v overlay=%v notice=%q err=%q", m.usr.view, m.usr.overlay, m.usr.notice, m.usr.errMsg)
	}
	f, _ = users.Load(p.UsersFile())
	if _, ok := f.Find("bob"); ok {
		t.Fatal("bob still in shared list after delete")
	}

	// Change the administrator password: system account and shared list are
	// updated together.
	pressKeys(m, tea.KeyUp) // alice
	if m.usr.listIdx != 0 {
		t.Fatalf("listIdx = %d, want alice at 0", m.usr.listIdx)
	}
	pressKeys(m, tea.KeyEnter, tea.KeyEnter) // detail -> set password
	if m.usr.view != usersViewPassword {
		t.Fatalf("admin password view = %v", m.usr.view)
	}
	pressRunes(m, "AdminPass789")
	pressKeys(m, tea.KeyEnter)
	pressRunes(m, "AdminPass789")
	pressKeys(m, tea.KeyEnter)
	if m.usr.view != usersViewDetail || !strings.Contains(m.usr.notice, "alice") {
		t.Fatalf("admin password result: view=%v notice=%q err=%q", m.usr.view, m.usr.notice, m.usr.pwErr)
	}
	var chpasswdInput string
	for _, c := range callsByBase(runner, "chpasswd") {
		chpasswdInput = string(c.Input)
	}
	if chpasswdInput != "alice:AdminPass789\n" {
		t.Fatalf("chpasswd input = %q, want admin password update", chpasswdInput)
	}
	f, _ = users.Load(p.UsersFile())
	admin, _ = f.Find("alice")
	if !users.CheckPassword(admin, "AdminPass789") || users.CheckPassword(admin, "Secret123") {
		t.Fatal("admin password was not updated in the shared list")
	}

	// Esc leaves the tab.
	pressKeys(m, tea.KeyEsc) // list
	pressKeys(m, tea.KeyEsc)
	if m.focusContent {
		t.Fatal("Esc did not leave User Management")
	}
}

func TestUserManagementRejectsInvalidList(t *testing.T) {
	env, p := newTestEnv(t, &testutil.FakeRunner{})
	m := seedMain(t, env, nil)
	// Replace the shared list with an unreadable file and open the tab.
	if err := os.MkdirAll(filepath.Dir(p.UsersFile()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.UsersFile(), []byte(`{"version":1,"users":[`), 0o600); err != nil {
		t.Fatal(err)
	}
	openUsersTabFromMenu(t, m, "")
	view := stripANSI(m.View(100, 30))
	mustContain(t, view, "could not be read", "invalid user list view")
	// The invalid file must not be overwritten.
	pressKeys(m, tea.KeyEnter)
	if got, _ := os.ReadFile(p.UsersFile()); string(got) != `{"version":1,"users":[` {
		t.Fatalf("invalid user list was overwritten: %q", got)
	}
	pressKeys(m, tea.KeyEsc)
	if m.focusContent {
		t.Fatal("Esc did not leave the invalid user list screen")
	}
}
