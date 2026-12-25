package vmm

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"oldpc2cloud/internal/modules"
	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/testutil"
)

const testHAISOFileName = "haos_generic-x86-64-16.0.img.xz"

func appendVarint(b []byte, v uint64) []byte {
	for {
		c := byte(v & 0x7f)
		v >>= 7
		if v != 0 {
			c |= 0x80
		}
		b = append(b, c)
		if v == 0 {
			return b
		}
	}
}

// buildFakeXZ wraps payload in a minimal single-stream .xz container with the
// given uncompressed size in the index (no real compression).
func buildFakeXZ(payload []byte, uncompressed uint64) []byte {
	var out bytes.Buffer
	out.Write([]byte{0xFD, '7', 'z', 'X', 'Z', 0x00, 0x00, 0x00, 0, 0, 0, 0})
	out.Write(payload)
	var index []byte
	index = append(index, 0x00)
	index = appendVarint(index, 1)
	index = appendVarint(index, uint64(len(payload))+12)
	index = appendVarint(index, uncompressed)
	for len(index)%4 != 0 {
		index = append(index, 0)
	}
	index = append(index, 0, 0, 0, 0) // CRC32 placeholder
	footer := make([]byte, 12)
	binary.LittleEndian.PutUint32(footer[4:8], uint32(len(index)/4-1))
	footer[10], footer[11] = 'Y', 'Z'
	out.Write(index)
	out.Write(footer)
	return out.Bytes()
}

// buildISOWithRootFile writes a minimal ISO 9660 image with one file in the
// root folder. The file gets a Rock Ridge NM entry with its real long name.
func buildISOWithRootFile(t *testing.T, path, isoName, fileName string, payload []byte) {
	t.Helper()
	const rootLBA = 20
	const dataLBA = 21
	total := dataLBA*isoSectorSize + len(payload)
	// Keep the image above the minimum ISO size (64 KiB) checked by InstallISO.
	if total < 40*isoSectorSize {
		total = 40 * isoSectorSize
	}
	img := make([]byte, total)

	pvd := img[isoPVDOffset : isoPVDOffset+isoSectorSize]
	copy(pvd[1:6], "CD001")
	pvd[6] = 1
	root := pvd[156:190]
	root[0] = 34
	binary.LittleEndian.PutUint32(root[2:6], rootLBA)
	binary.LittleEndian.PutUint32(root[10:14], isoSectorSize)
	root[25] = 0x02
	root[32] = 1

	nm := append([]byte{'N', 'M', byte(5 + len(fileName)), 1, 0}, []byte(fileName)...)
	nameLen := len(isoName)
	recLen := 33 + nameLen
	sysStart := 33 + nameLen
	if nameLen%2 == 0 {
		recLen++
		sysStart++
	}
	recLen += len(nm)
	if recLen > 255 {
		t.Fatalf("directory record too large: %d", recLen)
	}
	rec := img[rootLBA*isoSectorSize : rootLBA*isoSectorSize+recLen]
	rec[0] = byte(recLen)
	binary.LittleEndian.PutUint32(rec[2:6], dataLBA)
	binary.LittleEndian.PutUint32(rec[10:14], uint32(len(payload)))
	rec[32] = byte(nameLen)
	copy(rec[33:], isoName)
	copy(rec[sysStart:], nm)
	copy(img[dataLBA*isoSectorSize:], payload)

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, img, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFindHAOSImage(t *testing.T) {
	dir := t.TempDir()
	raw := bytes.Repeat([]byte("disk-image-data"), 100)
	payload := buildFakeXZ(raw, uint64(len(raw)))
	iso := filepath.Join(dir, "hai-live-haos-16.0.iso")
	buildISOWithRootFile(t, iso, "HAOS_16.IMG.XZ;1", testHAISOFileName, payload)

	file, found := FindHAOSImage(iso)
	if !found {
		t.Fatal("FindHAOSImage did not find the HAOS image in the installer ISO")
	}
	if file.Name != testHAISOFileName {
		t.Errorf("file name = %q, want %q", file.Name, testHAISOFileName)
	}
	if file.Offset != 21*isoSectorSize || file.Size != int64(len(payload)) {
		t.Errorf("file location = offset %d size %d, want offset %d size %d", file.Offset, file.Size, 21*isoSectorSize, len(payload))
	}
	if size, ok := XZUncompressedSize(iso, file.Offset, file.Size); !ok || size != uint64(len(raw)) {
		t.Errorf("XZUncompressedSize = %d, %v; want %d, true", size, ok, len(raw))
	}
	readBack := make([]byte, file.Size)
	f, err := os.Open(iso)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.ReadAt(readBack, file.Offset); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(readBack, payload) {
		t.Error("bytes at the reported ISO offset do not match the payload")
	}

	// Other ISO files are not Home Assistant installers.
	other := filepath.Join(dir, "debian.iso")
	buildISOWithRootFile(t, other, "DEBIAN_12.ISO;1", "debian-12.iso", bytes.Repeat([]byte{0}, 20*isoSectorSize))
	if _, found := FindHAOSImage(other); found {
		t.Error("FindHAOSImage accepted an ISO without a HAOS image")
	}
	// Files outside the root folder and non-ISO files are ignored.
	if _, found := FindHAOSImage(filepath.Join(dir, "missing.iso")); found {
		t.Error("FindHAOSImage accepted a missing file")
	}
	notISO := filepath.Join(dir, "plain.iso")
	if err := os.WriteFile(notISO, make([]byte, 128<<10), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, found := FindHAOSImage(notISO); found {
		t.Error("FindHAOSImage accepted an image without ISO 9660 signature")
	}
}

func buildJolietHAISO(t *testing.T, path, fileName string, payload []byte) {
	t.Helper()
	const (
		rootLBA       = 20
		jolietRootLBA = 22
		dataLBA       = 23
	)
	total := dataLBA*isoSectorSize + len(payload)
	if total < 40*isoSectorSize {
		total = 40 * isoSectorSize
	}
	img := make([]byte, total)

	// Primary descriptor: empty root folder, no ISO 9660 name matches.
	pvd := img[isoPVDOffset : isoPVDOffset+isoSectorSize]
	copy(pvd[1:6], "CD001")
	pvd[6] = 1
	root := pvd[156:190]
	root[0] = 34
	binary.LittleEndian.PutUint32(root[2:6], rootLBA)
	binary.LittleEndian.PutUint32(root[10:14], isoSectorSize)
	root[25] = 0x02
	root[32] = 1

	// Joliet supplementary descriptor at sector 17.
	svd := img[17*isoSectorSize : 18*isoSectorSize]
	copy(svd[1:6], "CD001")
	svd[0] = 2
	svd[6] = 1
	svd[88], svd[89] = '%', '/'
	jroot := svd[156:190]
	jroot[0] = 34
	binary.LittleEndian.PutUint32(jroot[2:6], jolietRootLBA)
	binary.LittleEndian.PutUint32(jroot[10:14], isoSectorSize)
	jroot[25] = 0x02
	jroot[32] = 1

	// UTF-16BE file identifier for the Joliet root folder.
	var nameBytes []byte
	for _, r := range fileName + ";1" {
		nameBytes = append(nameBytes, byte(r>>8), byte(r))
	}
	recLen := 33 + len(nameBytes)
	if len(nameBytes)%2 == 0 {
		recLen++
	}
	dir := img[jolietRootLBA*isoSectorSize : jolietRootLBA*isoSectorSize+isoSectorSize]
	rec := dir[:recLen]
	rec[0] = byte(recLen)
	binary.LittleEndian.PutUint32(rec[2:6], dataLBA)
	binary.LittleEndian.PutUint32(rec[10:14], uint32(len(payload)))
	rec[32] = byte(len(nameBytes))
	copy(rec[33:], nameBytes)
	copy(img[dataLBA*isoSectorSize:], payload)

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, img, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFindHAOSImageInJolietISO(t *testing.T) {
	dir := t.TempDir()
	raw := bytes.Repeat([]byte("disk-image-data"), 100)
	payload := buildFakeXZ(raw, uint64(len(raw)))
	iso := filepath.Join(dir, "joliet.iso")
	buildJolietHAISO(t, iso, testHAISOFileName, payload)
	file, found := FindHAOSImage(iso)
	if !found {
		t.Fatal("FindHAOSImage did not find the HAOS image via the Joliet descriptor")
	}
	if file.Name != testHAISOFileName || file.Offset != 23*isoSectorSize || file.Size != int64(len(payload)) {
		t.Errorf("Joliet file = %+v, want %s at offset %d size %d", file, testHAISOFileName, 23*isoSectorSize, len(payload))
	}
}

func TestXZUncompressedSizeRejectsBrokenStreams(t *testing.T) {
	dir := t.TempDir()
	payload := bytes.Repeat([]byte{1}, 64)
	good := buildFakeXZ(payload, 4096)
	path := filepath.Join(dir, "good.xz")
	if err := os.WriteFile(path, good, 0o644); err != nil {
		t.Fatal(err)
	}
	if size, ok := XZUncompressedSize(path, 0, int64(len(good))); !ok || size != 4096 {
		t.Fatalf("XZUncompressedSize = %d, %v; want 4096, true", size, ok)
	}
	bad := append([]byte(nil), good...)
	bad[0] = 0
	if err := os.WriteFile(filepath.Join(dir, "badmagic.xz"), bad, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := XZUncompressedSize(filepath.Join(dir, "badmagic.xz"), 0, int64(len(bad))); ok {
		t.Error("XZUncompressedSize accepted a broken header")
	}
	bad = append([]byte(nil), good...)
	copy(bad[len(bad)-2:], "ZZ")
	if err := os.WriteFile(filepath.Join(dir, "badfooter.xz"), bad, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := XZUncompressedSize(filepath.Join(dir, "badfooter.xz"), 0, int64(len(bad))); ok {
		t.Error("XZUncompressedSize accepted a broken footer")
	}
	if _, ok := XZUncompressedSize(path, 0, 10); ok {
		t.Error("XZUncompressedSize accepted data that is too short")
	}
}

func TestInstallISOUnpacksHomeAssistantInstallerImage(t *testing.T) {
	raw := bytes.Repeat([]byte("raw-haos-disk-"), 256)
	payload := buildFakeXZ(raw, uint64(len(raw)))
	p := paths.New(t.TempDir())
	iso := filepath.Join(p.StateDir(), "import", "hai-live-haos-16.0.iso")
	buildISOWithRootFile(t, iso, "HAOS_16.IMG.XZ;1", testHAISOFileName, payload)

	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if strings.HasSuffix(name, "qemu-img") && len(args) > 0 && args[0] == "convert" {
			out := args[len(args)-1]
			if err := os.WriteFile(out, []byte("converted-qcow2"), 0o644); err != nil {
				return "", err
			}
		}
		return "", nil
	}}
	var pipeName string
	var pipeArgs []string
	var pipeData []byte
	in := &Installer{
		Runner: runner, Paths: p, Modules: modules.NewManager(runner, p, "0.1.0", 5), AppVersion: "0.1.0",
		FreeBytes: func(string) (uint64, bool) { return 1 << 40, true },
		Pipe: func(ctx context.Context, name string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
			pipeName, pipeArgs = name, append([]string(nil), args...)
			data, err := io.ReadAll(stdin)
			if err != nil {
				return err
			}
			pipeData = data
			_, err = stdout.Write(raw)
			return err
		},
	}
	mod, err := in.InstallISO(context.Background(), iso, "HomeAssistant")
	if err != nil {
		t.Fatalf("InstallISO: %v", err)
	}
	if mod.ID != "homeassistant" || !mod.IsVM() || mod.VM.Boot != "disk" {
		t.Fatalf("module = %+v, want a VM module that boots from disk", mod)
	}
	if mod.VM.ISO != "image/hai-live-haos-16.0.iso" || mod.VM.WebPort != 8123 {
		t.Errorf("VM info = %+v", mod.VM)
	}
	if pipeName != "/usr/bin/xz" || len(pipeArgs) != 1 || pipeArgs[0] != "-dc" {
		t.Errorf("decompress command = %q %v, want /usr/bin/xz -dc", pipeName, pipeArgs)
	}
	if !bytes.Equal(pipeData, payload) {
		t.Errorf("xz received %d bytes, want the %d bytes of the embedded image", len(pipeData), len(payload))
	}
	stateDir := filepath.Join(p.ModuleStateDir(), "homeassistant")
	disk := filepath.Join(stateDir, "disk.qcow2")
	if data, err := os.ReadFile(disk); err != nil || string(data) != "converted-qcow2" {
		t.Errorf("disk.qcow2 = %q, err %v; want converted-qcow2", data, err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, ".haos.img")); !os.IsNotExist(err) {
		t.Errorf("temporary raw image was not removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "image", "hai-live-haos-16.0.iso")); err != nil {
		t.Errorf("ISO copy is missing: %v", err)
	}
	vmJSON, err := os.ReadFile(filepath.Join(p.ModulesDir(), "homeassistant", "vm.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"iso": "image/hai-live-haos-16.0.iso"`, `"web_port": 8123`, `"boot": "disk"`} {
		if !strings.Contains(string(vmJSON), want) {
			t.Errorf("vm.json missing %s:\n%s", want, vmJSON)
		}
	}
	if !callArgsContains(runner.CallsNamed("/usr/bin/qemu-img"), "convert -f raw -O qcow2 "+filepath.Join(stateDir, ".haos.img")+" "+disk) {
		t.Errorf("qemu-img calls = %+v", runner.CallsNamed("/usr/bin/qemu-img"))
	}
	if !callArgsContains(runner.CallsNamed("/usr/bin/qemu-img"), "resize "+disk+" 16G") {
		t.Errorf("virtual disk was not grown to 16G: %+v", runner.CallsNamed("/usr/bin/qemu-img"))
	}
	if !callArgsContains(runner.CallsNamed("systemctl"), "enable oldpc2cloud-module-homeassistant.service") {
		t.Errorf("enable not called: %+v", runner.CallsNamed("systemctl"))
	}
	if callArgsContains(runner.CallsNamed("systemctl"), "start oldpc2cloud-module-homeassistant.service") {
		t.Errorf("module was started during install: %+v", runner.CallsNamed("systemctl"))
	}
	// The installed directory scans as a VM module that boots from disk.
	mods, issues := modules.NewManager(runner, p, "0.1.0", 5).Scan()
	if len(issues) != 0 || len(mods) != 1 || mods[0].VM == nil || mods[0].VM.Boot != "disk" {
		t.Fatalf("Scan after install = %+v, issues %v", mods, issues)
	}
}

func TestInstallISORejectsInstallersWithoutEnoughSpace(t *testing.T) {
	raw := bytes.Repeat([]byte("disk-"), 512)
	payload := buildFakeXZ(raw, 10<<30) // reports 10 GiB uncompressed
	p := paths.New(t.TempDir())
	iso := filepath.Join(p.StateDir(), "import", "hai-live-haos-16.0.iso")
	buildISOWithRootFile(t, iso, "HAOS_16.IMG.XZ;1", testHAISOFileName, payload)
	runner := &testutil.FakeRunner{}
	in := &Installer{
		Runner: runner, Paths: p, Modules: modules.NewManager(runner, p, "0.1.0", 5), AppVersion: "0.1.0",
		FreeBytes: func(string) (uint64, bool) { return 1 << 30, true },
		Pipe: func(context.Context, string, []string, io.Reader, io.Writer, io.Writer) error {
			t.Error("xz ran although there is not enough free disk space")
			return nil
		},
	}
	if _, err := in.InstallISO(context.Background(), iso, "HomeAssistant"); err == nil || !strings.Contains(err.Error(), "free disk space") {
		t.Fatalf("InstallISO error = %v, want free disk space error", err)
	}
	if _, err := os.Stat(filepath.Join(p.ModulesDir(), "homeassistant")); !os.IsNotExist(err) {
		t.Errorf("failed install left a module behind: %v", err)
	}
	if _, err := os.Stat(filepath.Join(p.ModuleStateDir(), "homeassistant")); !os.IsNotExist(err) {
		t.Errorf("failed install left a state directory behind: %v", err)
	}
}

func TestInstallISORollsBackWhenUnpackFails(t *testing.T) {
	payload := buildFakeXZ([]byte("data"), 4)
	p := paths.New(t.TempDir())
	iso := filepath.Join(p.StateDir(), "import", "hai-live-haos-16.0.iso")
	buildISOWithRootFile(t, iso, "HAOS_16.IMG.XZ;1", testHAISOFileName, payload)
	runner := &testutil.FakeRunner{}
	in := &Installer{
		Runner: runner, Paths: p, Modules: modules.NewManager(runner, p, "0.1.0", 5), AppVersion: "0.1.0",
		FreeBytes: func(string) (uint64, bool) { return 1 << 40, true },
		Pipe: func(context.Context, string, []string, io.Reader, io.Writer, io.Writer) error {
			return errors.New("xz: corrupted data")
		},
	}
	_, err := in.InstallISO(context.Background(), iso, "HomeAssistant")
	if err == nil || !strings.Contains(err.Error(), "unpack Home Assistant OS image") {
		t.Fatalf("InstallISO error = %v, want unpack error", err)
	}
	for _, path := range []string{
		filepath.Join(p.ModulesDir(), "homeassistant"),
		filepath.Join(p.ModuleStateDir(), "homeassistant"),
		p.ModuleUnitFile("homeassistant"),
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("rollback left %s behind (err %v)", path, err)
		}
	}
}

func TestRunVMBootsInstalledHomeAssistantDisk(t *testing.T) {
	raw := bytes.Repeat([]byte("raw-haos-disk-"), 256)
	payload := buildFakeXZ(raw, uint64(len(raw)))
	p := paths.New(t.TempDir())
	iso := filepath.Join(p.StateDir(), "import", "hai-live-haos-16.0.iso")
	buildISOWithRootFile(t, iso, "HAOS_16.IMG.XZ;1", testHAISOFileName, payload)
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if strings.HasSuffix(name, "qemu-img") && len(args) > 0 && args[0] == "convert" {
			if err := os.WriteFile(args[len(args)-1], []byte("converted-qcow2"), 0o644); err != nil {
				return "", err
			}
		}
		return "", nil
	}}
	stateDir := filepath.Join(p.ModuleStateDir(), "homeassistant")
	in := &Installer{
		Runner: runner, Paths: p, Modules: modules.NewManager(runner, p, "0.1.0", 5), AppVersion: "0.1.0",
		FreeBytes: func(string) (uint64, bool) { return 1 << 40, true },
		Pipe: func(ctx context.Context, name string, args []string, stdin io.Reader, stdout io.Writer, stderr io.Writer) error {
			_, err := io.Copy(stdout, stdin)
			return err
		},
	}
	mod, err := in.InstallISO(context.Background(), iso, "HomeAssistant")
	if err != nil {
		t.Fatalf("InstallISO: %v", err)
	}
	// The ISO copy is not needed after the image was written to disk.
	if err := os.Remove(filepath.Join(stateDir, "image", "hai-live-haos-16.0.iso")); err != nil {
		t.Fatal(err)
	}
	fwDir := t.TempDir()
	fwCode := filepath.Join(fwDir, "OVMF_CODE_4M.fd")
	fwVars := filepath.Join(fwDir, "OVMF_VARS_4M.fd")
	if err := os.WriteFile(fwCode, []byte("code"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fwVars, []byte("vars"), 0o644); err != nil {
		t.Fatal(err)
	}
	var gotArgs []string
	deps := Deps{
		Paths: p, Runner: runner,
		HasKVM:       func() bool { return false },
		FindFirmware: func() (string, string, bool) { return fwCode, fwVars, true },
		ListUplinks: func() ([]Uplink, error) {
			return []Uplink{{Name: "eth0", Kind: "ethernet", Up: true, Carrier: true}}, nil
		},
		SysNetDir: t.TempDir(),
		Exec: func(ctx context.Context, name string, args []string, extra []*os.File, stdout, stderr io.Writer) error {
			gotArgs = append([]string(nil), args...)
			return nil
		},
		Stdout: io.Discard, Stderr: io.Discard,
	}
	// The LAN attempt fails (no macvtap in the fake), the VM falls back to NAT.
	runner.Handler = func(name string, args []string, input []byte) (string, error) {
		if name == "ip" {
			return "", errors.New("macvtap not available")
		}
		return "", nil
	}
	if err := RunVM(context.Background(), deps, *mod); err != nil {
		t.Fatalf("RunVM: %v", err)
	}
	joined := strings.Join(gotArgs, " ")
	if strings.Contains(joined, "media=cdrom") || strings.Contains(joined, "hai-live-haos") {
		t.Errorf("disk boot still attaches the installer ISO: %s", joined)
	}
	if argAfter(gotArgs, "-boot") != "order=c,menu=off" {
		t.Errorf("-boot = %q, want order=c,menu=off", argAfter(gotArgs, "-boot"))
	}
	if !strings.Contains(joined, "-drive file="+filepath.Join(stateDir, "disk.qcow2")+",if=virtio,format=qcow2") {
		t.Errorf("disk boot does not use disk.qcow2: %s", joined)
	}
	if strings.Contains(joined, "pflash") == false {
		t.Errorf("disk boot does not use the UEFI firmware: %s", joined)
	}

	// Without UEFI firmware an installed HAOS disk cannot boot.
	noFW := deps
	noFW.FindFirmware = func() (string, string, bool) { return "", "", false }
	if err := RunVM(context.Background(), noFW, *mod); err == nil || !strings.Contains(err.Error(), "UEFI firmware") {
		t.Errorf("RunVM without firmware error = %v, want UEFI firmware error", err)
	}

	// A missing disk is reported instead of booting a blank disk.
	if err := os.Remove(filepath.Join(stateDir, "disk.qcow2")); err != nil {
		t.Fatal(err)
	}
	if err := RunVM(context.Background(), deps, *mod); err == nil || !strings.Contains(err.Error(), "disk image is missing") {
		t.Errorf("RunVM with missing disk error = %v", err)
	}
}
