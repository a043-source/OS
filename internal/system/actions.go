package system

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/fileutil"
	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/sysrun"
)

// ErrUserExists means the requested administrator name is already present in
// /etc/passwd.
var ErrUserExists = errors.New("user already exists")

// Manager applies system-level configuration changes using real host tools.
type Manager struct {
	Runner  sysrun.Runner
	Paths   paths.Paths
	Timeout time.Duration
}

// NewManager creates a system Manager. timeoutSec <= 0 uses 30 seconds.
func NewManager(runner sysrun.Runner, p paths.Paths, timeoutSec int) *Manager {
	if timeoutSec <= 0 {
		timeoutSec = 30
	}
	return &Manager{Runner: runner, Paths: p, Timeout: time.Duration(timeoutSec) * time.Second}
}

func (m *Manager) commandContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if _, ok := parent.Deadline(); ok {
		return context.WithCancel(parent)
	}
	timeout := m.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return context.WithTimeout(parent, timeout)
}

var adminUsernamePattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

var reservedAdminNames = map[string]bool{
	"root": true, "daemon": true, "bin": true, "sys": true, "sync": true,
	"games": true, "man": true, "lp": true, "mail": true, "news": true,
	"uucp": true, "proxy": true, "www-data": true, "backup": true, "list": true,
	"irc": true, "nobody": true, "sshd": true, "messagebus": true,
	"systemd-network": true, "systemd-timesync": true, "_apt": true,
	"oldpc2cloud": true,
}

// ValidAdminUsername checks the username format and rejects reserved names.
func ValidAdminUsername(name string) error {
	if name == "" {
		return errors.New("username must not be empty")
	}
	if len(name) > 32 || !adminUsernamePattern.MatchString(name) {
		return errors.New("use 1-32 lowercase letters, digits, underscores or hyphens, starting with a letter or underscore")
	}
	if reservedAdminNames[name] {
		return errors.New("this username is reserved for a system account")
	}
	return nil
}

// ValidateAdminPassword enforces a basic password policy. The password is never
// written to logs, arguments, or the progress file.
func ValidateAdminPassword(username, password string) error {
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

func (m *Manager) userExists(username string) (bool, error) {
	return accountListContains(m.Paths.Host("/etc/passwd"), username)
}

func (m *Manager) sudoGroupExists() (bool, error) {
	return accountListContains(m.Paths.Host("/etc/group"), "sudo")
}

func accountListContains(path, name string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", path, err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		first, _, _ := strings.Cut(line, ":")
		if first == name {
			return true, nil
		}
	}
	return false, nil
}

// CreateAdmin creates a real local administrator account with useradd and sets
// its password through chpasswd on standard input. The password never appears
// in process arguments.
func (m *Manager) CreateAdmin(ctx context.Context, username, password string) error {
	if err := ValidAdminUsername(username); err != nil {
		return err
	}
	if err := ValidateAdminPassword(username, password); err != nil {
		return err
	}
	exists, err := m.userExists(username)
	if err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("%w: %s", ErrUserExists, username)
	}
	inSudo, err := m.sudoGroupExists()
	if err != nil {
		return err
	}
	if !inSudo {
		return errors.New("administrator group \"sudo\" does not exist; install the sudo package first")
	}
	cctx, cancel := m.commandContext(ctx)
	defer cancel()
	if _, err := m.Runner.Run(cctx, "useradd", "-m", "-s", "/bin/bash", "-G", "sudo", username); err != nil {
		return fmt.Errorf("create user: %w", err)
	}
	input := []byte(username + ":" + password + "\n")
	defer func() {
		for i := range input {
			input[i] = 0
		}
	}()
	if _, err := m.Runner.RunWithInput(cctx, input, "chpasswd"); err != nil {
		// Avoid leaving a passwordless administrator behind.
		cleanupCtx, cleanupCancel := m.commandContext(context.Background())
		defer cleanupCancel()
		_, _ = m.Runner.Run(cleanupCtx, "userdel", "-r", username)
		return fmt.Errorf("set administrator password: %w", err)
	}
	return nil
}

// SetAdminPassword changes the password of an existing local administrator
// account through chpasswd on standard input. The password never appears in
// process arguments.
func (m *Manager) SetAdminPassword(ctx context.Context, username, password string) error {
	if err := ValidAdminUsername(username); err != nil {
		return err
	}
	if err := ValidateAdminPassword(username, password); err != nil {
		return err
	}
	exists, err := m.userExists(username)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("administrator account %q does not exist", username)
	}
	cctx, cancel := m.commandContext(ctx)
	defer cancel()
	input := []byte(username + ":" + password + "\n")
	defer func() {
		for i := range input {
			input[i] = 0
		}
	}()
	if _, err := m.Runner.RunWithInput(cctx, input, "chpasswd"); err != nil {
		return fmt.Errorf("set administrator password: %w", err)
	}
	return nil
}

// UserExists reports whether an account exists in the configured root.
func (m *Manager) UserExists(username string) (bool, error) {
	return m.userExists(username)
}

// SetHostname applies the hostname with hostnamectl.
func (m *Manager) SetHostname(ctx context.Context, hostname string) error {
	if !config.ValidHostname(hostname) {
		return fmt.Errorf("invalid hostname %q", hostname)
	}
	cctx, cancel := m.commandContext(ctx)
	defer cancel()
	if _, err := m.Runner.Run(cctx, "hostnamectl", "set-hostname", hostname); err != nil {
		return fmt.Errorf("set hostname: %w", err)
	}
	return nil
}

// SetTimezone applies an IANA timezone with timedatectl.
func (m *Manager) SetTimezone(ctx context.Context, timezone string) error {
	if timezone == "" || strings.ContainsAny(timezone, "\x00\n\r") {
		return errors.New("invalid timezone")
	}
	if _, err := time.LoadLocation(timezone); err != nil {
		return fmt.Errorf("unknown timezone %q", timezone)
	}
	cctx, cancel := m.commandContext(ctx)
	defer cancel()
	if _, err := m.Runner.Run(cctx, "timedatectl", "set-timezone", timezone); err != nil {
		return fmt.Errorf("set timezone: %w", err)
	}
	return nil
}

// KeyboardConfig renders Debian's /etc/default/keyboard file.
func KeyboardConfig(layout config.KeyboardLayout) string {
	return "# Generated by OldPC2Cloud.\n" +
		"XKBMODEL=\"pc105\"\n" +
		"XKBLAYOUT=\"" + layout.XKB + "\"\n" +
		"XKBVARIANT=\"\"\n" +
		"XKBOPTIONS=\"\"\n" +
		"BACKSPACE=\"guess\"\n"
}

// SetKeyboard writes /etc/default/keyboard and applies the layout immediately
// with setupcon, falling back to loadkeys.
func (m *Manager) SetKeyboard(ctx context.Context, layoutCode string) error {
	layout, ok := config.KeyboardLayoutByCode(layoutCode)
	if !ok {
		return fmt.Errorf("unsupported keyboard layout %q", layoutCode)
	}
	if err := fileutil.WriteFile(m.Paths.KeyboardFile(), []byte(KeyboardConfig(layout)), 0o644); err != nil {
		return fmt.Errorf("write keyboard configuration: %w", err)
	}

	cctx, cancel := m.commandContext(ctx)
	defer cancel()
	var applied []error
	if setupcon, err := m.Runner.LookPath("setupcon"); err == nil {
		if _, err := m.Runner.Run(cctx, setupcon, "--force"); err == nil {
			return nil
		} else {
			applied = append(applied, fmt.Errorf("setupcon: %w", err))
		}
	} else if !errors.Is(err, sysrun.ErrDisabled) {
		applied = append(applied, fmt.Errorf("setupcon: %w", err))
	}
	if loadkeys, err := m.Runner.LookPath("loadkeys"); err == nil {
		if _, err := m.Runner.Run(cctx, loadkeys, layout.Keymap); err == nil {
			return nil
		} else {
			applied = append(applied, fmt.Errorf("loadkeys: %w", err))
		}
	} else if !errors.Is(err, sysrun.ErrDisabled) {
		applied = append(applied, fmt.Errorf("loadkeys: %w", err))
	}
	if len(applied) == 0 {
		return errors.New("keyboard layout saved, but neither setupcon nor loadkeys is available")
	}
	return fmt.Errorf("keyboard layout saved, but it could not be applied: %w", errors.Join(applied...))
}

// SSHDropIn renders OldPC2Cloud's sshd configuration drop-in.
func SSHDropIn(sec config.SecurityConfig) []byte {
	passwordAuth := "no"
	if sec.SSHPasswordAuth {
		passwordAuth = "yes"
	}
	return []byte(fmt.Sprintf("# Managed by OldPC2Cloud. Manual edits are overwritten.\n"+
		"Port %d\n"+
		"PermitRootLogin no\n"+
		"PasswordAuthentication %s\n"+
		"PubkeyAuthentication yes\n", sec.SSHPort, passwordAuth))
}

// SetSSH writes and validates the sshd drop-in, then enables and restarts or
// disables the SSH service. Unsaved or invalid sshd configuration is rolled back.
func (m *Manager) SetSSH(ctx context.Context, sec config.SecurityConfig) error {
	if sec.SSHPort < 1 || sec.SSHPort > 65535 {
		return errors.New("invalid SSH port")
	}
	dropIn := m.Paths.SSHDropInFile()
	oldContent, readErr := os.ReadFile(dropIn)
	existed := readErr == nil
	rollback := func() {
		if existed {
			_ = fileutil.WriteFile(dropIn, oldContent, 0o644)
		} else {
			_ = os.Remove(dropIn)
		}
	}
	if err := fileutil.WriteFile(dropIn, SSHDropIn(sec), 0o644); err != nil {
		return fmt.Errorf("write sshd configuration: %w", err)
	}
	cctx, cancel := m.commandContext(ctx)
	defer cancel()
	sshd, err := m.Runner.LookPath("sshd")
	if err != nil {
		// Some systems keep sshd outside PATH; try the absolute Debian path.
		sshd = "/usr/sbin/sshd"
	}
	if _, err := m.Runner.Run(cctx, sshd, "-t"); err != nil {
		rollback()
		return fmt.Errorf("sshd rejected the new configuration: %w", err)
	}
	if sec.SSHEnabled {
		if _, err := m.Runner.Run(cctx, "systemctl", "enable", "ssh"); err != nil {
			rollback()
			return fmt.Errorf("enable SSH service: %w", err)
		}
		if _, err := m.Runner.Run(cctx, "systemctl", "restart", "ssh"); err != nil {
			return fmt.Errorf("restart SSH service: %w", err)
		}
		return nil
	}
	if _, err := m.Runner.Run(cctx, "systemctl", "disable", "--now", "ssh"); err != nil {
		return fmt.Errorf("disable SSH service: %w", err)
	}
	return nil
}

// SetServiceEnabled enables or disables automatic startup of OldPC2Cloud.
func (m *Manager) SetServiceEnabled(ctx context.Context, enabled bool) error {
	cctx, cancel := m.commandContext(ctx)
	defer cancel()
	action := "disable"
	if enabled {
		action = "enable"
	}
	if _, err := m.Runner.Run(cctx, "systemctl", action, m.Paths.ServiceName()); err != nil {
		return fmt.Errorf("%s OldPC2Cloud boot service: %w", action, err)
	}
	return nil
}

// Reboot asks systemd to reboot the machine.
func (m *Manager) Reboot(ctx context.Context) error {
	cctx, cancel := m.commandContext(ctx)
	defer cancel()
	if _, err := m.Runner.Run(cctx, "systemctl", "reboot"); err != nil {
		return fmt.Errorf("reboot failed: %w", err)
	}
	return nil
}

// PowerOff asks systemd to power the machine off.
func (m *Manager) PowerOff(ctx context.Context) error {
	cctx, cancel := m.commandContext(ctx)
	defer cancel()
	if _, err := m.Runner.Run(cctx, "systemctl", "poweroff"); err != nil {
		return fmt.Errorf("power off failed: %w", err)
	}
	return nil
}

// ApplyOnboarding applies every system setting collected by first-boot setup.
// It returns all failures so the completion screen can show them together.
func (m *Manager) ApplyOnboarding(ctx context.Context, cfg *config.Config) error {
	if cfg == nil {
		return errors.New("configuration is nil")
	}
	var errs []error
	if err := m.SetHostname(ctx, cfg.System.Hostname); err != nil {
		errs = append(errs, err)
	}
	if err := m.SetTimezone(ctx, cfg.System.Timezone); err != nil {
		errs = append(errs, err)
	}
	if err := m.SetKeyboard(ctx, cfg.System.KeyboardLayout); err != nil {
		errs = append(errs, err)
	}
	if cfg.Security.SSHEnabled {
		if err := m.SetSSH(ctx, cfg.Security); err != nil {
			errs = append(errs, err)
		}
	}
	if err := m.SetServiceEnabled(ctx, cfg.Boot.StartOnBoot); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// ApplyChanges applies differences between two valid configurations. Host
// application failures are returned individually; the settings file has
// already been saved by the caller.
func (m *Manager) ApplyChanges(ctx context.Context, old, cur *config.Config) []error {
	var errs []error
	if cur == nil {
		return []error{errors.New("configuration is nil")}
	}
	if old == nil || old.System.Hostname != cur.System.Hostname {
		if err := m.SetHostname(ctx, cur.System.Hostname); err != nil {
			errs = append(errs, err)
		}
	}
	if old == nil || old.System.Timezone != cur.System.Timezone {
		if err := m.SetTimezone(ctx, cur.System.Timezone); err != nil {
			errs = append(errs, err)
		}
	}
	if old == nil || old.System.KeyboardLayout != cur.System.KeyboardLayout {
		if err := m.SetKeyboard(ctx, cur.System.KeyboardLayout); err != nil {
			errs = append(errs, err)
		}
	}
	if old == nil || old.Security != cur.Security {
		if err := m.SetSSH(ctx, cur.Security); err != nil {
			errs = append(errs, err)
		}
	}
	if old == nil || old.Boot.StartOnBoot != cur.Boot.StartOnBoot {
		if err := m.SetServiceEnabled(ctx, cur.Boot.StartOnBoot); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}
