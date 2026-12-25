// Package localfiles finds and browses local files for the App Store: plugged
// in USB drives, the import folder on the server and ISO images inside them.
// USB partitions are mounted read-only below the state directory so the local
// file browser never changes the stick.
package localfiles

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/sysrun"
)

const (
	// MinISOBytes and MaxISOBytes bound the size of an installable ISO image.
	MinISOBytes = 64 << 10
	MaxISOBytes = 64 << 30

	// isoSignatureOffset is the byte offset of the primary volume descriptor
	// in an ISO 9660 or UDF image (sector 16, one byte inside the sector).
	isoSignatureOffset = 32769

	// Search limits keep a search over a large stick fast and bounded.
	DefaultMaxSearchResults = 200
	DefaultMaxSearchVisited = 30000
	DefaultMaxSearchDepth   = 10
)

// Entry is one item in a directory listing.
type Entry struct {
	Name    string
	Path    string
	IsDir   bool
	IsISO   bool
	Size    int64
	ModTime time.Time
}

// Place is a location the local file browser can open: the import folder on
// the server or a mounted USB partition.
type Place struct {
	Name   string
	Path   string
	Device string
	Source string // "local" or "usb"
	Label  string
	FSType string
}

// ISORecord describes a validated ISO image.
type ISORecord struct {
	Path string
	Name string
	Size int64
}

// Finding is one ISO image found by a search.
type Finding struct {
	Path string
	Name string
	Size int64
}

// SearchOptions tunes Search. The zero value uses the default limits.
type SearchOptions struct {
	// Skip lists absolute paths that are never searched (for example the
	// installed module images folder).
	Skip       []string
	MaxResults int
	MaxVisited int
	MaxDepth   int
}

var supportedUSBFS = map[string]bool{
	"vfat": true, "fat": true, "fat32": true, "msdos": true,
	"exfat": true, "ntfs": true, "ntfs3": true,
	"ext2": true, "ext3": true, "ext4": true, "btrfs": true, "xfs": true,
}

// ImportDir is the always available local folder for ISO images. Users can
// copy files there or use a USB stick.
func ImportDir(p paths.Paths) string {
	return filepath.Join(p.StateDir(), "import")
}

type lsblkOutput struct {
	Blockdevices []lsblkDevice `json:"blockdevices"`
}

type lsblkDevice struct {
	Name        string        `json:"name"`
	Path        string        `json:"path"`
	Size        uint64        `json:"size"`
	RM          bool          `json:"rm"`
	Tran        string        `json:"tran"`
	Type        string        `json:"type"`
	Label       string        `json:"label"`
	FSType      string        `json:"fstype"`
	Mountpoints []string      `json:"mountpoints"`
	Children    []lsblkDevice `json:"children"`
}

// ScanPlaces returns the local import folder and all readable USB drives.
// Removable partitions that are not mounted yet are mounted read-only below
// <state>/usb/<name>. Problems with single drives are joined into the returned
// error; the import folder and every healthy drive are always returned.
func ScanPlaces(ctx context.Context, runner sysrun.Runner, p paths.Paths) ([]Place, error) {
	if runner == nil {
		runner = sysrun.ExecRunner{}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	importDir := ImportDir(p)
	_ = os.MkdirAll(importDir, 0o755)
	places := []Place{{Name: "Local files", Path: importDir, Source: "local"}}

	out, err := sysrun.RunRawOutput(ctx, runner, "lsblk", "-J", "-b", "-o", "NAME,PATH,SIZE,RM,TRAN,TYPE,LABEL,FSTYPE,MOUNTPOINTS")
	if err != nil {
		return places, fmt.Errorf("find USB drives: %w", err)
	}
	var parsed lsblkOutput
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		return places, fmt.Errorf("read USB drives: %w", err)
	}

	var errs []error
	usbRoot := filepath.Join(p.StateDir(), "usb")
	activeMounts := map[string]bool{}
	for _, disk := range parsed.Blockdevices {
		if !(disk.RM || strings.EqualFold(strings.TrimSpace(disk.Tran), "usb")) || disk.Type != "disk" {
			continue
		}
		parts := disk.Children
		if len(parts) == 0 && strings.TrimSpace(disk.FSType) != "" {
			parts = []lsblkDevice{disk}
		}
		for _, part := range parts {
			if part.Type != "part" && part.Type != "disk" {
				continue
			}
			fstype := strings.ToLower(strings.TrimSpace(part.FSType))
			if !supportedUSBFS[fstype] {
				continue
			}
			dev := strings.TrimSpace(part.Path)
			if dev == "" {
				dev = "/dev/" + strings.TrimSpace(part.Name)
			}
			label := strings.TrimSpace(part.Label)
			name := "USB drive"
			if label != "" {
				name = "USB: " + label
			} else if part.Name != "" {
				name = "USB drive (" + part.Name + ")"
			}
			place := Place{Name: name, Device: dev, Source: "usb", Label: label, FSType: fstype}

			mounted := ""
			for _, mp := range part.Mountpoints {
				mp = strings.TrimSpace(mp)
				if mp != "" && mp != "[SWAP]" {
					mounted = mp
					break
				}
			}
			if mounted != "" {
				if info, statErr := os.Stat(mounted); statErr == nil && info.IsDir() {
					// A mount point below our own usb folder belongs to a previous
					// scan and must stay mounted while the drive is still plugged in.
					if withinDir(usbRoot, mounted) {
						activeMounts[filepath.Clean(mounted)] = true
					}
					place.Path = mounted
					places = append(places, place)
					continue
				}
			}

			mountDir := filepath.Join(p.StateDir(), "usb", sanitizeName(part.Name))
			if err := os.MkdirAll(mountDir, 0o755); err != nil {
				errs = append(errs, fmt.Errorf("%s: create mount point: %w", dev, err))
				continue
			}
			if !mountedAt(mountDir) {
				if _, err := runner.Run(ctx, "mount", "-o", "ro,nosuid,nodev,noexec", dev, mountDir); err != nil {
					errs = append(errs, fmt.Errorf("%s: %w", dev, err))
					continue
				}
			}
			activeMounts[filepath.Clean(mountDir)] = true
			place.Path = mountDir
			places = append(places, place)
		}
	}
	cleanupStaleMounts(ctx, runner, usbRoot, activeMounts)
	return places, errors.Join(errs...)
}

// withinDir reports whether path is base or lies below base.
func withinDir(base, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(base), filepath.Clean(path))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}

// cleanupStaleMounts unmounts and removes the read-only mount folders of USB
// drives that were unplugged since the last scan.
func cleanupStaleMounts(ctx context.Context, runner sysrun.Runner, usbRoot string, active map[string]bool) {
	entries, err := os.ReadDir(usbRoot)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(usbRoot, e.Name())
		if active[filepath.Clean(dir)] {
			continue
		}
		if mountedAt(dir) {
			_, _ = runner.Run(ctx, "umount", "-l", dir)
		}
		_ = os.Remove(dir)
	}
}

// IsISO reports whether a file name looks like an ISO image.
func IsISO(name string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(name)), ".iso")
}

// ListDir lists the visible folders and regular files of dir. Hidden entries
// and symbolic links are skipped. Folders come first, then files sorted by
// name (case-insensitive).
func ListDir(dir string) ([]Entry, error) {
	items, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, 0, len(items))
	for _, item := range items {
		name := item.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		info, err := item.Info()
		if err != nil {
			continue
		}
		mode := info.Mode()
		if mode&os.ModeSymlink != 0 {
			continue
		}
		full := filepath.Join(dir, name)
		switch {
		case info.IsDir():
			entries = append(entries, Entry{Name: name, Path: full, IsDir: true, ModTime: info.ModTime()})
		case mode.IsRegular():
			entries = append(entries, Entry{Name: name, Path: full, IsISO: IsISO(name), Size: info.Size(), ModTime: info.ModTime()})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return entries, nil
}

// ValidateISO checks that path is a regular file with an ISO 9660 or UDF
// signature and an acceptable size.
func ValidateISO(path string) (ISORecord, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return ISORecord{}, fmt.Errorf("open ISO image: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return ISORecord{}, errors.New("this is not a regular file")
	}
	if info.Size() < MinISOBytes {
		return ISORecord{}, fmt.Errorf("the file is too small to be an ISO image (%s)", humanSize(info.Size()))
	}
	if info.Size() > MaxISOBytes {
		return ISORecord{}, fmt.Errorf("the ISO image is too large (%s)", humanSize(info.Size()))
	}
	f, err := os.Open(path)
	if err != nil {
		return ISORecord{}, fmt.Errorf("open ISO image: %w", err)
	}
	defer f.Close()
	var sig [5]byte
	if _, err := f.ReadAt(sig[:], isoSignatureOffset); err != nil {
		return ISORecord{}, errors.New("the file has no ISO 9660 or UDF signature")
	}
	switch string(sig[:]) {
	case "CD001", "BEA01", "NSR02", "NSR03":
	default:
		return ISORecord{}, errors.New("the file has no ISO 9660 or UDF signature")
	}
	return ISORecord{Path: path, Name: filepath.Base(path), Size: info.Size()}, nil
}

// Search walks the given roots and returns ISO images whose name contains
// query (case-insensitive). An empty query matches every ISO image. Hidden
// folders, symbolic links and the configured Skip paths are ignored.
func Search(ctx context.Context, roots []string, query string, opt SearchOptions) ([]Finding, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if opt.MaxResults <= 0 {
		opt.MaxResults = DefaultMaxSearchResults
	}
	if opt.MaxVisited <= 0 {
		opt.MaxVisited = DefaultMaxSearchVisited
	}
	if opt.MaxDepth <= 0 {
		opt.MaxDepth = DefaultMaxSearchDepth
	}
	q := strings.ToLower(strings.TrimSpace(query))
	skip := make([]string, 0, len(opt.Skip))
	for _, s := range opt.Skip {
		if strings.TrimSpace(s) != "" {
			skip = append(skip, filepath.Clean(s))
		}
	}
	isSkipped := func(path string) bool {
		for _, s := range skip {
			if path == s || strings.HasPrefix(path, s+string(os.PathSeparator)) {
				return true
			}
		}
		return false
	}

	var results []Finding
	seen := map[string]bool{}
	visited := 0
	truncated := false
	var firstErr error

	for _, root := range roots {
		root = filepath.Clean(strings.TrimSpace(root))
		if root == "" || root == "." {
			continue
		}
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
			if cerr := ctx.Err(); cerr != nil {
				return cerr
			}
			if walkErr != nil {
				if path == root {
					return walkErr
				}
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if path != root && isSkipped(path) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				if path == root {
					return nil
				}
				if strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				if rel, rerr := filepath.Rel(root, path); rerr == nil {
					if strings.Count(filepath.ToSlash(rel), "/")+1 > opt.MaxDepth {
						return filepath.SkipDir
					}
				}
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 || !d.Type().IsRegular() {
				return nil
			}
			visited++
			if visited > opt.MaxVisited {
				truncated = true
				return fs.SkipAll
			}
			name := d.Name()
			if strings.HasPrefix(name, ".") || !IsISO(name) {
				return nil
			}
			if q != "" && !strings.Contains(strings.ToLower(name), q) {
				return nil
			}
			if seen[path] {
				return nil
			}
			seen[path] = true
			size := int64(0)
			if info, ierr := d.Info(); ierr == nil {
				size = info.Size()
			}
			results = append(results, Finding{Path: path, Name: name, Size: size})
			if len(results) >= opt.MaxResults {
				truncated = true
				return fs.SkipAll
			}
			return nil
		})
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return results, truncated, err
			}
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	sort.Slice(results, func(i, j int) bool {
		return strings.ToLower(results[i].Path) < strings.ToLower(results[j].Path)
	})
	if len(results) == 0 && firstErr != nil {
		return results, truncated, firstErr
	}
	return results, truncated, nil
}

func sanitizeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
		if b.Len() >= 40 {
			break
		}
	}
	if b.Len() == 0 {
		return "usb"
	}
	return b.String()
}

func humanSize(n int64) string {
	if n < 0 {
		n = 0
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit && exp < 4; v /= unit {
		div *= unit
		exp++
	}
	units := []string{"KiB", "MiB", "GiB", "TiB", "PiB"}
	value := float64(n) / float64(div)
	if value >= 100 {
		return fmt.Sprintf("%.0f %s", value, units[exp])
	}
	return fmt.Sprintf("%.1f %s", value, units[exp])
}
