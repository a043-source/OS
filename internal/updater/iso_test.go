package updater

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"oldpc2cloud/internal/updater/isotest"
)

func TestInspectAndExtractISO(t *testing.T) {
	dir := t.TempDir()
	isoPath := filepath.Join(dir, "test.iso")
	files := isotest.SampleFiles()
	// live-build names the files VMLINUZ.;1 and VMLINUZ_7_3.4_DEB13_AMD64;1.
	files["vmlinuz_7.3.4_deb13_amd64"] = files["vmlinuz"]
	if err := isotest.WriteISO(isoPath, files); err != nil {
		t.Fatal(err)
	}
	contents, err := InspectISO(isoPath)
	if err != nil {
		t.Fatalf("InspectISO: %v", err)
	}
	if contents.VolumeID != "OLD_PC2CLOUD" {
		t.Errorf("VolumeID = %q", contents.VolumeID)
	}
	if contents.Kernel.Name != "vmlinuz" || contents.Kernel.Size != int64(len(files["vmlinuz"])) {
		t.Errorf("kernel = %+v", contents.Kernel)
	}
	if contents.Initrd.Name != "initrd.img" || contents.SquashFS.Name != "filesystem.squashfs" {
		t.Errorf("initrd/squashfs = %+v / %+v", contents.Initrd, contents.SquashFS)
	}
	target := filepath.Join(dir, "out")
	prog := &Progress{}
	extracted, err := ExtractISO(context.Background(), isoPath, target, prog)
	if err != nil {
		t.Fatalf("ExtractISO: %v", err)
	}
	if extracted.Kernel.Offset != contents.Kernel.Offset {
		t.Errorf("extracted kernel offset differs")
	}
	for _, name := range []string{"vmlinuz", "initrd.img", "filesystem.squashfs"} {
		want := files[name]
		got, err := os.ReadFile(filepath.Join(target, name))
		if err != nil {
			t.Fatalf("read extracted %s: %v", name, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("extracted %s has %d bytes, want %d", name, len(got), len(want))
		}
	}
	_, done, total := prog.Snapshot()
	if total != contents.Kernel.Size+contents.Initrd.Size+contents.SquashFS.Size || done != total {
		t.Errorf("progress done=%d total=%d", done, total)
	}
	if prog.Phase() != PhaseExtract {
		t.Errorf("progress phase = %q", prog.Phase())
	}
}

func TestInspectISORejectsInvalidImages(t *testing.T) {
	dir := t.TempDir()
	notISO := filepath.Join(dir, "not.iso")
	if err := os.WriteFile(notISO, make([]byte, 40*1024), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectISO(notISO); err == nil || !strings.Contains(err.Error(), "ISO9660") {
		t.Errorf("plain file error = %v, want ISO9660 error", err)
	}
	if _, err := InspectISO(filepath.Join(dir, "missing.iso")); err == nil {
		t.Error("missing file accepted")
	}

	// Missing squashfs.
	files := isotest.SampleFiles()
	delete(files, "filesystem.squashfs")
	missing := filepath.Join(dir, "missing.iso")
	if err := isotest.WriteISO(missing, files); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectISO(missing); err == nil || !strings.Contains(err.Error(), "filesystem.squashfs") {
		t.Errorf("missing squashfs error = %v", err)
	}

	// Broken squashfs magic.
	bad := isotest.SampleFiles()
	bad["filesystem.squashfs"] = []byte("NOPE" + strings.Repeat("x", 100))
	badPath := filepath.Join(dir, "bad.iso")
	if err := isotest.WriteISO(badPath, bad); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectISO(badPath); err == nil || !strings.Contains(err.Error(), "SquashFS") {
		t.Errorf("bad squashfs error = %v", err)
	}

	// Not a kernel.
	badKernel := isotest.SampleFiles()
	badKernel["vmlinuz"] = []byte("this is not a kernel")
	kernelPath := filepath.Join(dir, "kernel.iso")
	if err := isotest.WriteISO(kernelPath, badKernel); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectISO(kernelPath); err == nil || !strings.Contains(err.Error(), "kernel") {
		t.Errorf("bad kernel error = %v", err)
	}
}

func TestExtractISOHonoursCanceledContext(t *testing.T) {
	dir := t.TempDir()
	isoPath := filepath.Join(dir, "test.iso")
	if err := isotest.WriteISO(isoPath, isotest.SampleFiles()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	target := filepath.Join(dir, "out")
	if _, err := ExtractISO(ctx, isoPath, target, nil); err == nil {
		t.Fatal("ExtractISO succeeded with a canceled context")
	}
	if _, err := os.Stat(filepath.Join(target, "vmlinuz")); !os.IsNotExist(err) {
		t.Errorf("partial vmlinuz left behind: %v", err)
	}
}

func TestNormalizeISOName(t *testing.T) {
	cases := map[string]string{
		"VMLINUZ.;1":                  "vmlinuz",
		"VMLINUZ_7_3.4_DEB13_AMD64;1": "vmlinuz_7_3.4_deb13_amd64",
		"INITRD.IMG;1":                "initrd.img",
		"FILESYSTEM.SQUASHFS;1":       "filesystem.squashfs",
		"LIVE":                        "live",
	}
	for in, want := range cases {
		if got := normalizeISOName(in); got != want {
			t.Errorf("normalizeISOName(%q) = %q, want %q", in, got, want)
		}
	}
}
