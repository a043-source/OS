package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
)

// parseObject decodes exactly one JSON object, preserving numbers verbatim.
func parseObject(data []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	// Reject trailing tokens or garbage such as "{} {}" or "{} x".
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("invalid JSON: trailing data after the root object")
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("invalid JSON: root value must be an object")
	}
	return obj, nil
}

// migrate upgrades the raw settings tree to CurrentVersion. Unknown fields are
// kept; only renamed legacy fields are moved or removed.
func migrate(raw map[string]any) (map[string]any, error) {
	if raw == nil {
		return nil, fmt.Errorf("invalid configuration: missing root object")
	}
	version, err := rawVersion(raw)
	if err != nil {
		return nil, err
	}
	if version > CurrentVersion {
		return nil, fmt.Errorf("configuration version %d is newer than supported version %d", version, CurrentVersion)
	}
	if version < 0 {
		return nil, fmt.Errorf("configuration version %d is invalid", version)
	}

	if version == 0 {
		if err := migrateV0toV1(raw); err != nil {
			return nil, err
		}
		version = 1
	}
	if version == 1 {
		if err := migrateV1toV2(raw); err != nil {
			return nil, err
		}
		version = 2
	}
	if version == 2 {
		if err := migrateV2toV3(raw); err != nil {
			return nil, err
		}
		version = 3
	}
	if version != CurrentVersion {
		return nil, fmt.Errorf("no migration path from configuration version %d", version)
	}
	// Older configurations may use removed neon themes. Map them to the
	// black-and-white dark theme; the accent color keeps its default.
	if iface, ok := raw["interface"].(map[string]any); ok {
		if theme, ok := iface["theme"].(string); ok && (theme == "amber" || theme == "contrast") {
			iface["theme"] = "dark"
		}
	}
	raw["config_version"] = json.Number(strconv.Itoa(CurrentVersion))
	return raw, nil
}

func rawVersion(raw map[string]any) (int, error) {
	value, ok := raw["config_version"]
	if !ok {
		return 0, nil
	}
	number, ok := value.(json.Number)
	if !ok {
		return 0, fmt.Errorf("config_version must be an integer")
	}
	n, err := strconv.Atoi(number.String())
	if err != nil {
		return 0, fmt.Errorf("config_version must be an integer")
	}
	return n, nil
}

// migrateV0toV1 moves unversioned top-level legacy values into their sections.
func migrateV0toV1(raw map[string]any) error {
	system, err := ensureMap(raw, "system")
	if err != nil {
		return err
	}
	iface, err := ensureMap(raw, "interface")
	if err != nil {
		return err
	}
	moveKey(raw, "name", system, "name")
	moveKey(raw, "hostname", system, "hostname")
	moveKey(raw, "language", system, "language")
	moveKey(raw, "timezone", system, "timezone")
	moveKey(raw, "keyboard_layout", system, "keyboard_layout")
	moveKey(raw, "theme", iface, "theme")
	raw["config_version"] = json.Number("1")
	return nil
}

// migrateV1toV2 nests startup sound settings and renames two fields.
func migrateV1toV2(raw map[string]any) error {
	sound, err := ensureMap(raw, "sound")
	if err != nil {
		return err
	}
	startup, err := ensureMap(sound, "startup")
	if err != nil {
		return err
	}
	moveKey(sound, "startup_enabled", startup, "enabled")
	moveKey(sound, "startup_file", startup, "file")
	moveKey(sound, "startup_volume", startup, "volume")

	store, err := ensureMap(raw, "store")
	if err != nil {
		return err
	}
	moveKey(store, "repo", store, "repository")

	iface, err := ensureMap(raw, "interface")
	if err != nil {
		return err
	}
	moveKey(iface, "show_stats", iface, "show_system_stats")

	raw["config_version"] = json.Number("2")
	return nil
}

// migrateV2toV3 turns on automatic updates and adds the release repository.
// Until version 2 automatic checks were reserved and always off, so the new
// automatic update flow is enabled for every existing configuration.
func migrateV2toV3(raw map[string]any) error {
	updates, err := ensureMap(raw, "updates")
	if err != nil {
		return err
	}
	updates["auto_check"] = true
	if _, exists := updates["repository"]; !exists {
		updates["repository"] = DefaultUpdateRepository
	}
	raw["config_version"] = json.Number("3")
	return nil
}

// ensureMap returns parent[key] as an object, creating it if absent.
func ensureMap(parent map[string]any, key string) (map[string]any, error) {
	value, ok := parent[key]
	if !ok || value == nil {
		m := map[string]any{}
		parent[key] = m
		return m, nil
	}
	m, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("field %q must be an object", key)
	}
	return m, nil
}

// moveKey moves from[oldKey] to to[newKey] when the old key exists and the new
// key is not already set.
func moveKey(from map[string]any, oldKey string, to map[string]any, newKey string) {
	value, ok := from[oldKey]
	if !ok {
		return
	}
	if _, exists := to[newKey]; !exists {
		to[newKey] = value
	}
	delete(from, oldKey)
}
