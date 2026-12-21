package users

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func tempUsersFile(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "var", "lib", "oldpc2cloud", "users.json")
}

func TestEnsureAdminCreatesAndKeepsSharedAdmin(t *testing.T) {
	path := tempUsersFile(t)
	if err := EnsureAdmin(path, "alice", "Secret123"); err != nil {
		t.Fatalf("EnsureAdmin: %v", err)
	}
	f, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if f.Version != CurrentVersion || f.AdminUsername != "alice" {
		t.Fatalf("file = %+v", f)
	}
	admin, ok := f.Find("alice")
	if !ok {
		t.Fatal("admin alice missing")
	}
	if admin.Role != RoleAdmin || len(admin.Modules) != 1 || admin.Modules[0] != AllModules {
		t.Fatalf("admin = %+v", admin)
	}
	if !CheckPassword(admin, "Secret123") {
		t.Fatal("admin password hash does not verify")
	}
	if CheckPassword(admin, "WrongPass1") {
		t.Fatal("wrong admin password verified")
	}
	if !Allowed(admin, "file-cloud") {
		t.Fatal("admin must be allowed to use every module")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "Secret123") {
		t.Fatal("plain password was written to users.json")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("users.json mode = %o, want 600", perm)
		}
	}
}

func TestEnsureAdminKeepsUsersAndPassword(t *testing.T) {
	path := tempUsersFile(t)
	if err := EnsureAdmin(path, "alice", "Secret123"); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(path)
	if _, err := f.AddUser("bob", "BobPass123", []string{"file-cloud"}); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, f); err != nil {
		t.Fatal(err)
	}
	before, _ := Load(path)
	adminBefore, _ := before.Find("alice")

	// A later startup call without a password must not remove the hash.
	if err := EnsureAdmin(path, "alice", ""); err != nil {
		t.Fatalf("second EnsureAdmin: %v", err)
	}
	after, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	adminAfter, _ := after.Find("alice")
	if adminAfter.PasswordHash != adminBefore.PasswordHash {
		t.Fatal("EnsureAdmin without password changed the admin hash")
	}
	if !CheckPassword(adminAfter, "Secret123") {
		t.Fatal("admin password no longer verifies")
	}
	if _, ok := after.Find("bob"); !ok {
		t.Fatal("EnsureAdmin removed existing user bob")
	}

	// A different administrator name must never overwrite the list.
	if err := EnsureAdmin(path, "mallory", "Mallory123"); err == nil {
		t.Fatal("EnsureAdmin accepted a second administrator name")
	}
	still, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := still.Find("mallory"); ok || still.AdminUsername != "alice" {
		t.Fatalf("failed EnsureAdmin changed the list: %+v", still)
	}
}

func TestAddUserValidationAndModules(t *testing.T) {
	path := tempUsersFile(t)
	if err := EnsureAdmin(path, "alice", "Secret123"); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(path)
	for _, tc := range []struct {
		name string
		pass string
		ok   bool
	}{
		{"bob", "BobPass123", true},
		{"bob", "BobPass123", false}, // duplicate
		{"Bad Name", "BobPass123", false},
		{"root", "RootPass123", false},
		{"carol", "short1", false},
		{"carol", "onlyletters", false},
		{"carol", "12345678", false},
		{"carol", "carol", false},
		{"carol", "CarolPass1", true},
	} {
		_, err := f.AddUser(tc.name, tc.pass, []string{"file-cloud", "notes", "file-cloud"})
		if (err == nil) != tc.ok {
			t.Errorf("AddUser(%q, %q) err = %v, want ok=%v", tc.name, tc.pass, err, tc.ok)
		}
	}
	if err := Save(path, f); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	for _, secret := range []string{"BobPass123", "CarolPass1", "Secret123"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("users.json contains plain password %q", secret)
		}
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	bob, ok := loaded.Find("bob")
	if !ok {
		t.Fatal("bob missing")
	}
	if bob.Role != RoleUser {
		t.Fatalf("bob role = %q", bob.Role)
	}
	if strings.Join(bob.Modules, ",") != "file-cloud,notes" {
		t.Fatalf("bob modules = %v", bob.Modules)
	}
	if !CheckPassword(bob, "BobPass123") || CheckPassword(bob, "WrongPass1") {
		t.Fatal("bob password check wrong")
	}
	if !Allowed(bob, "file-cloud") || !Allowed(bob, "notes") || Allowed(bob, "music") || Allowed(bob, "") {
		t.Fatal("module permission check wrong")
	}
	if bob.IsAdmin() {
		t.Fatal("new user must not be admin")
	}
}

func TestSetPasswordModulesAndDelete(t *testing.T) {
	path := tempUsersFile(t)
	if err := EnsureAdmin(path, "alice", "Secret123"); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(path)
	if _, err := f.AddUser("bob", "BobPass123", nil); err != nil {
		t.Fatal(err)
	}
	bob, _ := f.Find("bob")
	if len(bob.Modules) != 0 || Allowed(bob, "file-cloud") {
		t.Fatalf("new user must start without module access: %+v", bob)
	}
	if err := f.SetModules("bob", []string{"notes", "file-cloud", "notes"}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(bob.Modules, ",") != "file-cloud,notes" {
		t.Fatalf("modules = %v", bob.Modules)
	}
	if err := f.SetModules("bob", []string{"Bad Module"}); err == nil {
		t.Fatal("invalid module id accepted")
	}
	if err := f.SetPassword("bob", "NewPass456"); err != nil {
		t.Fatal(err)
	}
	if CheckPassword(bob, "BobPass123") || !CheckPassword(bob, "NewPass456") {
		t.Fatal("password change did not update hash")
	}
	// The administrator always keeps all modules.
	if err := f.SetModules("alice", []string{"notes"}); err != nil {
		t.Fatal(err)
	}
	admin, _ := f.Find("alice")
	if len(admin.Modules) != 1 || admin.Modules[0] != AllModules {
		t.Fatalf("admin modules = %v, want [*]", admin.Modules)
	}
	if err := f.DeleteUser("alice"); err == nil {
		t.Fatal("admin deletion accepted")
	}
	if err := f.DeleteUser("bob"); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.Find("bob"); ok {
		t.Fatal("bob still present after delete")
	}
	if err := Save(path, f); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err != nil {
		t.Fatalf("saved file does not load: %v", err)
	}
}

func TestLoadMissingEmptyAndInvalid(t *testing.T) {
	path := tempUsersFile(t)
	f, err := Load(path)
	if err != nil {
		t.Fatalf("missing file: %v", err)
	}
	if f == nil || f.Version != CurrentVersion || len(f.Users) != 0 {
		t.Fatalf("missing file list = %+v", f)
	}
	cases := map[string]string{
		"corrupt": `{"version":1,"users":[`,
		"version": `{"version":99,"users":[]}`,
		"unknown": `{"version":1,"users":[],"extra":true}`,
		"role":    `{"version":1,"users":[{"username":"bob","role":"boss","modules":[]}]}`,
		"module":  `{"version":1,"users":[{"username":"bob","role":"user","modules":["BAD"]}]}`,
		"dup":     `{"version":1,"users":[{"username":"bob","role":"user","modules":[]},{"username":"bob","role":"user","modules":[]}]}`,
		"admin":   `{"version":1,"admin_username":"alice","users":[]}`,
	}
	for name, content := range cases {
		p := filepath.Join(t.TempDir(), "users.json")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(p); err == nil {
			t.Errorf("%s: invalid user list was accepted", name)
		}
	}
}

func TestAllowedWildcard(t *testing.T) {
	u := &User{Username: "bob", Role: RoleUser, Modules: []string{AllModules}}
	if !Allowed(u, "anything") {
		t.Fatal("wildcard must allow every module")
	}
	if Allowed(nil, "x") {
		t.Fatal("nil user must not be allowed")
	}
}
