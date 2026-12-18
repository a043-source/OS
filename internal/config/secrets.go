package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"

	"oldpc2cloud/internal/fileutil"
)

// Secrets holds secret material kept outside settings.json. The file is written
// atomically with mode 0600. Values are never logged or stored in Config.
type Secrets struct {
	Version int               `json:"version"`
	Values  map[string]string `json:"values"`
}

var secretKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)

// LoadSecrets reads the secrets file. A missing file yields an empty store.
func LoadSecrets(path string) (*Secrets, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &Secrets{Version: 1, Values: map[string]string{}}, nil
		}
		return nil, fmt.Errorf("read secrets file: %w", err)
	}
	var s Secrets
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("invalid secrets file: %w", err)
	}
	if s.Values == nil {
		s.Values = map[string]string{}
	}
	if s.Version == 0 {
		s.Version = 1
	}
	return &s, nil
}

// SaveSecrets validates and atomically writes the secrets file with mode 0600.
func SaveSecrets(path string, s *Secrets) error {
	if s == nil {
		return errors.New("secrets is nil")
	}
	copySecrets := &Secrets{Version: 1, Values: map[string]string{}}
	for k, v := range s.Values {
		if !secretKeyPattern.MatchString(k) {
			return fmt.Errorf("invalid secret key %q", k)
		}
		copySecrets.Values[k] = v
	}
	data, err := json.MarshalIndent(copySecrets, "", "  ")
	if err != nil {
		return fmt.Errorf("encode secrets: %w", err)
	}
	data = append(data, '\n')
	return fileutil.WriteFile(path, data, 0o600)
}

// SetSecret stores one secret value.
func SetSecret(path, key, value string) error {
	if !secretKeyPattern.MatchString(key) {
		return fmt.Errorf("invalid secret key %q", key)
	}
	s, err := LoadSecrets(path)
	if err != nil {
		return err
	}
	s.Values[key] = value
	return SaveSecrets(path, s)
}

// DeleteSecret removes one secret value.
func DeleteSecret(path, key string) error {
	s, err := LoadSecrets(path)
	if err != nil {
		return err
	}
	delete(s.Values, key)
	return SaveSecrets(path, s)
}
