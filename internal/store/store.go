// Package store contains the module marketplace code. The App Store uses
// github.go to find public repositories with the module topic and their latest
// release. This file defines the older repository index format, a real GitHub
// raw-index fetcher, validation, dependency resolution and update detection
// that is kept for compatibility.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"oldpc2cloud/internal/modules"
)

// IndexSchemaVersion is the only module index schema this build understands.
const IndexSchemaVersion = 1

// MaxIndexBytes limits the size of a downloaded index.
const MaxIndexBytes = 512 * 1024

// Artifact describes a downloadable module package.
type Artifact struct {
	URL       string `json:"url"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

// Listing is one module offer in the repository index.
type Listing struct {
	ID            string                `json:"id"`
	Name          string                `json:"name"`
	Version       string                `json:"version"`
	Description   string                `json:"description"`
	Maintainer    string                `json:"maintainer"`
	Dependencies  []string              `json:"dependencies"`
	Compatibility modules.Compatibility `json:"compatibility"`
	Artifact      Artifact              `json:"artifact"`
	ConfigSchema  map[string]any        `json:"config_schema,omitempty"`
}

// Index is the repository catalog document (index.json).
type Index struct {
	SchemaVersion int       `json:"schema_version"`
	Modules       []Listing `json:"modules"`
}

// Repository points at a GitHub-hosted module catalog.
type Repository struct {
	URL       string
	IndexPath string
	Client    *http.Client
}

var (
	githubNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	sha256Pattern     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	moduleIDPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,31}$`)
)

// RawIndexURL converts https://github.com/OWNER/REPO into the raw URL of the
// index on the repository's default branch (HEAD).
func RawIndexURL(repoURL, indexPath string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(repoURL))
	if err != nil || u == nil {
		return "", errors.New("invalid repository URL")
	}
	host := strings.ToLower(u.Hostname())
	if u.Scheme != "https" || (host != "github.com" && host != "www.github.com") {
		return "", errors.New("module repository must be an https://github.com/OWNER/REPO URL")
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 2 {
		return "", errors.New("module repository URL must have the form https://github.com/OWNER/REPO")
	}
	owner := parts[0]
	repo := strings.TrimSuffix(parts[1], ".git")
	if !githubNamePattern.MatchString(owner) || !githubNamePattern.MatchString(repo) || owner == "." || owner == ".." || repo == "." || repo == ".." {
		return "", errors.New("invalid GitHub owner or repository name")
	}
	indexPath = strings.TrimPrefix(strings.TrimSpace(indexPath), "/")
	if indexPath == "" || strings.Contains(indexPath, "..") || strings.HasPrefix(indexPath, "/") {
		return "", errors.New("invalid index path")
	}
	segments := strings.Split(indexPath, "/")
	escaped := make([]string, 0, len(segments))
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			return "", errors.New("invalid index path")
		}
		escaped = append(escaped, url.PathEscape(seg))
	}
	return "https://raw.githubusercontent.com/" + owner + "/" + repo + "/HEAD/" + strings.Join(escaped, "/"), nil
}

// FetchIndex downloads and validates a repository index from GitHub.
func (r Repository) FetchIndex(ctx context.Context) (*Index, error) {
	rawURL, err := RawIndexURL(r.URL, r.IndexPath)
	if err != nil {
		return nil, err
	}
	return FetchIndexURL(ctx, r.Client, rawURL)
}

// FetchIndexURL downloads and validates an index from any HTTP(S) URL. It is
// exported so tests and local mirrors can exercise the real fetch path.
func FetchIndexURL(ctx context.Context, client *http.Client, indexURL string) (*Index, error) {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, indexURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create index request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "OldPC2Cloud/"+strings.TrimSpace("store"))
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download module index: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download module index: server answered HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxIndexBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read module index: %w", err)
	}
	if len(data) > MaxIndexBytes {
		return nil, fmt.Errorf("module index exceeds %d bytes", MaxIndexBytes)
	}
	return ParseIndex(data)
}

// ParseIndex strictly decodes and validates an index document.
func ParseIndex(data []byte) (*Index, error) {
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	var idx Index
	if err := dec.Decode(&idx); err != nil {
		return nil, fmt.Errorf("parse module index: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("parse module index: trailing data")
	}
	if err := idx.Validate(); err != nil {
		return nil, err
	}
	return &idx, nil
}

// Validate checks the index schema, module metadata and dependency graph.
func (idx *Index) Validate() error {
	if idx == nil {
		return errors.New("module index is nil")
	}
	if idx.SchemaVersion != IndexSchemaVersion {
		return fmt.Errorf("unsupported module index schema_version %d", idx.SchemaVersion)
	}
	byID := map[string]Listing{}
	for i, m := range idx.Modules {
		if !moduleIDPattern.MatchString(m.ID) {
			return fmt.Errorf("module %d: invalid id %q", i, m.ID)
		}
		if _, dup := byID[m.ID]; dup {
			return fmt.Errorf("duplicate module id %q", m.ID)
		}
		if strings.TrimSpace(m.Name) == "" || strings.TrimSpace(m.Description) == "" {
			return fmt.Errorf("module %q: name and description are required", m.ID)
		}
		if _, err := modules.ParseSemver(m.Version); err != nil {
			return fmt.Errorf("module %q: %w", m.ID, err)
		}
		if len(m.Compatibility.Architectures) == 0 {
			return fmt.Errorf("module %q: compatibility.architectures is required", m.ID)
		}
		if _, err := modules.ParseSemver(m.Compatibility.MinOldPC2Cloud); err != nil {
			return fmt.Errorf("module %q: compatibility.min_oldpc2cloud: %w", m.ID, err)
		}
		au, err := url.Parse(m.Artifact.URL)
		if err != nil || au == nil || (au.Scheme != "https" && au.Scheme != "http") || au.Host == "" {
			return fmt.Errorf("module %q: artifact.url must be an absolute HTTP(S) URL", m.ID)
		}
		if !sha256Pattern.MatchString(m.Artifact.SHA256) {
			return fmt.Errorf("module %q: artifact.sha256 must be 64 lowercase hex characters", m.ID)
		}
		if m.Artifact.SizeBytes <= 0 {
			return fmt.Errorf("module %q: artifact.size_bytes must be positive", m.ID)
		}
		seenDeps := map[string]bool{}
		for _, dep := range m.Dependencies {
			if !moduleIDPattern.MatchString(dep) {
				return fmt.Errorf("module %q: invalid dependency %q", m.ID, dep)
			}
			if dep == m.ID {
				return fmt.Errorf("module %q: depends on itself", m.ID)
			}
			if seenDeps[dep] {
				return fmt.Errorf("module %q: duplicate dependency %q", m.ID, dep)
			}
			seenDeps[dep] = true
		}
		byID[m.ID] = m
	}
	for _, m := range idx.Modules {
		for _, dep := range m.Dependencies {
			if _, ok := byID[dep]; !ok {
				return fmt.Errorf("module %q depends on unknown module %q", m.ID, dep)
			}
		}
	}
	// Cycle detection with three colors (0 unvisited, 1 visiting, 2 done).
	color := map[string]int{}
	var visit func(id string) error
	visit = func(id string) error {
		switch color[id] {
		case 1:
			return fmt.Errorf("dependency cycle includes module %q", id)
		case 2:
			return nil
		}
		color[id] = 1
		for _, dep := range byID[id].Dependencies {
			if err := visit(dep); err != nil {
				return err
			}
		}
		color[id] = 2
		return nil
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if err := visit(id); err != nil {
			return err
		}
	}
	return nil
}

// ResolveInstallOrder returns the listings needed to install the requested
// modules, dependencies first. Modules already installed at a satisfying
// version are skipped. Dependencies are installed before their dependants.
func (idx *Index) ResolveInstallOrder(requested []string, installed map[string]string) ([]Listing, error) {
	if idx == nil {
		return nil, errors.New("module index is nil")
	}
	byID := map[string]Listing{}
	for _, m := range idx.Modules {
		byID[m.ID] = m
	}
	state := map[string]int{} // 0 unvisited, 1 visiting, 2 done
	var order []Listing
	var visit func(id string) error
	visit = func(id string) error {
		mod, ok := byID[id]
		if !ok {
			return fmt.Errorf("module %q is not in the repository index", id)
		}
		if instVer, installedOK := installed[id]; installedOK {
			iv, e1 := modules.ParseSemver(instVer)
			mv, e2 := modules.ParseSemver(mod.Version)
			if e1 == nil && e2 == nil && iv.Compare(mv) >= 0 {
				return nil
			}
		}
		switch state[id] {
		case 1:
			return fmt.Errorf("dependency cycle includes module %q", id)
		case 2:
			return nil
		}
		state[id] = 1
		for _, dep := range mod.Dependencies {
			if _, installedOK := installed[dep]; installedOK {
				// Already installed; no action needed. Exact version constraints
				// are reserved for a future schema version.
				continue
			}
			if err := visit(dep); err != nil {
				return err
			}
		}
		state[id] = 2
		order = append(order, mod)
		return nil
	}
	seen := map[string]bool{}
	for _, id := range requested {
		if seen[id] {
			continue
		}
		seen[id] = true
		if err := visit(id); err != nil {
			return nil, err
		}
	}
	return order, nil
}

// Update describes an available newer version of an installed module.
type Update struct {
	ID        string
	Installed string
	Available string
}

// AvailableUpdates compares installed versions against the index.
func (idx *Index) AvailableUpdates(installed map[string]string) ([]Update, error) {
	if idx == nil {
		return nil, errors.New("module index is nil")
	}
	var updates []Update
	for _, m := range idx.Modules {
		curStr, ok := installed[m.ID]
		if !ok {
			continue
		}
		cur, err := modules.ParseSemver(curStr)
		if err != nil {
			continue
		}
		avail, err := modules.ParseSemver(m.Version)
		if err != nil {
			return nil, fmt.Errorf("module %q: %w", m.ID, err)
		}
		if avail.Compare(cur) > 0 {
			updates = append(updates, Update{ID: m.ID, Installed: curStr, Available: m.Version})
		}
	}
	sort.Slice(updates, func(i, j int) bool { return updates[i].ID < updates[j].ID })
	return updates, nil
}
