// Package users stores OldPC2Cloud's shared user list.
//
// The list lives in /var/lib/oldpc2cloud/users.json (inside the configured
// root). Every module can read the same file to log users in: passwords are
// stored as bcrypt hashes, never in plain text. The administrator created
// during first-boot setup is always present with role "admin" and access to
// all modules (modules: ["*"]).
package users

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"oldpc2cloud/internal/fileutil"
)

const (
	// CurrentVersion is the schema version written to users.json.
	CurrentVersion = 1

	// RoleAdmin may use every module.
	RoleAdmin = "admin"
	// RoleUser may only use the modules listed for the account.
	RoleUser = "user"

	// AllModules is the wildcard that grants access to every module.
	AllModules = "*"

	maxFileBytes = 1024 * 1024
)

var (
	usernamePattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	modulePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,31}$`)
)

var reservedNames = map[string]bool{
	"root": true, "daemon": true, "bin": true, "sys": true, "sync": true,
	"games": true, "man": true, "lp": true, "mail": true, "news": true,
	"uucp": true, "proxy": true, "www-data": true, "backup": true, "list": true,
	"irc": true, "nobody": true, "sshd": true, "messagebus": true,
	"systemd-network": true, "systemd-timesync": true, "_apt": true,
	"oldpc2cloud": true,
}

// User is one account in the shared list. Modules verify PasswordHash with
// bcrypt and check Modules (or RoleAdmin) before granting access.
type User struct {
	Username     string   `json:"username"`
	Role         string   `json:"role"`
	PasswordHash string   `json:"password_hash,omitempty"`
	Modules      []string `json:"modules"`
	CreatedAt    string   `json:"created_at,omitempty"`
	UpdatedAt    string   `json:"updated_at,omitempty"`
}

// IsAdmin reports whether the user has the administrator role.
func (u *User) IsAdmin() bool {
	return u != nil && u.Role == RoleAdmin
}

// File is the complete shared user list stored in users.json.
type File struct {
	Version       int    `json:"version"`
	AdminUsername string `json:"admin_username,omitempty"`
	Users         []User `json:"users"`
}

// ValidateUsername checks the account name rules shared with the onboarding
// administrator account.
func ValidateUsername(name string) error {
	if name == "" {
		return errors.New("username must not be empty")
	}
	if len(name) > 32 || !usernamePattern.MatchString(name) {
		return errors.New("use 1-32 lowercase letters, digits, underscores or hyphens, starting with a letter or underscore")
	}
	if reservedNames[name] {
		return errors.New("this username is reserved for a system account")
	}
	return nil
}

// ValidatePassword enforces the password policy used for the administrator
// account: 8-128 characters, at least one letter and one digit, no control
// characters and not identical to the username.
func ValidatePassword(username, password string) error {
	if !utf8.ValidString(password) {
		return errors.New("password must be valid UTF-8")
	}
	count := utf8.RuneCountInString(password)
	if count < 8 {
		return errors.New("password must have at least 8 characters")
	}
	if count > 128 {
		return errors.New("password must have at most 128 characters")
	}
	hasLetter, hasDigit := false, false
	for _, r := range password {
		if r == '\n' || r == '\r' || r == 0 || unicode.IsControl(r) {
			return errors.New("password must not contain control characters")
		}
		if unicode.IsLetter(r) {
			hasLetter = true
		}
		if unicode.IsDigit(r) {
			hasDigit = true
		}
	}
	if !hasLetter || !hasDigit {
		return errors.New("password must contain at least one letter and one digit")
	}
	if strings.EqualFold(password, username) {
		return errors.New("password must not be the same as the username")
	}
	return nil
}

// HashPassword returns a bcrypt hash for a new or changed password.
func HashPassword(password string) (string, error) {
	if len(password) > 72 {
		// bcrypt ignores everything after 72 bytes, which would silently
		// weaken long passphrases.
		return "", errors.New("password must have at most 72 bytes for bcrypt")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("hash password: %w", err)
	}
	return string(hash), nil
}

// CheckPassword reports whether password matches the stored bcrypt hash.
func CheckPassword(u *User, password string) bool {
	if u == nil || u.PasswordHash == "" || password == "" {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)) == nil
}

// Allowed reports whether the user may log in to the module with the given
// ID. Administrators and accounts with the "*" wildcard may use every module.
func Allowed(u *User, moduleID string) bool {
	if u == nil {
		return false
	}
	if u.Role == RoleAdmin {
		return true
	}
	for _, m := range u.Modules {
		if m == AllModules || m == moduleID {
			return true
		}
	}
	return false
}

// NormalizeModules removes duplicates and invalid entries and returns a
// sorted list. A nil input becomes an empty, non-nil slice so JSON writes [].
func NormalizeModules(modules []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(modules))
	for _, raw := range modules {
		m := strings.TrimSpace(raw)
		if m != AllModules && !modulePattern.MatchString(m) {
			return nil, fmt.Errorf("invalid module id %q", raw)
		}
		if seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	sort.Strings(out)
	return out, nil
}

func sortUsers(list []User) {
	sort.SliceStable(list, func(i, j int) bool {
		ai, aj := list[i].IsAdmin(), list[j].IsAdmin()
		if ai != aj {
			return ai
		}
		return list[i].Username < list[j].Username
	})
}

func nowStamp() string {
	return time.Now().UTC().Format(time.RFC3339)
}

// NewFile returns an empty user list with the current schema version.
func NewFile() *File {
	return &File{Version: CurrentVersion, Users: []User{}}
}

// Validate checks the schema and every account before the file is trusted.
func (f *File) Validate() error {
	if f == nil {
		return errors.New("user list is nil")
	}
	if f.Version != CurrentVersion {
		return fmt.Errorf("unsupported user list version %d (this build supports %d)", f.Version, CurrentVersion)
	}
	seen := map[string]bool{}
	admins := 0
	for i := range f.Users {
		u := &f.Users[i]
		if err := ValidateUsername(u.Username); err != nil {
			return fmt.Errorf("user %d: %w", i, err)
		}
		if seen[u.Username] {
			return fmt.Errorf("duplicate username %q", u.Username)
		}
		seen[u.Username] = true
		switch u.Role {
		case RoleAdmin:
			admins++
		case RoleUser:
		default:
			return fmt.Errorf("user %q: invalid role %q", u.Username, u.Role)
		}
		for _, m := range u.Modules {
			if m != AllModules && !modulePattern.MatchString(m) {
				return fmt.Errorf("user %q: invalid module id %q", u.Username, m)
			}
		}
	}
	if f.AdminUsername != "" {
		found := false
		for i := range f.Users {
			if f.Users[i].Username == f.AdminUsername {
				if f.Users[i].Role != RoleAdmin {
					return fmt.Errorf("admin_username %q is not an administrator", f.AdminUsername)
				}
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("admin_username %q is not in the user list", f.AdminUsername)
		}
	}
	return nil
}

// Load reads users.json. A missing file is an empty list, not an error.
func Load(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return NewFile(), nil
		}
		return nil, fmt.Errorf("read user list: %w", err)
	}
	if len(data) > maxFileBytes {
		return nil, fmt.Errorf("user list is larger than %d bytes", maxFileBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var f File
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("parse user list: %w", err)
	}
	if dec.More() {
		return nil, errors.New("parse user list: trailing data")
	}
	if f.Users == nil {
		f.Users = []User{}
	}
	if err := f.Validate(); err != nil {
		return nil, err
	}
	return &f, nil
}

// Save validates and atomically writes the list with mode 0600.
func Save(path string, f *File) error {
	if f == nil {
		return errors.New("user list is nil")
	}
	copyFile := File{
		Version:       CurrentVersion,
		AdminUsername: f.AdminUsername,
		Users:         make([]User, len(f.Users)),
	}
	for i, u := range f.Users {
		cp := u
		cp.Modules = append([]string{}, u.Modules...)
		if cp.Modules == nil {
			cp.Modules = []string{}
		}
		copyFile.Users[i] = cp
	}
	if err := copyFile.Validate(); err != nil {
		return err
	}
	sortUsers(copyFile.Users)
	data, err := json.MarshalIndent(&copyFile, "", "  ")
	if err != nil {
		return fmt.Errorf("encode user list: %w", err)
	}
	data = append(data, '\n')
	if err := fileutil.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write user list: %w", err)
	}
	f.Users = copyFile.Users
	return nil
}

// Find returns the user with the given username.
func (f *File) Find(username string) (*User, bool) {
	if f == nil {
		return nil, false
	}
	for i := range f.Users {
		if f.Users[i].Username == username {
			return &f.Users[i], true
		}
	}
	return nil, false
}

// Admin returns the server administrator account.
func (f *File) Admin() *User {
	if f == nil {
		return nil
	}
	if f.AdminUsername != "" {
		if u, ok := f.Find(f.AdminUsername); ok {
			return u
		}
	}
	for i := range f.Users {
		if f.Users[i].Role == RoleAdmin {
			return &f.Users[i]
		}
	}
	return nil
}

// AddUser creates a normal user account with a bcrypt password hash. Allowed
// modules may be empty; they can be changed later with SetModules.
func (f *File) AddUser(username, password string, modules []string) (*User, error) {
	if f == nil {
		return nil, errors.New("user list is nil")
	}
	if err := ValidateUsername(username); err != nil {
		return nil, err
	}
	if _, exists := f.Find(username); exists {
		return nil, fmt.Errorf("username %q already exists", username)
	}
	if err := ValidatePassword(username, password); err != nil {
		return nil, err
	}
	normalized, err := NormalizeModules(modules)
	if err != nil {
		return nil, err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return nil, err
	}
	stamp := nowStamp()
	f.Users = append(f.Users, User{
		Username:     username,
		Role:         RoleUser,
		PasswordHash: hash,
		Modules:      normalized,
		CreatedAt:    stamp,
		UpdatedAt:    stamp,
	})
	sortUsers(f.Users)
	u, _ := f.Find(username)
	return u, nil
}

// SetPassword replaces the bcrypt password hash of an existing user.
func (f *File) SetPassword(username, password string) error {
	u, ok := f.Find(username)
	if !ok {
		return fmt.Errorf("user %q not found", username)
	}
	if err := ValidatePassword(username, password); err != nil {
		return err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	u.PasswordHash = hash
	u.UpdatedAt = nowStamp()
	return nil
}

// SetModules replaces the modules a normal user may use. The administrator
// account always keeps access to all modules.
func (f *File) SetModules(username string, modules []string) error {
	u, ok := f.Find(username)
	if !ok {
		return fmt.Errorf("user %q not found", username)
	}
	if u.Role == RoleAdmin {
		u.Modules = []string{AllModules}
		return nil
	}
	normalized, err := NormalizeModules(modules)
	if err != nil {
		return err
	}
	u.Modules = normalized
	u.UpdatedAt = nowStamp()
	return nil
}

// DeleteUser removes a normal user. The administrator account cannot be
// deleted.
func (f *File) DeleteUser(username string) error {
	for i := range f.Users {
		if f.Users[i].Username != username {
			continue
		}
		if f.Users[i].Role == RoleAdmin {
			return errors.New("the administrator account cannot be deleted")
		}
		f.Users = append(f.Users[:i], f.Users[i+1:]...)
		return nil
	}
	return fmt.Errorf("user %q not found", username)
}

// EnsureAdmin makes username the server administrator in the shared list with
// role "admin" and access to all modules. A non-empty password sets the
// bcrypt hash (used when onboarding creates the administrator). Existing
// users and password hashes are kept.
func EnsureAdmin(path, username, password string) error {
	if err := ValidateUsername(username); err != nil {
		return err
	}
	if password != "" {
		if err := ValidatePassword(username, password); err != nil {
			return err
		}
	}
	f, err := Load(path)
	if err != nil {
		return err
	}
	// A different administrator already recorded in the file is never
	// silently replaced.
	if f.AdminUsername != "" && f.AdminUsername != username {
		if _, ok := f.Find(f.AdminUsername); ok {
			return fmt.Errorf("user list already belongs to administrator %q", f.AdminUsername)
		}
	}
	changed := false
	u, ok := f.Find(username)
	if !ok {
		u = &User{Username: username, Role: RoleAdmin, Modules: []string{AllModules}, CreatedAt: nowStamp()}
		f.Users = append(f.Users, *u)
		changed = true
		u, _ = f.Find(username)
	}
	if u.Role != RoleAdmin {
		u.Role = RoleAdmin
		changed = true
	}
	if len(u.Modules) != 1 || u.Modules[0] != AllModules {
		u.Modules = []string{AllModules}
		changed = true
	}
	if password != "" {
		hash, err := HashPassword(password)
		if err != nil {
			return err
		}
		u.PasswordHash = hash
		changed = true
		u.UpdatedAt = nowStamp()
	}
	if f.AdminUsername != username {
		f.AdminUsername = username
		changed = true
	}
	if !changed {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
	}
	return Save(path, f)
}
