package updater

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDownloadReleaseVerifiesChecksumAndReusesFile(t *testing.T) {
	iso := bytes.Repeat([]byte("0123456789abcdef"), 64*1024) // 1 MiB
	sum := sha256.Sum256(iso)
	hexSum := hex.EncodeToString(sum[:])
	var isoHits, sumHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oldpc2cloud.iso":
			isoHits.Add(1)
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(iso)))
			_, _ = w.Write(iso)
		case "/oldpc2cloud.iso.sha256":
			sumHits.Add(1)
			fmt.Fprintf(w, "%s  oldpc2cloud.iso\n", hexSum)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rel := &Release{
		Tag:    "build-13",
		ISO:    Asset{Name: "oldpc2cloud.iso", URL: srv.URL + "/oldpc2cloud.iso", Size: int64(len(iso))},
		Digest: hexSum,
	}
	dir := t.TempDir()
	// Older downloads and unrelated files from earlier runs.
	for _, name := range []string{"oldpc2cloud-build-11.iso", "oldpc2cloud-build-12.iso", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	prog := &Progress{}
	dl, err := DownloadRelease(context.Background(), srv.Client(), rel, dir, prog)
	if err != nil {
		t.Fatalf("DownloadRelease: %v", err)
	}
	if dl.SHA256 != hexSum || dl.Size != int64(len(iso)) || dl.Tag != "build-13" {
		t.Errorf("downloaded = %+v", dl)
	}
	if dl.Path != filepath.Join(dir, "oldpc2cloud-build-13.iso") {
		t.Errorf("path = %q", dl.Path)
	}
	data, err := os.ReadFile(dl.Path)
	if err != nil || !bytes.Equal(data, iso) {
		t.Errorf("downloaded file differs (err=%v)", err)
	}
	_, done, total := prog.Snapshot()
	if done != int64(len(iso)) || total != int64(len(iso)) {
		t.Errorf("progress done=%d total=%d", done, total)
	}
	// Older ISO images were removed; unrelated files stay.
	for _, gone := range []string{"oldpc2cloud-build-11.iso", "oldpc2cloud-build-12.iso"} {
		if _, err := os.Stat(filepath.Join(dir, gone)); !os.IsNotExist(err) {
			t.Errorf("old ISO %s was not removed (err=%v)", gone, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "notes.txt")); err != nil {
		t.Errorf("unrelated file was removed: %v", err)
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, "*.part")); len(matches) != 0 {
		t.Errorf("partial files left behind: %v", matches)
	}
	// Second run reuses the verified file without downloading the ISO again.
	if err := os.WriteFile(filepath.Join(dir, "oldpc2cloud-build-12.iso"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	dl2, err := DownloadRelease(context.Background(), srv.Client(), rel, dir, nil)
	if err != nil || dl2.Path != dl.Path {
		t.Fatalf("reuse failed: %+v, %v", dl2, err)
	}
	if isoHits.Load() != 1 {
		t.Errorf("ISO was downloaded %d times, want 1", isoHits.Load())
	}
	if _, err := os.Stat(filepath.Join(dir, "oldpc2cloud-build-12.iso")); !os.IsNotExist(err) {
		t.Errorf("old ISO was not removed on reuse (err=%v)", err)
	}
	// A corrupt existing file is replaced by a fresh download.
	if err := os.WriteFile(dl.Path, []byte("corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	dl3, err := DownloadRelease(context.Background(), srv.Client(), rel, dir, nil)
	if err != nil || dl3.SHA256 != hexSum {
		t.Fatalf("redownload failed: %+v, %v", dl3, err)
	}
	if isoHits.Load() != 2 {
		t.Errorf("ISO hits = %d, want 2", isoHits.Load())
	}
}

func TestDownloadReleaseRejectsBadChecksum(t *testing.T) {
	iso := []byte("fake iso content")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".sha256") {
			fmt.Fprintf(w, "%s  oldpc2cloud.iso\n", strings.Repeat("00", 32))
			return
		}
		_, _ = w.Write(iso)
	}))
	defer srv.Close()
	rel := &Release{
		Tag:      "build-14",
		ISO:      Asset{Name: "oldpc2cloud.iso", URL: srv.URL + "/oldpc2cloud.iso", Size: int64(len(iso))},
		Checksum: &Asset{Name: "oldpc2cloud.iso.sha256", URL: srv.URL + "/oldpc2cloud.iso.sha256"},
	}
	dir := t.TempDir()
	if _, err := DownloadRelease(context.Background(), srv.Client(), rel, dir, nil); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("error = %v, want checksum mismatch", err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		t.Errorf("leftover file after failed download: %s", e.Name())
	}
}

func TestDownloadReleaseRequiresChecksumAndFullSize(t *testing.T) {
	iso := []byte("0123456789")
	noSum := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(iso)
	}))
	defer noSum.Close()
	rel := &Release{Tag: "build-15", ISO: Asset{Name: "oldpc2cloud.iso", URL: noSum.URL + "/oldpc2cloud.iso", Size: int64(len(iso))}}
	if _, err := DownloadRelease(context.Background(), noSum.Client(), rel, t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "no SHA-256 checksum") {
		t.Errorf("error = %v, want missing checksum error", err)
	}

	sum := sha256.Sum256(iso)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".sha256") {
			fmt.Fprintf(w, "%s  oldpc2cloud.iso\n", hex.EncodeToString(sum[:]))
			return
		}
		_, _ = w.Write(iso[:4]) // shorter than announced
	}))
	defer srv.Close()
	rel = &Release{
		Tag:      "build-16",
		ISO:      Asset{Name: "oldpc2cloud.iso", URL: srv.URL + "/oldpc2cloud.iso", Size: int64(len(iso))},
		Checksum: &Asset{Name: "oldpc2cloud.iso.sha256", URL: srv.URL + "/oldpc2cloud.iso.sha256"},
	}
	if _, err := DownloadRelease(context.Background(), srv.Client(), rel, t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "bytes") {
		t.Errorf("error = %v, want size error", err)
	}
}
