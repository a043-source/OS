package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultRepository is the GitHub repository whose Releases carry the
	// OldPC2Cloud ISO image.
	DefaultRepository = "a043-source/OS"
	// ISOAssetName is the release asset the updater downloads.
	ISOAssetName = "oldpc2cloud.iso"
)

// GitHubAPI is the base URL of the GitHub REST API. Tests point it at a local
// server.
var GitHubAPI = "https://api.github.com"

var (
	repositoryPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})/([A-Za-z0-9._-]{1,100})$`)
	buildTagPattern   = regexp.MustCompile(`^build-(\d+)$`)
	sha256Pattern     = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ValidRepository reports whether repo is a safe "owner/name" GitHub
// repository path.
func ValidRepository(repo string) bool {
	m := repositoryPattern.FindStringSubmatch(strings.TrimSpace(repo))
	if m == nil {
		return false
	}
	name := m[1]
	if name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return false
	}
	return true
}

// Asset is one file attached to a GitHub Release.
type Asset struct {
	Name string
	URL  string
	Size int64
}

// Release is a published OldPC2Cloud release with its ISO asset.
type Release struct {
	Tag         string
	Name        string
	PublishedAt time.Time
	HTMLURL     string
	// ISO is the oldpc2cloud.iso asset of the release.
	ISO Asset
	// Checksum is the oldpc2cloud.iso.sha256 asset when the release has one.
	Checksum *Asset
	// Digest is the SHA-256 checksum GitHub stores for the ISO asset
	// ("digest": "sha256:..."), empty when the API does not provide one.
	Digest string
}

type apiAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
	State              string `json:"state"`
	Digest             string `json:"digest"`
}

type apiRelease struct {
	TagName     string     `json:"tag_name"`
	Name        string     `json:"name"`
	PublishedAt time.Time  `json:"published_at"`
	CreatedAt   time.Time  `json:"created_at"`
	Draft       bool       `json:"draft"`
	Prerelease  bool       `json:"prerelease"`
	HTMLURL     string     `json:"html_url"`
	Assets      []apiAsset `json:"assets"`
}

// Check queries the GitHub Releases of repository and returns the newest
// published release that carries oldpc2cloud.iso. Drafts and pre-releases are
// ignored. Releases named build-N are ordered by N, other tags by date.
func Check(ctx context.Context, client *http.Client, repository string) (*Release, error) {
	repository = strings.TrimSpace(repository)
	if !ValidRepository(repository) {
		return nil, fmt.Errorf("invalid GitHub repository %q (expected owner/name)", repository)
	}
	client = defaultClient(client)
	u := fmt.Sprintf("%s/repos/%s/releases?per_page=50", GitHubAPI, repository)
	var raw []apiRelease
	if err := getJSON(ctx, client, u, &raw); err != nil {
		return nil, fmt.Errorf("read releases of %s: %w", repository, err)
	}
	var best *Release
	for _, item := range raw {
		if item.Draft || item.Prerelease {
			continue
		}
		rel, ok := releaseFromAPI(item)
		if !ok {
			continue
		}
		if best == nil || newerRelease(rel, best) {
			best = rel
		}
	}
	if best == nil {
		return nil, fmt.Errorf("%s has no published release with %s", repository, ISOAssetName)
	}
	return best, nil
}

func releaseFromAPI(item apiRelease) (*Release, bool) {
	rel := &Release{
		Tag:         strings.TrimSpace(item.TagName),
		Name:        strings.TrimSpace(item.Name),
		PublishedAt: item.PublishedAt,
		HTMLURL:     item.HTMLURL,
	}
	if rel.PublishedAt.IsZero() {
		rel.PublishedAt = item.CreatedAt
	}
	// Prefer the exact asset name; accept another .iso only when the official
	// name is absent.
	for _, a := range item.Assets {
		if a.State == "starter" || a.BrowserDownloadURL == "" || a.Name == "" {
			continue
		}
		if strings.EqualFold(a.Name, ISOAssetName) {
			rel.ISO = Asset{Name: a.Name, URL: a.BrowserDownloadURL, Size: a.Size}
			rel.Checksum = nil
			if sum, ok := cutSHA256Digest(a.Digest); ok {
				rel.Digest = sum
			}
			break
		}
	}
	if rel.ISO.URL == "" {
		for _, a := range item.Assets {
			if a.State == "starter" || a.BrowserDownloadURL == "" || a.Name == "" {
				continue
			}
			if strings.HasSuffix(strings.ToLower(a.Name), ".iso") {
				rel.ISO = Asset{Name: a.Name, URL: a.BrowserDownloadURL, Size: a.Size}
				if sum, ok := cutSHA256Digest(a.Digest); ok {
					rel.Digest = sum
				}
				break
			}
		}
	}
	if rel.ISO.URL == "" {
		return nil, false
	}
	for _, a := range item.Assets {
		if a.State == "starter" || a.BrowserDownloadURL == "" {
			continue
		}
		if strings.EqualFold(a.Name, rel.ISO.Name+".sha256") {
			cp := Asset{Name: a.Name, URL: a.BrowserDownloadURL, Size: a.Size}
			rel.Checksum = &cp
			break
		}
	}
	return rel, true
}

// newerRelease reports whether a is newer than b. Numeric build-N tags are
// compared by number and win over other tag schemes.
func newerRelease(a, b *Release) bool {
	an, aok := buildNumber(a.Tag)
	bn, bok := buildNumber(b.Tag)
	if aok && bok && an != bn {
		return an > bn
	}
	if aok != bok {
		return aok
	}
	if !a.PublishedAt.Equal(b.PublishedAt) {
		return a.PublishedAt.After(b.PublishedAt)
	}
	return a.Tag > b.Tag
}

func cutSHA256Digest(digest string) (string, bool) {
	sum, ok := strings.CutPrefix(strings.ToLower(strings.TrimSpace(digest)), "sha256:")
	if !ok || !sha256Pattern.MatchString(sum) {
		return "", false
	}
	return sum, true
}

// buildNumber extracts N from a "build-N" tag.
func buildNumber(tag string) (int, bool) {
	m := buildTagPattern.FindStringSubmatch(strings.TrimSpace(tag))
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	return n, true
}

// IsNewer reports whether release tag latest is newer than current.
func IsNewer(current, latest string) bool {
	current = strings.TrimSpace(current)
	latest = strings.TrimSpace(latest)
	if latest == "" || latest == current {
		return false
	}
	cur, okCur := buildNumber(current)
	lat, okLat := buildNumber(latest)
	if okCur && okLat {
		return lat > cur
	}
	return true
}

// ParseChecksum extracts the SHA-256 for assetName from a checksum file. It
// accepts "HASH  name", "HASH *name", "SHA256 (name) = HASH" and a file that
// contains only the hash.
func ParseChecksum(text, assetName string) string {
	want := baseName(assetName)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			sum := strings.ToLower(fields[0])
			name := strings.TrimPrefix(fields[1], "*")
			if sha256Pattern.MatchString(sum) && strings.EqualFold(baseName(name), want) {
				return sum
			}
		}
		if strings.HasPrefix(strings.ToUpper(line), "SHA256") {
			open := strings.Index(line, "(")
			closeIdx := strings.Index(line, ")")
			eq := strings.Index(line, "=")
			if open >= 0 && closeIdx > open && eq > closeIdx {
				name := strings.TrimSpace(line[open+1 : closeIdx])
				sum := strings.ToLower(strings.TrimSpace(line[eq+1:]))
				if strings.EqualFold(name, want) && sha256Pattern.MatchString(sum) {
					return sum
				}
			}
		}
	}
	trimmed := strings.TrimSpace(text)
	if fields := strings.Fields(trimmed); len(fields) == 1 {
		sum := strings.ToLower(strings.TrimPrefix(fields[0], "*"))
		if sha256Pattern.MatchString(sum) {
			return sum
		}
	}
	return ""
}

func baseName(name string) string {
	name = strings.TrimSpace(name)
	if i := strings.LastIndexAny(name, "/\\"); i >= 0 {
		name = name[i+1:]
	}
	return strings.ToLower(name)
}

// FetchChecksum returns the expected SHA-256 of the ISO of rel. It prefers the
// .sha256 asset and falls back to the digest GitHub stores for the asset.
func FetchChecksum(ctx context.Context, client *http.Client, rel *Release) (string, error) {
	if rel == nil {
		return "", errors.New("release is missing")
	}
	client = defaultClient(client)
	if rel.Checksum != nil && rel.Checksum.URL != "" {
		data, err := getBytes(ctx, client, rel.Checksum.URL, 64*1024, "")
		if err == nil {
			if sum := ParseChecksum(string(data), rel.ISO.Name); sum != "" {
				return sum, nil
			}
			if rel.Digest == "" {
				return "", fmt.Errorf("checksum file %s does not list %s", rel.Checksum.Name, rel.ISO.Name)
			}
		} else if rel.Digest == "" {
			return "", fmt.Errorf("download checksum: %w", err)
		}
	}
	if rel.Digest != "" {
		return rel.Digest, nil
	}
	return "", fmt.Errorf("release %s has no SHA-256 checksum for %s", rel.Tag, rel.ISO.Name)
}

func defaultClient(client *http.Client) *http.Client {
	if client != nil {
		return client
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func getJSON(ctx context.Context, client *http.Client, u string, out any) error {
	data, err := getBytes(ctx, client, u, 8*1024*1024, "application/vnd.github+json")
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("parse GitHub answer: %w", err)
	}
	return nil
}

func getBytes(ctx context.Context, client *http.Client, u string, limit int64, accept string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	req.Header.Set("User-Agent", "OldPC2Cloud/updater")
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
