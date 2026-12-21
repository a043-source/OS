// Package paths resolves OldPC2Cloud filesystem locations.
//
// In production Root is "/". An alternate root keeps every write inside a
// preview directory; host commands are disabled separately with GuardedRunner.
package paths

import (
	"path/filepath"
	"strings"
)

const (
	etcDir      = "/etc/oldpc2cloud"
	stateDir    = "/var/lib/oldpc2cloud"
	shareDir    = "/usr/share/oldpc2cloud"
	serviceName = "oldpc2cloud.service"
)

// Paths resolves files below a root directory.
type Paths struct {
	Root string
}

// New returns Paths for root. An empty root means "/".
func New(root string) Paths {
	if strings.TrimSpace(root) == "" {
		root = "/"
	}
	root = filepath.Clean(root)
	if !filepath.IsAbs(root) {
		// Callers validate this too; keeping a deterministic absolute root
		// makes accidental relative writes impossible.
		root = "/" + strings.TrimPrefix(root, "./")
	}
	return Paths{Root: root}
}

// IsAltRoot reports whether writes are redirected to a preview root.
func (p Paths) IsAltRoot() bool { return p.Root != "/" }

// Host maps an absolute system path below the configured root.
func (p Paths) Host(abs string) string {
	if p.Root == "/" {
		return filepath.Clean(abs)
	}
	return filepath.Join(p.Root, filepath.FromSlash(strings.TrimPrefix(abs, "/")))
}

// ConfigFile is the central settings file.
func (p Paths) ConfigFile() string { return p.Host(etcDir + "/settings.json") }

// SecretsFile stores secret values outside settings.json (mode 0600).
func (p Paths) SecretsFile() string { return p.Host(etcDir + "/secrets.json") }

// InstallFile records the disk layout of an installed system.
func (p Paths) InstallFile() string { return p.Host(etcDir + "/install.json") }

// ReleaseFile is the build information staged in the image (release tag).
func (p Paths) ReleaseFile() string { return p.Host(shareDir + "/release.json") }

// StateDir is the runtime state directory.
func (p Paths) StateDir() string { return p.Host(stateDir) }

// OnboardingFile persists onboarding progress.
func (p Paths) OnboardingFile() string { return p.Host(stateDir + "/onboarding.json") }

// LogFile is used for logs when stderr is not the systemd journal.
func (p Paths) LogFile() string { return p.Host(stateDir + "/oldpc2cloud.log") }

// UsersFile is the shared user list. Modules read this file to log users in.
func (p Paths) UsersFile() string { return p.Host(stateDir + "/users.json") }

// ModulesDir is the read-only directory scanned for installed module manifests.
func (p Paths) ModulesDir() string { return p.Host(shareDir + "/modules") }

// ModuleStateDir holds per-module writable configuration.
func (p Paths) ModuleStateDir() string { return p.Host(stateDir + "/modules") }

// SoundsDir is the installed sound asset directory.
func (p Paths) SoundsDir() string { return p.Host(shareDir + "/sounds") }

// ThemesDir is the installed theme asset directory.
func (p Paths) ThemesDir() string { return p.Host(shareDir + "/themes") }

// SystemdEtcDir is where local unit files live.
func (p Paths) SystemdEtcDir() string { return p.Host("/etc/systemd/system") }

// SSHDropInDir is the sshd Include directory on Debian.
func (p Paths) SSHDropInDir() string { return p.Host("/etc/ssh/sshd_config.d") }

// SSHDropInFile is OldPC2Cloud's sshd configuration file.
func (p Paths) SSHDropInFile() string { return p.SSHDropInDir() + "/10-oldpc2cloud.conf" }

// NetworkConnectionsDir stores NetworkManager keyfiles.
func (p Paths) NetworkConnectionsDir() string {
	return p.Host("/etc/NetworkManager/system-connections")
}

// KeyboardFile is Debian's console keyboard configuration.
func (p Paths) KeyboardFile() string { return p.Host("/etc/default/keyboard") }

// HostnameFile is the static hostname file.
func (p Paths) HostnameFile() string { return p.Host("/etc/hostname") }

// LocaltimeLink is the timezone symlink.
func (p Paths) LocaltimeLink() string { return p.Host("/etc/localtime") }

// TimezoneFile records the IANA timezone name.
func (p Paths) TimezoneFile() string { return p.Host("/etc/timezone") }

// ZoneinfoFile returns the zoneinfo path for an IANA zone.
func (p Paths) ZoneinfoFile(zone string) string {
	return p.Host("/usr/share/zoneinfo/" + zone)
}

// ServiceName is the main systemd unit.
func (p Paths) ServiceName() string { return serviceName }

// ServiceUnitFile is the installed main systemd unit.
func (p Paths) ServiceUnitFile() string {
	return p.Host("/etc/systemd/system/" + serviceName)
}

// ModuleUnitName returns the systemd unit name of a module.
func ModuleUnitName(id string) string {
	return "oldpc2cloud-module-" + id + ".service"
}

// ModuleUnitFile is where a module's unit is installed.
func (p Paths) ModuleUnitFile(id string) string {
	return p.Host("/etc/systemd/system/" + ModuleUnitName(id))
}
