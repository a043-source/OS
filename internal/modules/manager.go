package modules

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"oldpc2cloud/internal/fileutil"
	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/sysrun"
)

// Manager scans installed modules and controls their systemd units.
type Manager struct {
	Runner     sysrun.Runner
	Paths      paths.Paths
	Timeout    time.Duration
	AppVersion string
}

// NewManager creates a module Manager.
func NewManager(runner sysrun.Runner, p paths.Paths, appVersion string, timeoutSec int) *Manager {
	if timeoutSec <= 0 {
		timeoutSec = 30
	}
	return &Manager{
		Runner:     runner,
		Paths:      p,
		Timeout:    time.Duration(timeoutSec) * time.Second,
		AppVersion: appVersion,
	}
}

func (m *Manager) context(parent context.Context) (context.Context, context.CancelFunc) {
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

// Scan loads all valid modules from the modules directory. Invalid module
// directories are reported in issues and skipped. A missing modules directory
// is an empty registry, not an error.
func (m *Manager) Scan() ([]Module, []error) {
	dir := m.Paths.ModulesDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, []error{fmt.Errorf("read modules directory: %w", err)}
	}
	var mods []Module
	var issues []error
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		modPath := filepath.Join(dir, name)
		info, err := os.Lstat(modPath)
		if err != nil {
			issues = append(issues, fmt.Errorf("%s: %w", name, err))
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			issues = append(issues, fmt.Errorf("%s: symlinked module directories are not allowed", name))
			continue
		}
		if !info.IsDir() {
			continue // documentation or other files are ignored
		}
		mod, err := m.loadModule(modPath, name)
		if err != nil {
			issues = append(issues, fmt.Errorf("%s: %w", name, err))
			continue
		}
		mods = append(mods, *mod)
	}

	present := map[string]bool{}
	for _, mod := range mods {
		present[mod.ID] = true
	}
	for i := range mods {
		mods[i].MissingDependencies = nil
		for _, dep := range mods[i].Dependencies {
			if !present[dep] {
				mods[i].MissingDependencies = append(mods[i].MissingDependencies, dep)
			}
		}
	}
	sortModules(mods)
	return mods, issues
}

func (m *Manager) loadModule(dir, dirName string) (*Module, error) {
	manifestPath := filepath.Join(dir, manifestFileName)
	manifest, err := readManifest(manifestPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("missing %s", manifestFileName)
		}
		return nil, err
	}
	if err := ValidateManifest(manifest, m.AppVersion); err != nil {
		return nil, err
	}
	if manifest.ID != dirName {
		return nil, fmt.Errorf("module id %q must match its directory name %q", manifest.ID, dirName)
	}
	mod := &Module{
		Manifest:   *manifest,
		Dir:        dir,
		Unit:       paths.ModuleUnitName(manifest.ID),
		UnitPath:   m.Paths.ModuleUnitFile(manifest.ID),
		ConfigPath: filepath.Join(m.Paths.ModuleStateDir(), manifest.ID, "config.json"),
	}
	if info, err := os.Lstat(mod.UnitPath); err == nil && info.Mode().IsRegular() {
		mod.UnitInstalled = true
	}
	if manifest.ConfigDefaults != "" {
		defaultsPath := filepath.Join(dir, manifest.ConfigDefaults)
		if _, err := validateConfigDefaults(defaultsPath); err != nil {
			return nil, fmt.Errorf("config_defaults: %w", err)
		}
		mod.ConfigDefaultsPath = defaultsPath
	}
	// An optional vm.json marks the module as an ISO image running in a
	// virtual machine. A present but invalid descriptor rejects the module.
	vmPath := filepath.Join(dir, "vm.json")
	if data, err := readLimited(vmPath, int64(manifestMaxBytes)); err == nil {
		var info VMInfo
		if err := decodeStrict(data, &info); err != nil {
			return nil, fmt.Errorf("parse vm.json: %w", err)
		}
		if err := ValidateVMInfo(&info); err != nil {
			return nil, fmt.Errorf("vm.json: %w", err)
		}
		mod.VM = &info
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("vm.json: %w", err)
	}
	return mod, nil
}

// ServiceState mirrors the systemd properties OldPC2Cloud displays.
type ServiceState struct {
	LoadState     string
	ActiveState   string
	SubState      string
	UnitFileState string
}

// Status queries systemd for a module's unit. Modules without a unit file have
// the stable state "no-service".
func (m *Manager) Status(ctx context.Context, mod Module) (ServiceState, error) {
	if !mod.UnitInstalled {
		return ServiceState{LoadState: "not-found", ActiveState: "inactive", SubState: "dead", UnitFileState: "not-installed"}, nil
	}
	cctx, cancel := m.context(ctx)
	defer cancel()
	out, err := sysrun.RunRawOutput(cctx, m.Runner, "systemctl", "show", mod.Unit,
		"--property=LoadState,ActiveState,SubState,UnitFileState", "--no-pager")
	if err != nil {
		return ServiceState{}, fmt.Errorf("query %s status: %w", mod.Unit, err)
	}
	st := ServiceState{}
	for _, line := range strings.Split(out, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch key {
		case "LoadState":
			st.LoadState = value
		case "ActiveState":
			st.ActiveState = value
		case "SubState":
			st.SubState = value
		case "UnitFileState":
			st.UnitFileState = value
		}
	}
	return st, nil
}

// MissingDependenciesFor returns required module IDs that are not present.
func MissingDependenciesFor(mod Module, all []Module) []string {
	present := map[string]bool{}
	for _, other := range all {
		present[other.ID] = true
	}
	var missing []string
	for _, dep := range mod.Dependencies {
		if !present[dep] {
			missing = append(missing, dep)
		}
	}
	return missing
}

func (m *Manager) requireUnit(mod Module) error {
	if !mod.UnitInstalled {
		return fmt.Errorf("module %q has no service unit installed (%s)", mod.ID, mod.Unit)
	}
	if _, err := os.Lstat(mod.UnitPath); err != nil {
		return fmt.Errorf("module %q service unit is unavailable: %w", mod.ID, err)
	}
	return nil
}

func (m *Manager) systemctl(parent context.Context, mod Module, args ...string) error {
	if err := m.requireUnit(mod); err != nil {
		return err
	}
	cctx, cancel := m.context(parent)
	defer cancel()
	if _, err := m.Runner.Run(cctx, "systemctl", append(args, mod.Unit)...); err != nil {
		return fmt.Errorf("systemctl %s %s: %w", args[0], mod.Unit, err)
	}
	return nil
}

// Start starts a module service after checking its dependencies.
func (m *Manager) Start(ctx context.Context, mod Module) error {
	if len(mod.MissingDependencies) > 0 {
		return fmt.Errorf("missing dependencies: %s", strings.Join(mod.MissingDependencies, ", "))
	}
	return m.systemctl(ctx, mod, "start")
}

// Stop stops a module service.
func (m *Manager) Stop(ctx context.Context, mod Module) error {
	return m.systemctl(ctx, mod, "stop")
}

// Restart restarts a module service after checking its dependencies.
func (m *Manager) Restart(ctx context.Context, mod Module) error {
	if len(mod.MissingDependencies) > 0 {
		return fmt.Errorf("missing dependencies: %s", strings.Join(mod.MissingDependencies, ", "))
	}
	return m.systemctl(ctx, mod, "restart")
}

// Enable reloads systemd and enables the module service for the next boot
// without starting it. Image modules use this after installation so the user
// starts the virtual machine explicitly.
func (m *Manager) Enable(ctx context.Context, mod Module) error {
	if err := m.requireUnit(mod); err != nil {
		return err
	}
	cctx, cancel := m.context(ctx)
	defer cancel()
	if _, err := m.Runner.Run(cctx, "systemctl", "daemon-reload"); err != nil {
		return fmt.Errorf("reload systemd: %w", err)
	}
	if _, err := m.Runner.Run(cctx, "systemctl", "enable", mod.Unit); err != nil {
		return fmt.Errorf("enable module service: %w", err)
	}
	return nil
}

// Logs returns recent journal lines for a module's service unit.
func (m *Manager) Logs(ctx context.Context, mod Module, lines int) (string, error) {
	if err := m.requireUnit(mod); err != nil {
		return "", err
	}
	if lines < 1 {
		lines = 100
	}
	if lines > 5000 {
		lines = 5000
	}
	cctx, cancel := m.context(ctx)
	defer cancel()
	out, err := sysrun.RunRawOutput(cctx, m.Runner, "journalctl", "-u", mod.Unit, "-n", fmt.Sprintf("%d", lines), "--no-pager")
	if err != nil {
		return out, fmt.Errorf("read module logs: %w", err)
	}
	return out, nil
}

// EnsureConfig creates the module's writable config file from its packaged
// defaults if it does not exist yet. It returns the config path, or "" when the
// module has no defaults and no existing config.
func (m *Manager) EnsureConfig(mod Module) (string, error) {
	if mod.ConfigDefaultsPath == "" {
		if _, err := os.Stat(mod.ConfigPath); err == nil {
			return mod.ConfigPath, nil
		} else if errors.Is(err, os.ErrNotExist) {
			return "", nil
		} else {
			return "", err
		}
	}
	if _, err := os.Stat(mod.ConfigPath); err == nil {
		return mod.ConfigPath, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect module configuration: %w", err)
	}
	data, err := validateConfigDefaults(mod.ConfigDefaultsPath)
	if err != nil {
		return "", fmt.Errorf("read default module configuration: %w", err)
	}
	if err := fileutil.WriteFile(mod.ConfigPath, data, 0o640); err != nil {
		return "", fmt.Errorf("create module configuration: %w", err)
	}
	return mod.ConfigPath, nil
}

// ReadConfig returns the current module configuration JSON, initializing it
// from defaults when needed. An empty slice means the module has no config.
func (m *Manager) ReadConfig(mod Module) ([]byte, error) {
	path, err := m.EnsureConfig(mod)
	if err != nil || path == "" {
		return nil, err
	}
	data, err := readLimited(path, int64(configMaxBytes))
	if err != nil {
		return nil, fmt.Errorf("read module configuration: %w", err)
	}
	return data, nil
}

// Uninstall stops, disables and removes a module's unit, packaged files and
// state directory. This is destructive; callers must ask for confirmation.
// Only OldPC2Cloud-managed paths for the validated module ID are removed.
func (m *Manager) Uninstall(ctx context.Context, mod Module) error {
	return m.uninstall(ctx, mod, true)
}

// UninstallForUpdate removes the unit and packaged files for an update but
// keeps the state directory with configuration, users and uploaded files.
func (m *Manager) UninstallForUpdate(ctx context.Context, mod Module) error {
	return m.uninstall(ctx, mod, false)
}

func (m *Manager) uninstall(ctx context.Context, mod Module, removeState bool) error {
	if !moduleIDPattern.MatchString(mod.ID) {
		return fmt.Errorf("invalid module id %q", mod.ID)
	}
	modDir := filepath.Join(m.Paths.ModulesDir(), mod.ID)
	stateDir := filepath.Join(m.Paths.ModuleStateDir(), mod.ID)
	for _, p := range []string{modDir, stateDir} {
		cleanBase := filepath.Clean(filepath.Dir(p))
		if filepath.Dir(filepath.Clean(p)) != cleanBase || filepath.Base(p) != mod.ID {
			return fmt.Errorf("refusing to remove unexpected path %s", p)
		}
	}

	if _, err := os.Lstat(mod.UnitPath); err == nil {
		cctx, cancel := m.context(ctx)
		_, stopErr := m.Runner.Run(cctx, "systemctl", "disable", "--now", mod.Unit)
		cancel()
		if stopErr != nil && !strings.Contains(strings.ToLower(stopErr.Error()), "not loaded") && !strings.Contains(stopErr.Error(), "does not exist") {
			return fmt.Errorf("stop and disable module service: %w", stopErr)
		}
		if err := os.Remove(mod.UnitPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove module unit: %w", err)
		}
	}
	if err := os.RemoveAll(modDir); err != nil {
		return fmt.Errorf("remove module files: %w", err)
	}
	if removeState {
		if err := os.RemoveAll(stateDir); err != nil {
			return fmt.Errorf("remove module configuration: %w", err)
		}
	}
	cctx, cancel := m.context(ctx)
	defer cancel()
	if _, err := m.Runner.Run(cctx, "systemctl", "daemon-reload"); err != nil {
		return fmt.Errorf("reload systemd after module removal: %w", err)
	}
	return nil
}
