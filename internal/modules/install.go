package modules

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"oldpc2cloud/internal/fileutil"
)

// MaxInstallFiles limits the number of files one module package may contain.
const MaxInstallFiles = 4000

// MaxInstallBytes limits the unpacked size of one module package.
const MaxInstallBytes = 512 * 1024 * 1024

// Install installs a module package from the App Store. The package is a
// .tar.gz, .tgz or .zip archive that contains a module.json, an optional
// oldpc2cloud-module-<id>.service unit and an optional config file for the
// module's default configuration.
//
// Install validates the manifest first, then writes the files to the modules
// directory and installs the systemd unit. On any error everything it wrote
// is removed again. With start=true the service is reloaded, enabled and
// started; a failed start keeps the installed module and returns the error.
func (m *Manager) Install(ctx context.Context, archivePath, expectedID string, start bool) (*Module, error) {
	if expectedID != "" && !moduleIDPattern.MatchString(expectedID) {
		return nil, fmt.Errorf("invalid module id %q", expectedID)
	}
	files, err := readPackage(archivePath)
	if err != nil {
		return nil, err
	}
	manifestData, ok := files[manifestFileName]
	if !ok {
		return nil, errors.New("package has no module.json")
	}
	var manifest Manifest
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		return nil, fmt.Errorf("parse module.json: %w", err)
	}
	if err := ValidateManifest(&manifest, m.AppVersion); err != nil {
		return nil, err
	}
	if expectedID != "" && manifest.ID != expectedID {
		return nil, fmt.Errorf("package contains module %q, expected %q", manifest.ID, expectedID)
	}
	if manifest.ConfigDefaults != "" {
		if _, ok := files[manifest.ConfigDefaults]; !ok {
			return nil, fmt.Errorf("config_defaults %q is not in the package", manifest.ConfigDefaults)
		}
	}

	modDir := filepath.Join(m.Paths.ModulesDir(), manifest.ID)
	if _, err := os.Lstat(modDir); err == nil {
		return nil, fmt.Errorf("module %q is already installed", manifest.ID)
	}
	if err := os.MkdirAll(modDir, 0o755); err != nil {
		return nil, fmt.Errorf("create module directory: %w", err)
	}
	unitPath := m.Paths.ModuleUnitFile(manifest.ID)
	unitName := "oldpc2cloud-module-" + manifest.ID + ".service"
	rollback := func() {
		_ = os.RemoveAll(modDir)
		_ = os.Remove(unitPath)
	}
	for name, data := range files {
		dst := filepath.Join(modDir, filepath.FromSlash(name))
		if err := fileutil.WriteFile(dst, data, fileModeFor(name)); err != nil {
			rollback()
			return nil, fmt.Errorf("write %s: %w", name, err)
		}
	}
	// The unit is packaged as oldpc2cloud-module-<id>.service, optionally
	// below a directory such as systemd/ or service/.
	unitData, hasUnit := files[unitName]
	if !hasUnit {
		for name, data := range files {
			if path.Base(name) == unitName {
				unitData, hasUnit = data, true
				break
			}
		}
	}
	if hasUnit {
		if err := fileutil.WriteFile(unitPath, unitData, 0o644); err != nil {
			rollback()
			return nil, fmt.Errorf("install service unit: %w", err)
		}
	}
	loaded, err := m.loadModule(modDir, manifest.ID)
	if err != nil {
		rollback()
		return nil, fmt.Errorf("installed module is invalid: %w", err)
	}
	mod := *loaded
	if _, err := m.EnsureConfig(mod); err != nil {
		rollback()
		return nil, fmt.Errorf("create module configuration: %w", err)
	}
	if !hasUnit || !start {
		return &mod, nil
	}
	cctx, cancel := m.context(ctx)
	defer cancel()
	if _, err := m.Runner.Run(cctx, "systemctl", "daemon-reload"); err != nil {
		rollback()
		return nil, fmt.Errorf("reload systemd: %w", err)
	}
	if _, err := m.Runner.Run(cctx, "systemctl", "enable", mod.Unit); err != nil {
		rollback()
		return nil, fmt.Errorf("enable module service: %w", err)
	}
	if _, err := m.Runner.Run(cctx, "systemctl", "start", mod.Unit); err != nil {
		// The module stays installed. Its status shows the failed service,
		// and the user can start it from Installed Modules.
		return &mod, fmt.Errorf("module is installed, but the service did not start: %w", err)
	}
	return &mod, nil
}

func fileModeFor(name string) os.FileMode {
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, ".sh") || strings.HasPrefix(lower, "bin/") || strings.HasPrefix(lower, "scripts/") {
		return 0o755
	}
	return 0o644
}

// readPackage reads the files of a module archive into memory. Only regular
// files are allowed: no links, no devices, no paths that leave the directory.
func readPackage(archivePath string) (map[string][]byte, error) {
	info, err := os.Stat(archivePath)
	if err != nil {
		return nil, fmt.Errorf("open package: %w", err)
	}
	if info.Size() <= 0 || info.Size() > MaxInstallBytes {
		return nil, fmt.Errorf("package size %d is not acceptable", info.Size())
	}
	lower := strings.ToLower(archivePath)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return readZip(archivePath)
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		f, err := os.Open(archivePath)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		gz, err := gzip.NewReader(f)
		if err != nil {
			return nil, fmt.Errorf("package is not gzip: %w", err)
		}
		defer gz.Close()
		return readTar(gz)
	default:
		return nil, fmt.Errorf("unsupported package type %q (use .tar.gz, .tgz or .zip)", filepath.Base(archivePath))
	}
}

// safeEntryName cleans an archive path and rejects anything that could leave
// the module directory.
func safeEntryName(name string) (string, error) {
	name = strings.ReplaceAll(name, "\\", "/")
	if strings.ContainsRune(name, 0) {
		return "", errors.New("invalid file name in package")
	}
	clean := path.Clean(strings.TrimLeft(name, "/"))
	if clean == "." {
		return "", nil
	}
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("unsafe path %q in package", name)
	}
	return clean, nil
}

func readTar(r io.Reader) (map[string][]byte, error) {
	files := map[string][]byte{}
	tr := tar.NewReader(r)
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read package: %w", err)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			continue
		case tar.TypeReg:
		default:
			return nil, fmt.Errorf("package contains %q, which is not a regular file", hdr.Name)
		}
		name, err := safeEntryName(hdr.Name)
		if err != nil {
			return nil, err
		}
		if name == "" {
			continue
		}
		if len(files) >= MaxInstallFiles {
			return nil, fmt.Errorf("package contains more than %d files", MaxInstallFiles)
		}
		if hdr.Size < 0 || hdr.Size > MaxInstallBytes {
			return nil, fmt.Errorf("file %q in package is too large", name)
		}
		total += hdr.Size
		if total > MaxInstallBytes {
			return nil, errors.New("package unpacks to too many bytes")
		}
		data, err := io.ReadAll(io.LimitReader(tr, hdr.Size+1))
		if err != nil {
			return nil, fmt.Errorf("read %q: %w", name, err)
		}
		if int64(len(data)) != hdr.Size {
			return nil, fmt.Errorf("file %q is truncated", name)
		}
		files[name] = data
	}
	if len(files) == 0 {
		return nil, errors.New("package is empty")
	}
	return files, nil
}

func readZip(p string) (map[string][]byte, error) {
	zr, err := zip.OpenReader(p)
	if err != nil {
		return nil, fmt.Errorf("read package: %w", err)
	}
	defer zr.Close()
	files := map[string][]byte{}
	var total uint64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if !f.FileInfo().Mode().IsRegular() {
			return nil, fmt.Errorf("package contains %q, which is not a regular file", f.Name)
		}
		name, err := safeEntryName(f.Name)
		if err != nil {
			return nil, err
		}
		if name == "" {
			continue
		}
		if len(files) >= MaxInstallFiles {
			return nil, fmt.Errorf("package contains more than %d files", MaxInstallFiles)
		}
		total += f.UncompressedSize64
		if f.UncompressedSize64 > MaxInstallBytes || total > MaxInstallBytes {
			return nil, errors.New("package unpacks to too many bytes")
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("open %q: %w", name, err)
		}
		data, err := io.ReadAll(io.LimitReader(rc, int64(f.UncompressedSize64)+1))
		rc.Close()
		if err != nil {
			return nil, fmt.Errorf("read %q: %w", name, err)
		}
		files[name] = data
	}
	if len(files) == 0 {
		return nil, errors.New("package is empty")
	}
	return files, nil
}
