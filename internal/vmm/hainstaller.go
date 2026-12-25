package vmm

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	isoSectorSize = 2048
	isoPVDOffset  = 16 * isoSectorSize
)

// PipeRunner runs a command with streamed standard input and output. Tests can
// replace it to avoid starting real programs.
type PipeRunner func(ctx context.Context, name string, args []string, stdin io.Reader, stdout, stderr io.Writer) error

func runPipe(ctx context.Context, name string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}

// ISOFile points to one file inside an ISO 9660 image.
type ISOFile struct {
	Name   string
	Offset int64
	Size   int64
}

// FindHAOSImage looks in the root folder of an ISO 9660 image for the
// compressed Home Assistant OS disk image (haos_*.img.xz) that the Home
// Assistant Installer ISO ships. It returns found=false for every other ISO
// and when the image cannot be read as ISO 9660.
func FindHAOSImage(isoPath string) (ISOFile, bool) {
	f, err := os.Open(isoPath)
	if err != nil {
		return ISOFile{}, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return ISOFile{}, false
	}
	fileSize := info.Size()
	if fileSize < isoPVDOffset+isoSectorSize {
		return ISOFile{}, false
	}
	pvd := make([]byte, isoSectorSize)
	if _, err := f.ReadAt(pvd, isoPVDOffset); err != nil {
		return ISOFile{}, false
	}
	// "CD001" is the ISO 9660 volume descriptor id. UDF images start with
	// "BEA01" and are not searched.
	if string(pvd[1:6]) != "CD001" {
		return ISOFile{}, false
	}
	if root, ok := readRootRecord(pvd); ok {
		if file, found := scanISORoot(f, root, fileSize, false); found {
			return file, true
		}
	}
	// Fallback: a Joliet supplementary volume descriptor carries the long file
	// names as UTF-16 when the image has no Rock Ridge entries.
	for lba := int64(17); lba < 17+16; lba++ {
		off := lba * isoSectorSize
		if off+isoSectorSize > fileSize {
			break
		}
		svd := make([]byte, isoSectorSize)
		if _, err := f.ReadAt(svd, off); err != nil {
			break
		}
		if string(svd[1:6]) != "CD001" {
			break
		}
		switch svd[0] {
		case 2:
			if svd[88] == '%' && svd[89] == '/' {
				if root, ok := readRootRecord(svd); ok {
					if file, found := scanISORoot(f, root, fileSize, true); found {
						return file, true
					}
				}
			}
		case 255:
			return ISOFile{}, false
		}
	}
	return ISOFile{}, false
}

type isoRoot struct {
	extent int64
	length int64
}

// readRootRecord returns the root folder from the volume descriptor.
func readRootRecord(vd []byte) (isoRoot, bool) {
	root := vd[156:190]
	if len(root) < 34 || root[0] < 34 || root[25]&0x02 == 0 {
		return isoRoot{}, false
	}
	extent := int64(binary.LittleEndian.Uint32(root[2:6]))
	length := int64(binary.LittleEndian.Uint32(root[10:14]))
	if extent <= 0 || length <= 0 {
		return isoRoot{}, false
	}
	return isoRoot{extent: extent, length: length}, true
}

// scanISORoot looks for haos_*.img.xz in the root folder of the image.
func scanISORoot(f *os.File, root isoRoot, fileSize int64, joliet bool) (ISOFile, bool) {
	if root.length > 4<<20 || root.extent*isoSectorSize+root.length > fileSize {
		return ISOFile{}, false
	}
	dir := make([]byte, root.length)
	if _, err := f.ReadAt(dir, root.extent*isoSectorSize); err != nil {
		return ISOFile{}, false
	}
	for pos := 0; pos+34 <= len(dir); {
		recLen := int(dir[pos])
		if recLen == 0 {
			// Records never cross a sector boundary; a zero length byte
			// means the rest of the sector is padding.
			next := (pos/isoSectorSize + 1) * isoSectorSize
			if next <= pos {
				break
			}
			pos = next
			continue
		}
		if recLen < 34 || pos+recLen > len(dir) {
			break
		}
		rec := dir[pos : pos+recLen]
		pos += recLen
		nameLen := int(rec[32])
		if 33+nameLen > len(rec) {
			continue
		}
		nameBytes := rec[33 : 33+nameLen]
		if nameLen == 1 && (nameBytes[0] == 0 || nameBytes[0] == 1) {
			continue // "." and ".." entries
		}
		if rec[25]&0x02 != 0 {
			continue // folders are not ISO files
		}
		if rec[25]&0x80 != 0 {
			continue // multi-extent files are not supported
		}
		var name string
		if joliet {
			name = normalizeISOName(utf16Name(nameBytes))
		} else {
			name = normalizeISOName(string(nameBytes))
			// Rock Ridge system use area with the real (long) file name.
			if sysStart := 33 + nameLen; sysStart < len(rec) {
				if nameLen%2 == 0 {
					sysStart++
				}
				if rr := rockRidgeName(rec[sysStart:]); rr != "" {
					name = rr
				}
			}
		}
		lower := strings.ToLower(name)
		if !strings.HasPrefix(lower, "haos_") || !strings.HasSuffix(lower, ".img.xz") {
			continue
		}
		fileExtent := int64(binary.LittleEndian.Uint32(rec[2:6]))
		fileLength := int64(binary.LittleEndian.Uint32(rec[10:14]))
		if fileExtent <= 0 || fileLength <= 0 || fileExtent*isoSectorSize+fileLength > fileSize {
			continue
		}
		return ISOFile{Name: name, Offset: fileExtent * isoSectorSize, Size: fileLength}, true
	}
	return ISOFile{}, false
}

// normalizeISOName turns an ISO 9660 identifier ("HAOS_X.IMG.XZ;1") into a
// plain lower-case name.
func normalizeISOName(name string) string {
	if idx := strings.IndexByte(name, ';'); idx >= 0 {
		name = name[:idx]
	}
	return strings.ToLower(strings.TrimRight(name, ". "))
}

// utf16Name decodes a big-endian UTF-16 Joliet file identifier.
func utf16Name(raw []byte) string {
	var b strings.Builder
	for i := 0; i+1 < len(raw); i += 2 {
		r := rune(binary.BigEndian.Uint16(raw[i : i+2]))
		if r == 0 {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

// rockRidgeName reads the Rock Ridge NM entries from a system use area. The
// continuation area (CE) is not followed; names that are too long for the
// directory record keep their ISO 9660 name.
func rockRidgeName(su []byte) string {
	var b strings.Builder
	names := 0
	for len(su) >= 4 {
		sig := string(su[0:2])
		length := int(su[2])
		if length < 4 || length > len(su) {
			break
		}
		data := su[4:length]
		switch sig {
		case "NM":
			if len(data) >= 1 {
				flags := data[0]
				if flags&0x02 != 0 {
					// "current" or "parent" entry.
					break
				}
				b.Write(data[1:])
				names++
				// Bit 0 means the name continues in another NM entry or a
				// continuation area; the collected part is still used.
			}
		case "ST":
			su = nil
			continue
		}
		su = su[length:]
	}
	if names == 0 {
		return ""
	}
	return b.String()
}

// XZUncompressedSize reads the uncompressed size of a single-stream .xz file
// from its index without decompressing it. It returns ok=false when the data
// is not a valid xz stream.
func XZUncompressedSize(path string, offset, size int64) (uint64, bool) {
	if size < 24 || offset < 0 {
		return 0, false
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	header := make([]byte, 12)
	if _, err := f.ReadAt(header, offset); err != nil {
		return 0, false
	}
	if !bytes.Equal(header[:6], []byte{0xFD, '7', 'z', 'X', 'Z', 0x00}) {
		return 0, false
	}
	end := offset + size
	footer := make([]byte, 12)
	if _, err := f.ReadAt(footer, end-12); err != nil {
		return 0, false
	}
	if footer[10] != 'Y' || footer[11] != 'Z' {
		return 0, false
	}
	backward := int64(binary.LittleEndian.Uint32(footer[4:8]))
	if backward < 0 || backward > (1<<20) {
		return 0, false
	}
	indexSize := (backward + 1) * 4
	indexStart := end - 12 - indexSize
	if indexStart < offset+12 {
		return 0, false
	}
	index := make([]byte, indexSize)
	if _, err := f.ReadAt(index, indexStart); err != nil {
		return 0, false
	}
	if len(index) < 4 || index[0] != 0x00 {
		return 0, false
	}
	pos := 1
	readVarint := func() (uint64, bool) {
		var value uint64
		for shift := uint(0); shift < 63; shift += 7 {
			if pos >= len(index) {
				return 0, false
			}
			b := index[pos]
			pos++
			value |= uint64(b&0x7F) << shift
			if b&0x80 == 0 {
				return value, true
			}
		}
		return 0, false
	}
	count, ok := readVarint()
	if !ok || count == 0 || count > 1<<20 {
		return 0, false
	}
	var total uint64
	for i := uint64(0); i < count; i++ {
		unpadded, ok := readVarint()
		if !ok {
			return 0, false
		}
		uncompressed, ok := readVarint()
		if !ok {
			return 0, false
		}
		// The record also holds the unpadded size; it must be at least as
		// large as the stored uncompressed size only for empty blocks, so it
		// is only used as a sanity bound.
		if unpadded > 1<<40 || uncompressed > 1<<40 {
			return 0, false
		}
		total += uncompressed
		if total > 1<<44 {
			return 0, false
		}
	}
	if total == 0 {
		return 0, false
	}
	return total, true
}

// provisionHAOS writes the Home Assistant OS disk image from the installer ISO
// to disk.qcow2 inside stateDir and grows the disk to diskGB so Home Assistant
// OS can expand its data partition to the full size on first boot.
func (in *Installer) provisionHAOS(ctx context.Context, isoPath string, file ISOFile, stateDir string, diskGB int) error {
	xzPath, err := in.Runner.LookPath("xz")
	if err != nil {
		return fmt.Errorf("xz is not installed (xz-utils): %w", err)
	}
	qemuImg, err := in.Runner.LookPath("qemu-img")
	if err != nil {
		return fmt.Errorf("qemu-img is not installed (qemu-utils): %w", err)
	}
	src, err := os.Open(isoPath)
	if err != nil {
		return err
	}
	defer src.Close()
	rawPath := filepath.Join(stateDir, ".haos.img")
	defer os.Remove(rawPath)
	out, err := os.OpenFile(rawPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("create temporary image file: %w", err)
	}
	pipe := in.Pipe
	if pipe == nil {
		pipe = runPipe
	}
	var stderr bytes.Buffer
	reader := io.NewSectionReader(src, file.Offset, file.Size)
	if err := pipe(ctx, xzPath, []string{"-dc"}, reader, out, &stderr); err != nil {
		_ = out.Close()
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("decompress %s: %w: %s", file.Name, err, msg)
		}
		return fmt.Errorf("decompress %s: %w", file.Name, err)
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return fmt.Errorf("write temporary image file: %w", err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("write temporary image file: %w", err)
	}
	info, err := os.Stat(rawPath)
	if err != nil || info.Size() == 0 {
		return errors.New("the decompressed Home Assistant OS image is empty")
	}
	diskPath := filepath.Join(stateDir, "disk.qcow2")
	if _, err := in.Runner.Run(ctx, qemuImg, "convert", "-f", "raw", "-O", "qcow2", rawPath, diskPath); err != nil {
		_ = os.Remove(diskPath)
		return fmt.Errorf("convert Home Assistant OS image to qcow2: %w", err)
	}
	if disk, err := os.Stat(diskPath); err != nil || disk.Size() == 0 {
		_ = os.Remove(diskPath)
		return errors.New("converting the Home Assistant OS image did not create a disk")
	}
	if diskGB < DefaultDiskGB {
		diskGB = DefaultDiskGB
	}
	if _, err := in.Runner.Run(ctx, qemuImg, "resize", diskPath, fmt.Sprintf("%dG", diskGB)); err != nil {
		_ = os.Remove(diskPath)
		return fmt.Errorf("grow the virtual disk to %d GB: %w", diskGB, err)
	}
	return nil
}
