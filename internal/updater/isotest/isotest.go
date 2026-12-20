// Package isotest builds tiny ISO9660 images with an OldPC2Cloud /live layout
// for tests of the updater and the user interface.
package isotest

import (
	"bytes"
	"encoding/binary"
	"os"
	"sort"
	"strings"
)

// SampleFiles returns plausible kernel, initrd and SquashFS contents keyed by
// their live-boot file names.
func SampleFiles() map[string][]byte {
	kernel := append([]byte("MZ"), bytes.Repeat([]byte{0x4b}, 8192)...)
	initrd := bytes.Repeat([]byte{0x1f}, 5000)
	squash := append([]byte("hsqs"), bytes.Repeat([]byte{0x77}, 9000)...)
	return map[string][]byte{
		"vmlinuz":             kernel,
		"initrd.img":          initrd,
		"filesystem.squashfs": squash,
	}
}

// WriteISO writes a small ISO9660 image without Rock Ridge or Joliet to path.
// Every file of files becomes /LIVE/<NAME>;1, the same naming live-build
// uses for the real OldPC2Cloud ISO.
func WriteISO(path string, files map[string][]byte) error {
	const sector = 2048
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)

	// Layout: sector 16 PVD, 17 terminator, 18 root directory, 19 /live
	// directory, 20.. file data.
	rootLBA, liveLBA, dataStart := 18, 19, 20
	lbas := map[string]int{}
	next := dataStart
	for _, n := range names {
		lbas[n] = next
		sectors := (len(files[n]) + sector - 1) / sector
		if sectors < 1 {
			sectors = 1
		}
		next += sectors
	}

	record := func(name []byte, lba, size int, isDir bool) []byte {
		recLen := 33 + len(name)
		if recLen%2 == 1 {
			recLen++
		}
		rec := make([]byte, recLen)
		rec[0] = byte(recLen)
		binary.LittleEndian.PutUint32(rec[2:6], uint32(lba))
		binary.BigEndian.PutUint32(rec[6:10], uint32(lba))
		binary.LittleEndian.PutUint32(rec[10:14], uint32(size))
		binary.BigEndian.PutUint32(rec[14:18], uint32(size))
		rec[18] = 125
		rec[19] = 12
		rec[20] = 20
		if isDir {
			rec[25] = 0x02
		}
		rec[28] = 1
		rec[32] = byte(len(name))
		copy(rec[33:], name)
		return rec
	}

	// /live directory: ".", ".." and one record per file.
	var liveDir bytes.Buffer
	liveDir.Write(record([]byte{0}, liveLBA, 0, true))
	liveDir.Write(record([]byte{1}, rootLBA, 0, true))
	for _, n := range names {
		liveDir.Write(record([]byte(strings.ToUpper(n)+";1"), lbas[n], len(files[n]), false))
	}
	ldata := liveDir.Bytes()
	patchDirSize := func(dir []byte, records int, size int) {
		pos := 0
		for i := 0; i < records; i++ {
			recLen := int(dir[pos])
			if i < 2 { // "." and ".." carry the directory size
				binary.LittleEndian.PutUint32(dir[pos+10:pos+14], uint32(size))
				binary.BigEndian.PutUint32(dir[pos+14:pos+18], uint32(size))
			}
			pos += recLen
		}
	}
	patchDirSize(ldata, 2, len(ldata))

	// Root directory: ".", ".." and "LIVE".
	var rootDir bytes.Buffer
	rootDir.Write(record([]byte{0}, rootLBA, 0, true))
	rootDir.Write(record([]byte{1}, rootLBA, 0, true))
	rootDir.Write(record([]byte("LIVE"), liveLBA, len(ldata), true))
	rdata := rootDir.Bytes()
	patchDirSize(rdata, 2, len(rdata))

	img := make([]byte, next*sector)
	pvd := img[16*sector : 17*sector]
	pvd[0] = 1
	copy(pvd[1:6], "CD001")
	pvd[6] = 1
	copy(pvd[40:72], "OLD_PC2CLOUD"+strings.Repeat(" ", 20))
	binary.LittleEndian.PutUint32(pvd[80:84], uint32(next))
	binary.BigEndian.PutUint32(pvd[84:88], uint32(next))
	binary.LittleEndian.PutUint16(pvd[128:130], sector)
	binary.BigEndian.PutUint16(pvd[130:132], sector)
	rec := pvd[156 : 156+34]
	rec[0] = 34
	binary.LittleEndian.PutUint32(rec[2:6], uint32(rootLBA))
	binary.BigEndian.PutUint32(rec[6:10], uint32(rootLBA))
	binary.LittleEndian.PutUint32(rec[10:14], uint32(len(rdata)))
	binary.BigEndian.PutUint32(rec[14:18], uint32(len(rdata)))
	rec[25] = 0x02
	rec[28] = 1
	rec[32] = 1
	rec[33] = 0
	term := img[17*sector : 18*sector]
	term[0] = 255
	copy(term[1:6], "CD001")
	term[6] = 1
	copy(img[rootLBA*sector:], rdata)
	copy(img[liveLBA*sector:], ldata)
	for _, n := range names {
		copy(img[lbas[n]*sector:], files[n])
	}
	return os.WriteFile(path, img, 0o644)
}
