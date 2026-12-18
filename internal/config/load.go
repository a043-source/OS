package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"oldpc2cloud/internal/fileutil"
)

// ErrInvalidExisting means Save refused to replace a file it could not parse.
var ErrInvalidExisting = errors.New("existing settings file is not a valid configuration object")

// Load reads and validates a configuration file. A missing file yields
// Default(). Invalid JSON or invalid values return an error; they are never
// silently replaced.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Default(), nil
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return LoadBytes(data)
}

// LoadBytes parses, migrates and validates configuration bytes.
func LoadBytes(data []byte) (*Config, error) {
	raw, err := parseObject(data)
	if err != nil {
		return nil, err
	}
	raw, err = migrate(raw)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("encode migrated configuration: %w", err)
	}
	cfg := Default()
	if err := json.Unmarshal(encoded, cfg); err != nil {
		return nil, fmt.Errorf("invalid configuration value: %w", err)
	}
	cfg.ConfigVersion = CurrentVersion
	if cfg.Network.DNS == nil {
		cfg.Network.DNS = []string{}
	}
	if err := Validate(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Save validates cfg and atomically writes it to path. Unknown fields from an
// existing valid file are preserved at every object nesting level. An existing
// file that cannot be parsed is never overwritten; use Recover first.
func Save(path string, cfg *Config) error {
	if cfg == nil {
		return errors.New("configuration is nil")
	}
	copyCfg := cfg.Clone()
	copyCfg.ConfigVersion = CurrentVersion
	if err := Validate(copyCfg); err != nil {
		return err
	}

	existing := map[string]any{}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		existing, err = parseObject(data)
		if err != nil {
			return fmt.Errorf("%w: %s: %v", ErrInvalidExisting, path, err)
		}
		existing, err = migrate(existing)
		if err != nil {
			return fmt.Errorf("%w: %s: %v", ErrInvalidExisting, path, err)
		}
	case errors.Is(err, os.ErrNotExist):
		// Fresh file: only the known schema is written.
	default:
		return fmt.Errorf("read existing %s: %w", path, err)
	}

	typedBytes, err := json.Marshal(copyCfg)
	if err != nil {
		return fmt.Errorf("encode configuration: %w", err)
	}
	typed, err := parseObject(typedBytes)
	if err != nil {
		return fmt.Errorf("encode configuration: %w", err)
	}
	merged := mergeObjects(existing, typed)
	merged["config_version"] = json.Number(strconv.Itoa(CurrentVersion))

	out, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return fmt.Errorf("encode configuration: %w", err)
	}
	out = append(out, '\n')
	if err := fileutil.WriteFile(path, out, 0o644); err != nil {
		return err
	}
	return nil
}

// mergeObjects overlays typed fields onto base. Unknown keys in base object
// values are kept when both sides have an object at the same key.
func mergeObjects(base, overlay map[string]any) map[string]any {
	if base == nil {
		base = map[string]any{}
	}
	for key, overlayValue := range overlay {
		overlayMap, overlayIsMap := overlayValue.(map[string]any)
		if overlayIsMap {
			baseMap, baseIsMap := base[key].(map[string]any)
			if !baseIsMap {
				baseMap = map[string]any{}
			}
			base[key] = mergeObjects(baseMap, overlayMap)
			continue
		}
		base[key] = overlayValue
	}
	return base
}

// Recover moves an unreadable settings file aside without deleting it. The
// caller can then write a fresh default configuration. It returns the backup
// path (empty when no file existed).
func Recover(path string) (string, error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("inspect %s: %w", path, err)
	}
	stamp := time.Now().UTC().Format("20060102-150405")
	backup := fmt.Sprintf("%s.invalid-%s", path, stamp)
	for i := 1; ; i++ {
		if _, err := os.Stat(backup); errors.Is(err, os.ErrNotExist) {
			break
		}
		backup = fmt.Sprintf("%s.invalid-%s-%d", path, stamp, i)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("create settings directory: %w", err)
	}
	if err := os.Rename(path, backup); err != nil {
		return "", fmt.Errorf("back up invalid configuration: %w", err)
	}
	return backup, nil
}

// ToJSON returns the pretty JSON representation that Save would write for a
// fresh file. It is used by tests and documentation tooling.
func ToJSON(cfg *Config) ([]byte, error) {
	if err := Validate(cfg); err != nil {
		return nil, err
	}
	typedBytes, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	obj, err := parseObject(typedBytes)
	if err != nil {
		return nil, err
	}
	out, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// DecodeIntoJSON is a small helper for tests: it turns raw JSON into a map.
func DecodeIntoJSON(data []byte) (map[string]any, error) {
	return parseObject(bytes.TrimSpace(data))
}
