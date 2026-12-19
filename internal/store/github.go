package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
)

// DefaultOwner is the GitHub account whose public repositories are searched
// for modules.
const DefaultOwner = "a043-source"

// DefaultTopic is the GitHub topic a repository must have to appear in the
// OldPC2Cloud App Store.
const DefaultTopic = "module-os"

// GitHubAPI is the base URL of the GitHub REST API. Tests point it at a local
// server.
var GitHubAPI = "https://api.github.com"

var (
	githubOwnerPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	// moduleAssetExt lists the file types a module release may attach.
	moduleAssetExt = []string{".tar.gz", ".tgz", ".tar.xz", ".txz", ".tar.zst", ".zip"}
	checksumExt    = []string{".sha256", ".sha256sum", ".sha256.txt"}
	manifestNames  = []string{"module.json", "module.json.in", "manifest.json"}
	scriptNames    = []string{"install.sh", "build.sh"}
)

// ModuleRepo is one public repository that carries the module topic.
type ModuleRepo struct {
	Owner       string
	Name        string
	Description string
	URL         string
	Topic       bool
	// Release is the latest published release, nil when the repository has
	// no release yet.
	Release *Release
	// ModuleID is the "id" from the module manifest in the default branch.
	// It is the directory name the module manager expects.
	ModuleID string
	// Manifest is the manifest JSON text found in the default branch, or "".
	Manifest string
	// ManifestName is the display name from the manifest ("" if none).
	ManifestName string
	// Asset is the downloadable module file from the latest release.
	Asset *ReleaseAsset
}

// RepoPath returns "owner/name" as used in GitHub API paths.
func (r ModuleRepo) RepoPath() string { return r.Owner + "/" + r.Name }

// DisplayName returns the module name from the manifest, or the repository
// name when no manifest was found.
func DisplayName(r ModuleRepo) string {
	if r.ManifestName != "" {
		return r.ManifestName
	}
	if r.Manifest != "" {
		var man struct {
			Name string `json:"name"`
		}
		if json.Unmarshal([]byte(r.Manifest), &man) == nil && strings.TrimSpace(man.Name) != "" {
			return strings.TrimSpace(man.Name)
		}
	}
	return r.Name
}

// Release describes the latest release of a module repository.
type Release struct {
	Tag         string
	Name        string
	PublishedAt string
	Assets      []ReleaseAsset
	// digestURL is the API URL of the release assets (for the GitHub asset
	// digest field). It is empty when the release came from a test listing.
	digestURL string
}

// ReleaseAsset is one file attached to a release.
type ReleaseAsset struct {
	Name        string
	DownloadURL string
	Size        int64
}

// Download is a downloaded module package that passed the checksum check.
type Package struct {
	Path   string
	SHA256 string
	Size   int64
}

// Catalog lists the public repositories of owner that carry topic and have a
// GitHub Release. Repositories without a release are returned too so the UI
// can say why they cannot be installed yet.
func Catalog(ctx context.Context, client *http.Client, owner, topic string) ([]ModuleRepo, error) {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	owner = strings.TrimSpace(owner)
	if !githubOwnerPattern.MatchString(owner) {
		return nil, fmt.Errorf("invalid GitHub account name %q", owner)
	}
	topic = strings.ToLower(strings.TrimSpace(topic))
	if topic == "" {
		return nil, errors.New("GitHub topic is empty")
	}
	var repos []ModuleRepo
	seen := map[string]bool{}
	for page := 1; page <= 5; page++ {
		u := fmt.Sprintf("%s/users/%s/repos?type=public&per_page=100&page=%d", GitHubAPI, url.PathEscape(owner), page)
		var list []struct {
			Name        string   `json:"name"`
			FullName    string   `json:"full_name"`
			Description string   `json:"description"`
			HTMLURL     string   `json:"html_url"`
			Topics      []string `json:"topics"`
			Fork        bool     `json:"fork"`
		}
		if err := getJSON(ctx, client, u, &list); err != nil {
			return nil, fmt.Errorf("list repositories of %s: %w", owner, err)
		}
		for _, raw := range list {
			name := strings.TrimSpace(raw.Name)
			if name == "" || raw.Fork || !githubNamePattern.MatchString(name) {
				continue
			}
			if !hasTopic(raw.Topics, topic) {
				continue
			}
			key := strings.ToLower(name)
			if seen[key] {
				continue
			}
			seen[key] = true
			repo := ModuleRepo{
				Owner:       owner,
				Name:        name,
				Description: strings.TrimSpace(raw.Description),
				URL:         fmt.Sprintf("https://github.com/%s/%s", owner, name),
				Topic:       true,
			}
			repos = append(repos, repo)
		}
		if len(list) < 100 {
			break
		}
	}
	sort.Slice(repos, func(i, j int) bool {
		return strings.ToLower(repos[i].Name) < strings.ToLower(repos[j].Name)
	})
	for i := range repos {
		fillRepo(ctx, client, &repos[i])
	}
	return repos, nil
}

func hasTopic(topics []string, want string) bool {
	for _, t := range topics {
		if strings.EqualFold(strings.TrimSpace(t), want) {
			return true
		}
	}
	return false
}

// fillRepo loads the latest release and the module manifest of one repository.
// A missing release or manifest is not an error; the repo stays visible but
// cannot be installed.
func fillRepo(ctx context.Context, client *http.Client, repo *ModuleRepo) {
	base := fmt.Sprintf("%s/repos/%s/%s", GitHubAPI, url.PathEscape(repo.Owner), url.PathEscape(repo.Name))
	var rel struct {
		TagName     string `json:"tag_name"`
		Name        string `json:"name"`
		PublishedAt string `json:"published_at"`
		Draft       bool   `json:"draft"`
		Prerelease  bool   `json:"prerelease"`
		AssetsURL   string `json:"assets_url"`
		Assets      []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
			Size               int64  `json:"size"`
			State              string `json:"state"`
		} `json:"assets"`
	}
	if err := getJSON(ctx, client, base+"/releases/latest", &rel); err == nil && !rel.Draft && !rel.Prerelease {
		r := &Release{Tag: rel.TagName, Name: rel.Name, PublishedAt: rel.PublishedAt, digestURL: rel.AssetsURL}
		for _, a := range rel.Assets {
			if a.State == "starter" || a.BrowserDownloadURL == "" {
				continue
			}
			r.Assets = append(r.Assets, ReleaseAsset{Name: a.Name, DownloadURL: a.BrowserDownloadURL, Size: a.Size})
		}
		repo.Release = r
		repo.Asset = pickModuleAsset(r.Assets)
	}
	for _, name := range manifestNames {
		rawURL := fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/HEAD/%s", repo.Owner, repo.Name, name)
		data, err := getBytes(ctx, client, rawURL, 64*1024, "application/json")
		if err != nil {
			continue
		}
		var man struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if json.Unmarshal(data, &man) == nil && moduleIDPattern.MatchString(man.ID) {
			repo.ModuleID = man.ID
			repo.Manifest = string(data)
			if n := strings.TrimSpace(man.Name); n != "" {
				repo.ManifestName = n
			}
			break
		}
	}
}

// pickModuleAsset chooses the module package from a release. A .sha256 file
// next to it is not a package. The last match wins so a repository never needs
// to delete old files from a release.
func pickModuleAsset(assets []ReleaseAsset) *ReleaseAsset {
	var picked *ReleaseAsset
	for i := range assets {
		a := assets[i]
		lower := strings.ToLower(a.Name)
		if isChecksumName(lower) || isManifestOrScript(lower) {
			continue
		}
		for _, ext := range moduleAssetExt {
			if strings.HasSuffix(lower, ext) {
				cp := a
				picked = &cp
				break
			}
		}
	}
	if picked != nil {
		return picked
	}
	// Fall back to any other file that is not a checksum or a small manifest.
	for i := range assets {
		a := assets[i]
		lower := strings.ToLower(a.Name)
		if isChecksumName(lower) || isManifestOrScript(lower) || strings.HasSuffix(lower, ".json") {
			continue
		}
		cp := a
		return &cp
	}
	return nil
}

func isChecksumName(lower string) bool {
	for _, ext := range checksumExt {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return lower == "sha256sums" || lower == "sha256sums.txt" || strings.HasSuffix(lower, ".sha256")
}

func isManifestOrScript(lower string) bool {
	for _, n := range manifestNames {
		if lower == n {
			return true
		}
	}
	for _, n := range scriptNames {
		if lower == n {
			return true
		}
	}
	return false
}

// ChecksumURL returns the URL of the checksum file for asset, or "" when the
// release has none. Supported names: <asset>.sha256, <asset>.sha256sum and a
// shared SHA256SUMS file that lists the asset.
func ChecksumURL(rel *Release, asset ReleaseAsset) string {
	if rel == nil || asset.DownloadURL == "" {
		return ""
	}
	for _, ext := range checksumExt {
		want := strings.ToLower(asset.Name + ext)
		for _, a := range rel.Assets {
			if strings.ToLower(a.Name) == want {
				return a.DownloadURL
			}
		}
	}
	return ""
}

// ParseChecksumFile extracts the SHA-256 for assetName from a checksum file.
// It accepts "HASH  name", "HASH *name" and "SHA256 (name) = HASH" lines.
func ParseChecksumFile(text, assetName string) string {
	want := path.Base(strings.TrimSpace(assetName))
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if sha256Pattern.MatchString(strings.ToLower(fields[0])) && len(fields) >= 2 {
			name := strings.TrimPrefix(fields[1], "*")
			name = path.Base(strings.TrimSpace(strings.TrimLeft(name, "\\")))
			if name == want {
				return strings.ToLower(fields[0])
			}
			continue
		}
		// BSD style: SHA256 (name) = hash
		if strings.HasPrefix(strings.ToUpper(line), "SHA256") {
			open := strings.Index(line, "(")
			close := strings.Index(line, ")")
			eq := strings.Index(line, "=")
			if open >= 0 && close > open && eq > close {
				name := path.Base(strings.TrimSpace(line[open+1 : close]))
				sum := strings.ToLower(strings.TrimSpace(line[eq+1:]))
				if name == want && sha256Pattern.MatchString(sum) {
					return sum
				}
			}
		}
	}
	// A file that only contains one hash (no name) belongs to the asset.
	single := strings.TrimSpace(strings.Split(strings.TrimSpace(text), "\n")[0])
	single = strings.ToLower(strings.TrimPrefix(single, "*"))
	if sha256Pattern.MatchString(single) && len(strings.Fields(strings.TrimSpace(text))) == 1 {
		return single
	}
	return ""
}

// MaxModuleBytes limits a module download. OldPC2Cloud runs from a live image
// with limited RAM, so a single module file must stay small.
const MaxModuleBytes = 256 * 1024 * 1024

// FetchChecksum downloads the checksum for asset and returns the expected
// SHA-256, or "" when the release has no checksum file.
func FetchChecksum(ctx context.Context, client *http.Client, rel *Release, asset ReleaseAsset) (string, error) {
	u := ChecksumURL(rel, asset)
	if u == "" {
		return "", nil
	}
	data, err := getBytes(ctx, client, u, 64*1024, "")
	if err != nil {
		return "", fmt.Errorf("download checksum: %w", err)
	}
	sum := ParseChecksumFile(string(data), asset.Name)
	if sum == "" {
		return "", fmt.Errorf("checksum file does not list %s", asset.Name)
	}
	return sum, nil
}

// Download fetches the module package into dir and verifies its size and
// SHA-256 checksum (when the release provides one). The file is written to a
// temporary name first so a partial download can never be used.
func Download(ctx context.Context, client *http.Client, rel *Release, asset ReleaseAsset, dir string) (*Package, error) {
	if asset.DownloadURL == "" || asset.Name == "" {
		return nil, errors.New("release asset is missing")
	}
	// The file name comes from the release; keep only the base name so a
	// repository cannot write outside the download directory.
	name := path.Base(strings.ReplaceAll(asset.Name, "\\", "/"))
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\:") || strings.HasPrefix(name, ".") {
		return nil, fmt.Errorf("unsupported release asset name %q", asset.Name)
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	want, err := FetchChecksum(ctx, client, rel, asset)
	if err != nil {
		return nil, err
	}
	if want == "" && rel != nil {
		// GitHub release assets can carry a SHA-256 digest. Use it when no
		// checksum file is present.
		if d, ok := releaseAssetDigest(ctx, client, rel, asset); ok {
			want = d
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.DownloadURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "OldPC2Cloud/store")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", asset.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: server answered HTTP %d", asset.Name, resp.StatusCode)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	final := path.Join(dir, name)
	tmp, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	defer func() {
		tmp.Close()
		os.Remove(tmpName)
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, MaxModuleBytes+1))
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", asset.Name, err)
	}
	tmp.Close()
	if n > MaxModuleBytes {
		return nil, fmt.Errorf("%s is larger than %d MiB", asset.Name, MaxModuleBytes/(1024*1024))
	}
	if asset.Size > 0 && n != asset.Size {
		return nil, fmt.Errorf("%s has %d bytes, the release lists %d", asset.Name, n, asset.Size)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if want != "" && got != want {
		return nil, fmt.Errorf("checksum mismatch for %s", asset.Name)
	}
	if err := os.Rename(tmpName, final); err != nil {
		return nil, err
	}
	return &Package{Path: final, SHA256: got, Size: n}, nil
}

// releaseAssetDigest reads the "digest" field ("sha256:...") that GitHub adds
// to release assets. It re-reads the latest release from the API.
func releaseAssetDigest(ctx context.Context, client *http.Client, rel *Release, asset ReleaseAsset) (string, bool) {
	u := rel.digestURL
	if u == "" {
		return "", false
	}
	var files []struct {
		Name   string `json:"name"`
		Digest string `json:"digest"`
	}
	if err := getJSON(ctx, client, u, &files); err != nil {
		return "", false
	}
	for _, f := range files {
		if f.Name != asset.Name {
			continue
		}
		sum, ok := strings.CutPrefix(strings.ToLower(f.Digest), "sha256:")
		if ok && sha256Pattern.MatchString(sum) {
			return sum, true
		}
	}
	return "", false
}

func getJSON(ctx context.Context, client *http.Client, u string, out any) error {
	data, err := getBytes(ctx, client, u, MaxIndexBytes, "application/vnd.github+json")
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("parse GitHub answer: %w", err)
	}
	return nil
}

func getBytes(ctx context.Context, client *http.Client, u string, limit int64, accept string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	req.Header.Set("User-Agent", "OldPC2Cloud/store")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("server answered HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("answer exceeds %d bytes", limit)
	}
	return data, nil
}
