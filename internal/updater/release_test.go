package updater

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIsNewer(t *testing.T) {
	cases := []struct {
		current, latest string
		want            bool
	}{
		{"build-12", "build-13", true},
		{"build-12", "build-12", false},
		{"build-12", "build-9", false},
		{"build-9", "build-12", true},
		{"dev", "build-1", true},
		{"build-12", "", false},
		{"", "build-1", true},
		{"build-12", "nightly", true},
	}
	for _, tc := range cases {
		if got := IsNewer(tc.current, tc.latest); got != tc.want {
			t.Errorf("IsNewer(%q, %q) = %v, want %v", tc.current, tc.latest, got, tc.want)
		}
	}
}

func TestValidRepository(t *testing.T) {
	good := []string{"a043-source/OS", "a/al.cd-1_x", "A1/b"}
	bad := []string{"", "no-slash", "a/b/c", "../x", "a/..", "a/.hidden", "-a/b", "a/b c", "a/b?x"}
	for _, r := range good {
		if !ValidRepository(r) {
			t.Errorf("ValidRepository(%q) = false, want true", r)
		}
	}
	for _, r := range bad {
		if ValidRepository(r) {
			t.Errorf("ValidRepository(%q) = true, want false", r)
		}
	}
}

func TestParseChecksum(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	text := fmt.Sprintf("%s  oldpc2cloud.iso\n", sum)
	if got := ParseChecksum(text, "oldpc2cloud.iso"); got != sum {
		t.Errorf("ParseChecksum = %q", got)
	}
	if got := ParseChecksum(sum+"\n", "oldpc2cloud.iso"); got != sum {
		t.Errorf("single-line ParseChecksum = %q", got)
	}
	if got := ParseChecksum(fmt.Sprintf("SHA256 (oldpc2cloud.iso) = %s\n", sum), "oldpc2cloud.iso"); got != sum {
		t.Errorf("BSD ParseChecksum = %q", got)
	}
	if got := ParseChecksum(fmt.Sprintf("%s  other.iso\n", sum), "oldpc2cloud.iso"); got != "" {
		t.Errorf("ParseChecksum for other file = %q, want empty", got)
	}
}

func TestCheckSelectsNewestPublishedBuild(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		releases := []map[string]any{
			{
				"tag_name": "build-11", "name": "older", "published_at": "2026-12-19T10:00:00Z", "draft": false, "prerelease": false,
				"assets": []map[string]any{
					{"name": "oldpc2cloud.iso", "browser_download_url": "http://example.invalid/11.iso", "size": 100, "state": "uploaded"},
					{"name": "oldpc2cloud.iso.sha256", "browser_download_url": "http://example.invalid/11.sha256", "size": 80, "state": "uploaded"},
				},
			},
			{
				"tag_name": "build-12", "name": "newest", "published_at": "2026-12-20T14:49:05Z", "draft": false, "prerelease": false,
				"assets": []map[string]any{
					{"name": "oldpc2cloud.iso.sha256", "browser_download_url": "http://example.invalid/12.sha256", "size": 80, "state": "uploaded"},
					{"name": "oldpc2cloud.iso", "browser_download_url": "http://example.invalid/12.iso", "size": 1234, "state": "uploaded", "digest": "sha256:" + strings.Repeat("cd", 32)},
				},
			},
			{
				"tag_name": "build-99", "name": "draft", "published_at": "2026-12-21T10:00:00Z", "draft": true,
				"assets": []map[string]any{{"name": "oldpc2cloud.iso", "browser_download_url": "http://example.invalid/99.iso", "size": 10}},
			},
			{
				"tag_name": "build-100", "name": "pre", "published_at": "2026-12-21T11:00:00Z", "prerelease": true,
				"assets": []map[string]any{{"name": "oldpc2cloud.iso", "browser_download_url": "http://example.invalid/100.iso", "size": 10}},
			},
			{
				"tag_name": "build-13", "name": "no asset", "published_at": "2026-12-22T10:00:00Z",
				"assets": []map[string]any{{"name": "notes.txt", "browser_download_url": "http://example.invalid/notes.txt", "size": 10}},
			},
		}
		_ = json.NewEncoder(w).Encode(releases)
	}))
	defer srv.Close()
	old := GitHubAPI
	GitHubAPI = srv.URL
	defer func() { GitHubAPI = old }()

	rel, err := Check(context.Background(), srv.Client(), "a043-source/OS")
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if gotPath != "/repos/a043-source/OS/releases" {
		t.Errorf("request path = %q", gotPath)
	}
	if rel.Tag != "build-12" || rel.ISO.URL != "http://example.invalid/12.iso" || rel.ISO.Size != 1234 {
		t.Errorf("release = %+v", rel)
	}
	if rel.Checksum == nil || rel.Checksum.URL != "http://example.invalid/12.sha256" {
		t.Errorf("checksum asset = %+v", rel.Checksum)
	}
	if rel.Digest != strings.Repeat("cd", 32) {
		t.Errorf("digest = %q", rel.Digest)
	}
	if _, err := Check(context.Background(), srv.Client(), "bad repo"); err == nil {
		t.Error("invalid repository accepted")
	}
}

func TestCheckWithoutISOFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"tag_name":"build-1","assets":[]}]`))
	}))
	defer srv.Close()
	old := GitHubAPI
	GitHubAPI = srv.URL
	defer func() { GitHubAPI = old }()
	if _, err := Check(context.Background(), srv.Client(), "a043-source/OS"); err == nil || !strings.Contains(err.Error(), "oldpc2cloud.iso") {
		t.Errorf("error = %v, want missing ISO error", err)
	}
}
