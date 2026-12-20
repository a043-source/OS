package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// MaxISOBytes limits the downloaded image size. The ISO is about 1 GiB.
const MaxISOBytes int64 = 4 << 30

// Downloaded describes a complete, checksum-verified ISO image on disk.
type Downloaded struct {
	Path   string
	SHA256 string
	Size   int64
	Tag    string
}

// ISOPath returns the file name used for the ISO of tag inside dir.
func ISOPath(dir, tag string) string {
	return filepath.Join(dir, "oldpc2cloud-"+sanitizeTag(tag)+".iso")
}

func sanitizeTag(tag string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(tag) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), ".")
	if out == "" {
		out = "latest"
	}
	return out
}

// DownloadRelease downloads the ISO of rel into dir, checks its size and
// SHA-256 checksum and returns the verified file. An already downloaded and
// verified file of the same release is reused. The download is written to a
// temporary file first, so a partial file can never be installed.
func DownloadRelease(ctx context.Context, client *http.Client, rel *Release, dir string, progress *Progress) (*Downloaded, error) {
	if rel == nil || rel.ISO.URL == "" {
		return nil, errors.New("the release has no ISO asset")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	client = defaultClient(client)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create download directory: %w", err)
	}
	progress.SetPhase(PhaseVerify)
	want, err := FetchChecksum(ctx, client, rel)
	if err != nil {
		return nil, err
	}
	final := ISOPath(dir, rel.Tag)

	// Reuse a previous download of the same release when it is complete and
	// still matches the published checksum.
	if fi, err := os.Stat(final); err == nil && fi.Mode().IsRegular() && (rel.ISO.Size <= 0 || fi.Size() == rel.ISO.Size) {
		progress.Set(0, fi.Size())
		sum, err := hashFile(ctx, final, progress)
		if err == nil && sum == want {
			removeOtherISOs(dir, final)
			return &Downloaded{Path: final, SHA256: sum, Size: fi.Size(), Tag: rel.Tag}, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		_ = os.Remove(final)
	}
	removeStaleParts(dir)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rel.ISO.URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "OldPC2Cloud/updater")
	progress.SetPhase(PhaseDownload)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", rel.ISO.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: server answered HTTP %d", rel.ISO.Name, resp.StatusCode)
	}
	total := resp.ContentLength
	if total <= 0 {
		total = rel.ISO.Size
	}
	if total > MaxISOBytes {
		return nil, fmt.Errorf("%s is larger than %d MiB", rel.ISO.Name, MaxISOBytes/(1024*1024))
	}
	progress.Set(0, total)

	tmp, err := os.CreateTemp(dir, ".oldpc2cloud-iso-*.part")
	if err != nil {
		return nil, fmt.Errorf("create temporary download file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	h := sha256.New()
	cw := &countingWriter{w: io.MultiWriter(tmp, h), progress: progress}
	n, err := io.Copy(cw, io.LimitReader(resp.Body, MaxISOBytes+1))
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("download %s: %w", rel.ISO.Name, err)
	}
	if n > MaxISOBytes {
		cleanup()
		return nil, fmt.Errorf("%s is larger than %d MiB", rel.ISO.Name, MaxISOBytes/(1024*1024))
	}
	if rel.ISO.Size > 0 && n != rel.ISO.Size {
		cleanup()
		return nil, fmt.Errorf("%s has %d bytes, the release lists %d bytes", rel.ISO.Name, n, rel.ISO.Size)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return nil, fmt.Errorf("sync download: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return nil, fmt.Errorf("close download: %w", err)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != want {
		_ = os.Remove(tmpName)
		return nil, fmt.Errorf("checksum mismatch for %s: the download is damaged or has been replaced", rel.ISO.Name)
	}
	_ = os.Chmod(tmpName, 0o644)
	if err := os.Rename(tmpName, final); err != nil {
		_ = os.Remove(tmpName)
		return nil, fmt.Errorf("store downloaded ISO: %w", err)
	}
	syncDir(dir)
	removeOtherISOs(dir, final)
	return &Downloaded{Path: final, SHA256: got, Size: n, Tag: rel.Tag}, nil
}

// removeOtherISOs deletes older downloaded ISO images in dir and keeps only
// keep. Old images are about 1 GiB each and are no longer needed after a
// newer release has been verified.
func removeOtherISOs(dir, keep string) {
	matches, _ := filepath.Glob(filepath.Join(dir, "oldpc2cloud-*.iso"))
	keep = filepath.Clean(keep)
	for _, m := range matches {
		if filepath.Clean(m) == keep {
			continue
		}
		_ = os.Remove(m)
	}
}

// removeStaleParts deletes leftover partial downloads of an interrupted run.
func removeStaleParts(dir string) {
	matches, _ := filepath.Glob(filepath.Join(dir, ".oldpc2cloud-iso-*.part"))
	for _, m := range matches {
		_ = os.Remove(m)
	}
}

type countingWriter struct {
	w        io.Writer
	progress *Progress
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	if n > 0 {
		c.progress.Add(int64(n))
	}
	return n, err
}

// hashFile computes the SHA-256 of a file and reports progress.
func hashFile(ctx context.Context, path string, progress *Progress) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 1<<20)
	var done int64
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, rerr := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
			done += int64(n)
			if progress != nil {
				progress.Add(int64(n))
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", rerr
		}
	}
	_ = done
	return hex.EncodeToString(h.Sum(nil)), nil
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
