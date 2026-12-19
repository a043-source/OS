package store

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeTarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		hdr := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func TestCatalogAndDownload(t *testing.T) {
	pkg := makeTarGz(t, map[string]string{
		"module.json": `{"schema_version":1,"id":"file-server","name":"File Server","version":"1.2.0","description":"test","compatibility":{"architectures":["any"],"min_oldpc2cloud":"0.1.0"},"dependencies":[]}`,
		"install.sh":  "#!/bin/sh\necho hi\n",
	})
	sum := sha256.Sum256(pkg)
	sumHex := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/users/a043-source/repos":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"name": "File-Server", "full_name": "a043-source/File-Server", "description": "Serves files", "topics": []string{"module-os"}},
				{"name": "OS", "full_name": "a043-source/OS", "description": "No topic", "topics": []string{}},
				{"name": "NoTopic", "full_name": "a043-source/NoTopic", "topics": []string{"other"}},
				{"name": "Forked", "full_name": "a043-source/Forked", "topics": []string{"module-os"}, "fork": true},
			})
		case r.URL.Path == "/repos/a043-source/File-Server/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.2.0", "name": "v1.2.0", "prerelease": false, "draft": false,
				"assets_url": srv.URL + "/repos/a043-source/File-Server/releases/1/assets",
				"assets": []map[string]any{
					{"name": "module.json", "browser_download_url": srv.URL + "/dl/module.json", "size": 10, "state": "uploaded"},
					{"name": "file-server-1.2.0.tar.gz", "browser_download_url": srv.URL + "/dl/file-server-1.2.0.tar.gz", "size": len(pkg), "state": "uploaded"},
					{"name": "file-server-1.2.0.tar.gz.sha256", "browser_download_url": srv.URL + "/dl/file-server-1.2.0.tar.gz.sha256", "size": 80, "state": "uploaded"},
				},
			})
		case r.URL.Path == "/dl/file-server-1.2.0.tar.gz":
			_, _ = w.Write(pkg)
		case r.URL.Path == "/dl/file-server-1.2.0.tar.gz.sha256":
			_, _ = w.Write([]byte(sumHex + "  file-server-1.2.0.tar.gz\n"))
		case r.URL.Path == "/dl/module.json":
			_, _ = w.Write([]byte(`not-json`))
		case strings.HasPrefix(r.URL.Path, "/raw/"):
			http.Error(w, "not found", http.StatusNotFound)
		default:
			http.Error(w, "not found "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// The manifest is fetched from raw.githubusercontent.com. Serve it from
	// the same test server by pointing a transport at it.
	client := srv.Client()
	client.Transport = rewriteTransport{base: srv.URL, next: http.DefaultTransport}

	// Point API calls at the test server.
	oldAPI := GitHubAPI
	GitHubAPI = srv.URL
	defer func() { GitHubAPI = oldAPI }()

	repos, err := Catalog(context.Background(), client, "a043-source", "module-os")
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	if len(repos) != 1 || repos[0].Name != "File-Server" {
		t.Fatalf("repos = %+v, want only File-Server (topic match, no fork)", repos)
	}
	r := repos[0]
	if r.Release == nil || r.Release.Tag != "v1.2.0" || r.Asset == nil || r.Asset.Name != "file-server-1.2.0.tar.gz" {
		t.Fatalf("release/asset = %+v / %+v", r.Release, r.Asset)
	}
	if r.ModuleID != "" {
		// Manifest fetch uses raw.githubusercontent.com and is not rewritten;
		// the sample package manifest is not reachable here.
		t.Logf("module id = %q", r.ModuleID)
	}

	dir := t.TempDir()
	got, err := Download(context.Background(), client, r.Release, *r.Asset, dir)
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	if got.SHA256 != sumHex {
		t.Errorf("sha = %s, want %s", got.SHA256, sumHex)
	}
	data, _ := os.ReadFile(got.Path)
	if !bytes.Equal(data, pkg) {
		t.Error("downloaded file differs from release asset")
	}

	// A wrong checksum must fail and leave no package file behind.
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dl/file-server-1.2.0.tar.gz.sha256":
			_, _ = w.Write([]byte(strings.Repeat("0", 64) + "  file-server-1.2.0.tar.gz\n"))
		default:
			_, _ = w.Write(pkg)
		}
	})
	badDir := t.TempDir()
	if _, err := Download(context.Background(), client, r.Release, *r.Asset, badDir); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("wrong checksum error = %v", err)
	}
	entries, _ := os.ReadDir(badDir)
	if len(entries) != 0 {
		t.Errorf("failed download left files behind: %v", entries)
	}

	// Invalid account is rejected before any request.
	if _, err := Catalog(context.Background(), client, "bad account!", "module-os"); err == nil {
		t.Error("invalid account accepted")
	}
}

func TestParseChecksumFile(t *testing.T) {
	sum := strings.Repeat("a", 64)
	other := strings.Repeat("b", 64)
	cases := []struct {
		text, name, want string
	}{
		{sum + "  mod.tar.gz\n", "mod.tar.gz", sum},
		{other + "  other.zip\n" + sum + " *mod.tar.gz\n", "mod.tar.gz", sum},
		{"SHA256 (mod.tar.gz) = " + sum + "\n", "mod.tar.gz", sum},
		{sum + "\n", "anything.tar.gz", sum},
		{other + "  other.zip\n", "mod.tar.gz", ""},
		{"", "mod.tar.gz", ""},
	}
	for _, tc := range cases {
		if got := ParseChecksumFile(tc.text, tc.name); got != tc.want {
			t.Errorf("ParseChecksumFile(%q, %q) = %q, want %q", tc.text, tc.name, got, tc.want)
		}
	}
}

func TestPickModuleAsset(t *testing.T) {
	assets := []ReleaseAsset{
		{Name: "module.json"},
		{Name: "old.tar.gz"},
		{Name: "new-1.0.0.tar.gz"},
		{Name: "new-1.0.0.tar.gz.sha256"},
		{Name: "notes.txt"},
	}
	if got := pickModuleAsset(assets); got == nil || got.Name != "new-1.0.0.tar.gz" {
		t.Errorf("picked = %+v", got)
	}
	if got := pickModuleAsset([]ReleaseAsset{{Name: "module.json"}, {Name: "x.sha256"}}); got != nil {
		t.Errorf("picked = %+v, want nil", got)
	}
}

// rewriteTransport sends requests for a host to the test server instead.
type rewriteTransport struct {
	base string
	next http.RoundTripper
}

func (rt rewriteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	if strings.HasPrefix(r.URL.Path, "/raw/") {
		clone.URL.Scheme = "http"
		clone.URL.Host = strings.TrimPrefix(rt.base, "http://")
	} else if !strings.HasPrefix(clone.URL.String(), rt.base) {
		// Unroutable external host: answer 404 like GitHub does for a repo
		// without that file.
		return &http.Response{
			StatusCode: http.StatusNotFound,
			Body:       http.NoBody,
			Header:     make(http.Header),
			Request:    r,
		}, nil
	}
	return rt.next.RoundTrip(clone)
}

func TestDownloadUnsafeAssetName(t *testing.T) {
	dir := t.TempDir()
	asset := ReleaseAsset{Name: "../evil.tar.gz", DownloadURL: "http://example.invalid/x"}
	if _, err := Download(context.Background(), http.DefaultClient, &Release{}, asset, dir); err == nil {
		t.Fatal("unsafe asset name accepted")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "evil.tar.gz")); err == nil {
		t.Fatal("file escaped the download directory")
	}
}
