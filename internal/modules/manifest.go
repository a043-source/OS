// Package modules implements OldPC2Cloud's module manifest format and lifecycle
// foundation. Modules are real directories with a systemd unit; no demo modules
// are bundled.
package modules

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

const manifestFileName = "module.json"

var (
	moduleIDPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,31}$`)
	semverPattern    = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)\.([0-9]+)(?:-([0-9A-Za-z.-]+))?$`)
	manifestMaxBytes = 64 * 1024
	configMaxBytes   = 256 * 1024
)

// Compatibility declares where a module may run.
type Compatibility struct {
	Architectures  []string `json:"architectures"`
	MinOldPC2Cloud string   `json:"min_oldpc2cloud"`
}

// Manifest is the module.json schema (schema_version 1).
type Manifest struct {
	SchemaVersion  int           `json:"schema_version"`
	ID             string        `json:"id"`
	Name           string        `json:"name"`
	Version        string        `json:"version"`
	Description    string        `json:"description"`
	Maintainer     string        `json:"maintainer,omitempty"`
	Compatibility  Compatibility `json:"compatibility"`
	Dependencies   []string      `json:"dependencies"`
	ConfigDefaults string        `json:"config_defaults,omitempty"`
}

// VMInfo describes a module that boots an ISO image in a virtual machine.
// It is read from vm.json in the module directory. ISO is the path of the
// image relative to the module state directory; WebPort is the optional port
// of the web interface shown to the user (0 means none).
type VMInfo struct {
	ISO     string `json:"iso"`
	WebPort int    `json:"web_port,omitempty"`
	// Boot selects the boot source: "cdrom" (or empty) boots the ISO image,
	// "disk" boots the system already written to the virtual disk.
	Boot string `json:"boot,omitempty"`
}

// Module is a validated installed module with resolved paths.
type Module struct {
	Manifest
	Dir                 string
	Unit                string
	UnitPath            string
	UnitInstalled       bool
	ConfigDefaultsPath  string
	ConfigPath          string
	MissingDependencies []string
	// VM is set when the module runs an ISO image in a virtual machine.
	VM *VMInfo
}

// IsVM reports whether the module runs an ISO image in a virtual machine.
func (m Module) IsVM() bool { return m.VM != nil }

// ValidateVMInfo checks a vm.json descriptor. The ISO path must stay inside
// the module state directory.
func ValidateVMInfo(v *VMInfo) error {
	if v == nil {
		return errors.New("VM description is nil")
	}
	iso := v.ISO
	if iso == "" || iso != strings.TrimSpace(iso) || strings.ContainsAny(iso, "\\\x00") || strings.HasPrefix(iso, "/") {
		return errors.New("iso must be a clean relative path inside the module state directory")
	}
	clean := path.Clean(iso)
	if clean != iso || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return errors.New("iso must be a clean relative path inside the module state directory")
	}
	if v.WebPort < 0 || v.WebPort > 65535 {
		return errors.New("web_port must be between 0 and 65535")
	}
	switch v.Boot {
	case "", "cdrom", "disk":
	default:
		return errors.New("boot must be \"cdrom\" or \"disk\"")
	}
	return nil
}

// Semver is a parsed module/application version.
type Semver struct {
	Major, Minor, Patch int
	Pre                 string
}

// ParseSemver parses MAJOR.MINOR.PATCH with optional -prerelease.
func ParseSemver(s string) (Semver, error) {
	m := semverPattern.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return Semver{}, fmt.Errorf("invalid semantic version %q", s)
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	patch, _ := strconv.Atoi(m[3])
	return Semver{Major: major, Minor: minor, Patch: patch, Pre: m[4]}, nil
}

// Compare returns -1 when a < b, 0 when equal, and 1 when a > b. Prerelease
// versions sort before the corresponding release.
func (a Semver) Compare(b Semver) int {
	if a.Major != b.Major {
		return cmpInt(a.Major, b.Major)
	}
	if a.Minor != b.Minor {
		return cmpInt(a.Minor, b.Minor)
	}
	if a.Patch != b.Patch {
		return cmpInt(a.Patch, b.Patch)
	}
	if a.Pre == b.Pre {
		return 0
	}
	if a.Pre == "" {
		return 1
	}
	if b.Pre == "" {
		return -1
	}
	return strings.Compare(a.Pre, b.Pre)
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func validConfigDefaultsName(name string) bool {
	return name != "" && name != "." && name != ".." && filepath.Base(name) == name &&
		!strings.HasPrefix(name, ".") && !strings.ContainsAny(name, `/\`+"\x00")
}

// ValidateManifest checks schema, paths and compatibility with this build.
func ValidateManifest(m *Manifest, appVersion string) error {
	if m == nil {
		return errors.New("manifest is nil")
	}
	if m.SchemaVersion != 1 {
		return fmt.Errorf("unsupported module schema_version %d (this build supports 1)", m.SchemaVersion)
	}
	if !moduleIDPattern.MatchString(m.ID) {
		return fmt.Errorf("invalid module id %q (use 2-32 lowercase letters, digits or hyphens)", m.ID)
	}
	if strings.TrimSpace(m.Name) == "" || len([]rune(m.Name)) > 60 {
		return errors.New("name must contain 1-60 characters")
	}
	if _, err := ParseSemver(m.Version); err != nil {
		return fmt.Errorf("version: %w", err)
	}
	if strings.TrimSpace(m.Description) == "" || len([]rune(m.Description)) > 400 {
		return errors.New("description must contain 1-400 characters")
	}
	if len([]rune(m.Maintainer)) > 120 {
		return errors.New("maintainer must contain at most 120 characters")
	}
	if m.Compatibility.MinOldPC2Cloud == "" {
		return errors.New("compatibility.min_oldpc2cloud is required")
	}
	minVersion, err := ParseSemver(m.Compatibility.MinOldPC2Cloud)
	if err != nil {
		return fmt.Errorf("compatibility.min_oldpc2cloud: %w", err)
	}
	app, err := ParseSemver(appVersion)
	if err != nil {
		return fmt.Errorf("application version %q is not semver: %w", appVersion, err)
	}
	if app.Compare(minVersion) < 0 {
		return fmt.Errorf("module requires OldPC2Cloud %s or newer (running %s)", m.Compatibility.MinOldPC2Cloud, appVersion)
	}
	if len(m.Compatibility.Architectures) == 0 {
		return errors.New("compatibility.architectures must list at least one architecture or \"any\"")
	}
	archOK := false
	for _, arch := range m.Compatibility.Architectures {
		if archMatches(arch) {
			archOK = true
			break
		}
	}
	if !archOK {
		return fmt.Errorf("module is not compatible with architecture %s", runtime.GOARCH)
	}
	seen := map[string]bool{}
	for _, dep := range m.Dependencies {
		if !moduleIDPattern.MatchString(dep) {
			return fmt.Errorf("invalid dependency id %q", dep)
		}
		if dep == m.ID {
			return errors.New("a module cannot depend on itself")
		}
		if seen[dep] {
			return fmt.Errorf("duplicate dependency %q", dep)
		}
		seen[dep] = true
	}
	if m.ConfigDefaults != "" && !validConfigDefaultsName(m.ConfigDefaults) {
		return fmt.Errorf("config_defaults %q must be a plain filename inside the module directory", m.ConfigDefaults)
	}
	return nil
}

func archMatches(arch string) bool {
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "any":
		return true
	case "amd64", "x86_64":
		return runtime.GOARCH == "amd64"
	case "386", "i386", "i686":
		return runtime.GOARCH == "386"
	case "arm64", "aarch64":
		return runtime.GOARCH == "arm64"
	default:
		return runtime.GOARCH == strings.ToLower(strings.TrimSpace(arch))
	}
}

// readLimited reads at most limit bytes and fails if the file is larger.
func readLimited(path string, limit int64) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if fi.Size() > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", filepath.Base(path), limit)
	}
	return os.ReadFile(path)
}

func decodeStrict(data []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing data after JSON object")
	}
	return nil
}

func readManifest(path string) (*Manifest, error) {
	data, err := readLimited(path, int64(manifestMaxBytes))
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := decodeStrict(data, &m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", manifestFileName, err)
	}
	return &m, nil
}

// validateConfigDefaults ensures the default module configuration is a JSON
// object. It returns the raw bytes.
func validateConfigDefaults(path string) ([]byte, error) {
	data, err := readLimited(path, int64(configMaxBytes))
	if err != nil {
		return nil, err
	}
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("%s must contain a JSON object", filepath.Base(path))
	}
	return data, nil
}

func sortModules(mods []Module) {
	sort.Slice(mods, func(i, j int) bool {
		ni := strings.ToLower(mods[i].Name)
		nj := strings.ToLower(mods[j].Name)
		if ni != nj {
			return ni < nj
		}
		return mods[i].ID < mods[j].ID
	})
}
