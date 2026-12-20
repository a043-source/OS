package updater

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	isoBlockSize     = 2048
	isoPVDLBA        = 16
	isoRootRecOffset = 156
)

// ISOFile locates one file inside an ISO image.
type ISOFile struct {
	// Name is the normalized file name inside /live (for example "vmlinuz").
	Name string
	// Offset is the byte offset of the file data in the image.
	Offset int64
	Size   int64
}

// ISOContents describes the live-boot files found in an OldPC2Cloud ISO.
type ISOContents struct {
	VolumeID string
	Kernel   ISOFile
	Initrd   ISOFile
	SquashFS ISOFile
}

type isoEntry struct {
	name  string
	lba   uint32
	size  uint32
	isDir bool
	multi bool
}

// InspectISO reads the ISO9660 directory structure of path and locates the
// live-boot files /live/vmlinuz, /live/initrd.img and
// /live/filesystem.squashfs. Only the primary volume descriptor is used; the
// names are matched the way live-build writes them (plain ISO9660 level 1).
func InspectISO(path string) (*ISOContents, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open ISO image: %w", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("inspect ISO image: %w", err)
	}
	if fi.Size() < 17*isoBlockSize {
		return nil, errors.New("the file is too small to be an ISO image")
	}
	return inspectISOFile(f, fi.Size())
}

func inspectISOFile(f *os.File, fileSize int64) (*ISOContents, error) {
	pvd := make([]byte, isoBlockSize)
	if _, err := f.ReadAt(pvd, isoPVDLBA*isoBlockSize); err != nil {
		return nil, errors.New("not an ISO9660 image: the primary volume descriptor is missing")
	}
	if pvd[0] != 1 || string(pvd[1:6]) != "CD001" {
		return nil, errors.New("not an ISO9660 image: invalid primary volume descriptor")
	}
	blockSize := int64(binary.LittleEndian.Uint16(pvd[128:130]))
	if blockSize < 512 || blockSize > 65536 || blockSize%512 != 0 {
		return nil, fmt.Errorf("unsupported ISO logical block size %d", blockSize)
	}
	root := pvd[isoRootRecOffset : isoRootRecOffset+34]
	if root[0] < 34 {
		return nil, errors.New("invalid ISO root directory record")
	}
	rootLBA := binary.LittleEndian.Uint32(root[2:6])
	rootSize := binary.LittleEndian.Uint32(root[10:14])

	top, err := readISODir(f, int64(rootLBA)*blockSize, int64(rootSize), fileSize)
	if err != nil {
		return nil, err
	}
	var live *isoEntry
	for i := range top {
		if top[i].isDir && top[i].name == "live" {
			live = &top[i]
			break
		}
	}
	if live == nil {
		return nil, errors.New("the ISO image has no /live directory")
	}
	files, err := readISODir(f, int64(live.lba)*blockSize, int64(live.size), fileSize)
	if err != nil {
		return nil, err
	}

	kernel := chooseISOEntry(files, "vmlinuz", func(name string) bool {
		return strings.HasPrefix(name, "vmlinuz-") || strings.HasPrefix(name, "vmlinuz_") || strings.HasPrefix(name, "vmlinuz.")
	})
	initrd := chooseISOEntry(files, "initrd.img", func(name string) bool {
		return strings.HasPrefix(name, "initrd.img-") || strings.HasPrefix(name, "initrd.img_") || strings.HasPrefix(name, "initrd.img.")
	})
	squash := chooseISOEntry(files, "filesystem.squashfs", func(name string) bool {
		return strings.HasSuffix(name, ".squashfs")
	})
	var missing []string
	if kernel == nil {
		missing = append(missing, "kernel (vmlinuz)")
	}
	if initrd == nil {
		missing = append(missing, "initrd.img")
	}
	if squash == nil {
		missing = append(missing, "filesystem.squashfs")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("the ISO image is not an OldPC2Cloud live image: /live is missing %s", strings.Join(missing, ", "))
	}

	out := &ISOContents{VolumeID: strings.TrimSpace(string(pvd[40:72]))}
	assign := func(dst *ISOFile, e *isoEntry, what string) error {
		if e.multi {
			return fmt.Errorf("the %s in the ISO uses multi-extent files, which is not supported", what)
		}
		off := int64(e.lba) * blockSize
		size := int64(e.size)
		if size <= 0 {
			return fmt.Errorf("the %s in the ISO is empty", what)
		}
		if off < 0 || off+size > fileSize {
			return fmt.Errorf("the %s in the ISO points outside the image", what)
		}
		*dst = ISOFile{Name: e.name, Offset: off, Size: size}
		return nil
	}
	if err := assign(&out.Kernel, kernel, "kernel"); err != nil {
		return nil, err
	}
	if err := assign(&out.Initrd, initrd, "initrd"); err != nil {
		return nil, err
	}
	if err := assign(&out.SquashFS, squash, "filesystem.squashfs"); err != nil {
		return nil, err
	}
	if err := checkKernelFile(f, out.Kernel); err != nil {
		return nil, err
	}
	if err := checkSquashFSFile(f, out.SquashFS); err != nil {
		return nil, err
	}
	return out, nil
}

// chooseISOEntry returns the exact file when present, otherwise the first
// file accepted by accept.
func chooseISOEntry(files []isoEntry, exact string, accept func(string) bool) *isoEntry {
	for i := range files {
		if !files[i].isDir && files[i].name == exact {
			return &files[i]
		}
	}
	for i := range files {
		if !files[i].isDir && accept(files[i].name) {
			return &files[i]
		}
	}
	return nil
}

// readISODir parses the directory records stored at [offset, offset+size).
func readISODir(f *os.File, offset, size, fileSize int64) ([]isoEntry, error) {
	if offset < 0 || size <= 0 || offset+size > fileSize || size > 16<<20 {
		return nil, errors.New("invalid ISO directory entry")
	}
	data := make([]byte, size)
	if _, err := f.ReadAt(data, offset); err != nil {
		return nil, fmt.Errorf("read ISO directory: %w", err)
	}
	var entries []isoEntry
	for pos := 0; pos < len(data); {
		recLen := int(data[pos])
		if recLen == 0 {
			// Directory records never cross a logical block boundary.
			pos = ((pos / isoBlockSize) + 1) * isoBlockSize
			continue
		}
		if recLen < 34 || pos+recLen > len(data) {
			return nil, errors.New("invalid ISO directory record")
		}
		rec := data[pos : pos+recLen]
		pos += recLen
		nameLen := int(rec[32])
		if nameLen == 0 || 33+nameLen > len(rec) {
			return nil, errors.New("invalid ISO file name record")
		}
		nameBytes := rec[33 : 33+nameLen]
		if nameLen == 1 && (nameBytes[0] == 0 || nameBytes[0] == 1) {
			continue // "." and ".."
		}
		name := normalizeISOName(string(nameBytes))
		if name == "" {
			continue
		}
		entries = append(entries, isoEntry{
			name:  name,
			lba:   binary.LittleEndian.Uint32(rec[2:6]),
			size:  binary.LittleEndian.Uint32(rec[10:14]),
			isDir: rec[25]&0x02 != 0,
			multi: rec[25]&0x80 != 0,
		})
	}
	return entries, nil
}

// normalizeISOName turns an ISO9660 identifier like "VMLINUZ.;1" or
// "VMLINUZ_7_3.4_DEB13_AMD64;1" into a lowercase name without version suffix.
func normalizeISOName(raw string) string {
	if i := strings.IndexByte(raw, ';'); i >= 0 {
		raw = raw[:i]
	}
	raw = strings.TrimRight(raw, ". ")
	raw = strings.TrimSpace(raw)
	return strings.ToLower(raw)
}

func checkKernelFile(f *os.File, k ISOFile) error {
	head := make([]byte, 2)
	if _, err := f.ReadAt(head, k.Offset); err != nil {
		return errors.New("cannot read the kernel from the ISO image")
	}
	if head[0] == 'M' && head[1] == 'Z' {
		return nil // EFI stub bzImage
	}
	magic := make([]byte, 4)
	if _, err := f.ReadAt(magic, k.Offset+0x202); err == nil && string(magic) == "HdrS" {
		return nil // classic bzImage
	}
	return errors.New("the kernel in the ISO image is not a bootable Linux kernel")
}

func checkSquashFSFile(f *os.File, s ISOFile) error {
	magic := make([]byte, 4)
	if _, err := f.ReadAt(magic, s.Offset); err != nil {
		return errors.New("cannot read filesystem.squashfs from the ISO image")
	}
	if string(magic) != "hsqs" {
		return errors.New("filesystem.squashfs in the ISO image is not a SquashFS filesystem")
	}
	return nil
}

// ExtractISO copies the kernel, initrd and SquashFS filesystem of the ISO into
// dir (as vmlinuz, initrd.img and filesystem.squashfs).
func ExtractISO(ctx context.Context, isoPath, dir string, progress *Progress) (*ISOContents, error) {
	contents, err := InspectISO(isoPath)
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create target directory: %w", err)
	}
	src, err := os.Open(isoPath)
	if err != nil {
		return nil, fmt.Errorf("open ISO image: %w", err)
	}
	defer src.Close()
	total := contents.Kernel.Size + contents.Initrd.Size + contents.SquashFS.Size
	progress.SetPhase(PhaseExtract)
	progress.Set(0, total)
	var done int64
	for _, item := range []struct {
		file ISOFile
		name string
	}{
		{contents.Kernel, "vmlinuz"},
		{contents.Initrd, "initrd.img"},
		{contents.SquashFS, "filesystem.squashfs"},
	} {
		if err := extractISORange(ctx, src, item.file.Offset, item.file.Size, filepath.Join(dir, item.name), total, &done, progress); err != nil {
			return nil, fmt.Errorf("extract %s: %w", item.name, err)
		}
	}
	syncDir(dir)
	return contents, nil
}

func extractISORange(ctx context.Context, src *os.File, offset, size int64, dst string, total int64, done *int64, progress *Progress) error {
	in := io.NewSectionReader(src, offset, size)
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	buf := make([]byte, 1<<20)
	remaining := size
	for remaining > 0 {
		if err := ctx.Err(); err != nil {
			_ = out.Close()
			_ = os.Remove(dst)
			return err
		}
		n := int64(len(buf))
		if n > remaining {
			n = remaining
		}
		if _, err := io.ReadFull(in, buf[:n]); err != nil {
			_ = out.Close()
			_ = os.Remove(dst)
			return err
		}
		if _, err := out.Write(buf[:n]); err != nil {
			_ = out.Close()
			_ = os.Remove(dst)
			return err
		}
		remaining -= n
		*done += n
		progress.Set(*done, total)
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
