package localfiles

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/testutil"
)

func writeTestISO(t *testing.T, path string, size int) {
	t.Helper()
	if size <= 0 {
		size = MinISOBytes + 1024
	}
	data := make([]byte, size)
	copy(data[isoSignatureOffset:], "CD001")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func touch(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestListDirShowsFoldersAndFilesSortedWithoutHidden(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".hidden-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	touch(t, filepath.Join(dir, "b.iso"), "x")
	touch(t, filepath.Join(dir, "A.txt"), "x")
	touch(t, filepath.Join(dir, ".hidden.iso"), "x")
	if err := os.Symlink(filepath.Join(dir, "b.iso"), filepath.Join(dir, "link.iso")); err != nil && runtime.GOOS != "windows" {
		t.Fatalf("symlink: %v", err)
	}

	entries, err := ListDir(dir)
	if err != nil {
		t.Fatalf("ListDir: %v", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name)
	}
	got := strings.Join(names, ",")
	if got != "sub,A.txt,b.iso" {
		t.Fatalf("ListDir names = %q, want %q", got, "sub,A.txt,b.iso")
	}
	if !entries[0].IsDir || entries[0].IsISO {
		t.Errorf("first entry = %+v, want folder", entries[0])
	}
	if entries[1].IsDir || entries[1].IsISO {
		t.Errorf("A.txt entry = %+v, want regular non-ISO file", entries[1])
	}
	if entries[2].IsDir || !entries[2].IsISO || entries[2].Size != 1 {
		t.Errorf("b.iso entry = %+v, want ISO file of 1 byte", entries[2])
	}
	if _, err := ListDir(filepath.Join(dir, "missing")); err == nil {
		t.Error("ListDir on a missing folder did not fail")
	}
}

func TestValidateISO(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "HomeAssistant.iso")
	writeTestISO(t, good, 128<<10)
	rec, err := ValidateISO(good)
	if err != nil {
		t.Fatalf("ValidateISO(valid) = %v", err)
	}
	if rec.Name != "HomeAssistant.iso" || rec.Size != 128<<10 {
		t.Errorf("record = %+v", rec)
	}

	udf := filepath.Join(dir, "udf.iso")
	data := make([]byte, 128<<10)
	copy(data[isoSignatureOffset:], "BEA01")
	if err := os.WriteFile(udf, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateISO(udf); err != nil {
		t.Errorf("UDF image rejected: %v", err)
	}

	small := filepath.Join(dir, "small.iso")
	touch(t, small, "not an iso")
	if _, err := ValidateISO(small); err == nil || !strings.Contains(err.Error(), "too small") {
		t.Errorf("small file error = %v, want too small", err)
	}

	noSig := filepath.Join(dir, "nosig.iso")
	touch(t, noSig, strings.Repeat("x", 128<<10))
	if _, err := ValidateISO(noSig); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Errorf("unsigned file error = %v, want missing signature", err)
	}

	if _, err := ValidateISO(dir); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Errorf("directory error = %v, want not a regular file", err)
	}

	link := filepath.Join(dir, "link.iso")
	if err := os.Symlink(good, link); err == nil {
		if _, err := ValidateISO(link); err == nil || !strings.Contains(err.Error(), "regular file") {
			t.Errorf("symlink error = %v, want not a regular file", err)
		}
	}
}

func TestSearchFindsISOsRecursivelyWithLimits(t *testing.T) {
	root := t.TempDir()
	touch(t, filepath.Join(root, "debian.iso"), "x")
	touch(t, filepath.Join(root, "sub", "HomeAssistant-16.iso"), "x")
	touch(t, filepath.Join(root, "sub", "notes.txt"), "x")
	touch(t, filepath.Join(root, "sub", "nested", "HomeAssistant-17.iso"), "x")
	touch(t, filepath.Join(root, ".hidden", "secret.iso"), "x")
	skip := filepath.Join(root, "modules")
	touch(t, filepath.Join(skip, "installed.iso"), "x")

	opt := SearchOptions{Skip: []string{skip}}
	all, truncated, err := Search(context.Background(), []string{root}, "", opt)
	if err != nil {
		t.Fatalf("Search(empty query): %v", err)
	}
	if truncated {
		t.Error("Search(empty query) reported truncated")
	}
	if len(all) != 3 {
		t.Fatalf("Search(empty query) found %d files: %+v", len(all), all)
	}
	for _, f := range all {
		lower := strings.ToLower(f.Path)
		if strings.Contains(lower, "modules") || strings.Contains(lower, ".hidden") {
			t.Errorf("Search returned skipped or hidden file %s", f.Path)
		}
	}
	if !strings.HasSuffix(strings.ToLower(all[0].Path), "debian.iso") {
		t.Errorf("results not sorted: %+v", all)
	}

	home, _, err := Search(context.Background(), []string{root}, "homeassistant", opt)
	if err != nil {
		t.Fatalf("Search(homeassistant): %v", err)
	}
	if len(home) != 2 {
		t.Fatalf("Search(homeassistant) = %+v, want 2 results", home)
	}
	only17, _, err := Search(context.Background(), []string{root}, "17", opt)
	if err != nil || len(only17) != 1 || only17[0].Name != "HomeAssistant-17.iso" {
		t.Fatalf("Search(17) = %+v, err %v", only17, err)
	}

	limited, truncated, err := Search(context.Background(), []string{root}, "", SearchOptions{Skip: []string{skip}, MaxResults: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(limited) != 1 || !truncated {
		t.Errorf("Search with MaxResults=1 = %d results, truncated=%v; want 1 and true", len(limited), truncated)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := Search(ctx, []string{root}, "", opt); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled search error = %v, want context.Canceled", err)
	}
}

func TestScanPlacesMountsUSBReadOnlyAndKeepsImportFolder(t *testing.T) {
	p := paths.New(t.TempDir())
	mountedDir := filepath.Join(t.TempDir(), "backup-mount")
	if err := os.MkdirAll(mountedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	staleDir := filepath.Join(p.StateDir(), "usb", "sdc1")
	if err := os.MkdirAll(staleDir, 0o755); err != nil {
		t.Fatal(err)
	}

	disk := func(name, tran string, rm bool, fstype string, children ...map[string]any) map[string]any {
		return map[string]any{
			"name": name, "path": "/dev/" + name, "size": 16000000000, "rm": rm, "tran": tran, "type": "disk",
			"label": nil, "fstype": fstype, "mountpoints": []any{nil}, "children": children,
		}
	}
	part := func(name, fstype, label string, mountpoints []any) map[string]any {
		return map[string]any{
			"name": name, "path": "/dev/" + name, "size": 15999000000, "rm": false, "tran": nil, "type": "part",
			"label": label, "fstype": fstype, "mountpoints": mountpoints,
		}
	}
	lsblk := map[string]any{"blockdevices": []any{
		disk("sda", "sata", false, "", part("sda1", "ext4", "root", []any{"/"})),
		disk("sdb", "usb", true, "", part("sdb1", "vfat", "HAOS", []any{nil})),
		disk("sdc", "usb", true, "", part("sdc1", "ext4", "Backup", []any{mountedDir})),
		// Unsupported filesystems on a stick are ignored.
		disk("sdd", "usb", true, "", part("sdd1", "squashfs", "Data", []any{nil})),
	}}
	raw, err := json.Marshal(lsblk)
	if err != nil {
		t.Fatal(err)
	}
	rawOutput := string(raw)
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if name == "lsblk" {
			return rawOutput, nil
		}
		return "", nil
	}}

	places, err := ScanPlaces(context.Background(), runner, p)
	if err != nil {
		t.Fatalf("ScanPlaces: %v", err)
	}
	if len(places) != 3 {
		t.Fatalf("places = %+v, want Local files and 2 USB drives", places)
	}
	if places[0].Source != "local" || places[0].Path != ImportDir(p) {
		t.Errorf("first place = %+v, want local import folder %s", places[0], ImportDir(p))
	}
	if info, err := os.Stat(ImportDir(p)); err != nil || !info.IsDir() {
		t.Errorf("import folder was not created: %v", err)
	}
	if places[1].Source != "usb" || places[1].Name != "USB: HAOS" || places[1].Device != "/dev/sdb1" {
		t.Errorf("second place = %+v, want USB stick HAOS", places[1])
	}
	mountDir := filepath.Join(p.StateDir(), "usb", "sdb1")
	if places[1].Path != mountDir {
		t.Errorf("unmounted USB path = %q, want %q", places[1].Path, mountDir)
	}
	if info, err := os.Stat(mountDir); err != nil || !info.IsDir() {
		t.Errorf("USB mount folder missing after scan: %v", err)
	}
	mounts := runner.CallsNamed("mount")
	if len(mounts) != 1 {
		t.Fatalf("mount calls = %+v, want exactly one read-only mount", mounts)
	}
	wantArgs := []string{"-o", "ro,nosuid,nodev,noexec", "/dev/sdb1", mountDir}
	if got := strings.Join(mounts[0].Args, " "); got != strings.Join(wantArgs, " ") {
		t.Errorf("mount args = %q, want %q", got, strings.Join(wantArgs, " "))
	}
	if places[2].Path != mountedDir || places[2].Device != "/dev/sdc1" {
		t.Errorf("already mounted USB place = %+v, want path %s", places[2], mountedDir)
	}
	if _, err := os.Stat(staleDir); !os.IsNotExist(err) {
		t.Errorf("stale USB mount folder %s was not removed (err %v)", staleDir, err)
	}
	lsblkCalls := runner.CallsNamed("lsblk")
	if len(lsblkCalls) != 1 || strings.Join(lsblkCalls[0].Args, " ") != "-J -b -o NAME,PATH,SIZE,RM,TRAN,TYPE,LABEL,FSTYPE,MOUNTPOINTS" {
		t.Errorf("lsblk calls = %+v", lsblkCalls)
	}

	// The next poll reports our own mount folder as the mount point. It must be
	// reused and must not be unmounted or removed.
	lsblk["blockdevices"].([]any)[1] = disk("sdb", "usb", true, "", part("sdb1", "vfat", "HAOS", []any{mountDir}))
	raw, err = json.Marshal(lsblk)
	if err != nil {
		t.Fatal(err)
	}
	rawOutput = string(raw)
	places, err = ScanPlaces(context.Background(), runner, p)
	if err != nil {
		t.Fatalf("second ScanPlaces: %v", err)
	}
	if len(places) != 3 {
		t.Fatalf("places after second scan = %+v, want 3", places)
	}
	if places[1].Path != mountDir || places[1].Name != "USB: HAOS" {
		t.Errorf("mounted USB place after second scan = %+v, want path %s", places[1], mountDir)
	}
	if mounts := runner.CallsNamed("mount"); len(mounts) != 1 {
		t.Errorf("second scan mounted the drive again: %+v", mounts)
	}
	if umounts := runner.CallsNamed("umount"); len(umounts) != 0 {
		t.Errorf("second scan unmounted the drive that is still plugged in: %+v", umounts)
	}
	if info, err := os.Stat(mountDir); err != nil || !info.IsDir() {
		t.Errorf("USB mount folder was removed after the second scan: %v", err)
	}
}

func TestScanPlacesReportsLSBLKFailureButKeepsImportFolder(t *testing.T) {
	p := paths.New(t.TempDir())
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if name == "lsblk" {
			return "", errors.New("lsblk failed")
		}
		return "", nil
	}}
	places, err := ScanPlaces(context.Background(), runner, p)
	if err == nil {
		t.Fatal("ScanPlaces did not report the lsblk failure")
	}
	if len(places) != 1 || places[0].Source != "local" {
		t.Fatalf("places = %+v, want only the local import folder", places)
	}
}
