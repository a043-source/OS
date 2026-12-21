package updater

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestPlanDisk(t *testing.T) {
	const iso = int64(1023410176) // build-12 size
	plan, err := PlanDisk(32*GiB, 512, iso)
	if err != nil {
		t.Fatalf("PlanDisk 32 GiB: %v", err)
	}
	if plan.BiosStart != 1*MiB || plan.BiosSize != 1*MiB {
		t.Errorf("BIOS boot partition = %+v", plan)
	}
	if plan.ESPStart != ESPStart || plan.ESPSize != 512*MiB {
		t.Errorf("ESP = %+v", plan)
	}
	if plan.SlotStart != ESPStart+ESPBytes {
		t.Errorf("slot start = %d", plan.SlotStart)
	}
	if plan.SlotSize != 6*GiB {
		t.Errorf("slot size on 32 GiB disk = %d GiB, want 6", plan.SlotSize/GiB)
	}
	if plan.DataStart != plan.SlotStart+plan.SlotSize {
		t.Errorf("data start = %d", plan.DataStart)
	}
	if remaining := 32*GiB - plan.DataStart; remaining < MinDataBytes {
		t.Errorf("data partition too small: %d", remaining)
	}
	// Big disks get an 8 GiB slot partition.
	big, err := PlanDisk(64*GiB, 512, iso)
	if err != nil || big.SlotSize != 8*GiB {
		t.Errorf("64 GiB slot = %d, err=%v", big.SlotSize, err)
	}
	// 16 GiB is the minimum and must still work.
	small, err := PlanDisk(16*GiB, 512, iso)
	if err != nil {
		t.Fatalf("PlanDisk 16 GiB: %v", err)
	}
	if data := 16*GiB - small.DataStart; data < MinDataBytes {
		t.Errorf("16 GiB disk data partition = %d", data)
	}
	// 4K sectors produce the same byte layout with different sector numbers.
	plan4k, err := PlanDisk(32*GiB, 4096, iso)
	if err != nil {
		t.Fatalf("PlanDisk 4K: %v", err)
	}
	if plan4k.SlotStart != plan.SlotStart || plan4k.DataStart != plan.DataStart {
		t.Errorf("4K plan differs in bytes: %+v", plan4k)
	}
	if _, err := PlanDisk(8*GiB, 512, iso); err == nil || !strings.Contains(err.Error(), "too small") {
		t.Errorf("8 GiB disk error = %v, want too small", err)
	}
}

func TestPlanDiskScriptAndUUIDs(t *testing.T) {
	plan, err := PlanDisk(32*GiB, 512, 1023410176)
	if err != nil {
		t.Fatal(err)
	}
	plan, err = plan.WithUUIDs()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, id := range []string{plan.BiosUUID, plan.ESPUUID, plan.SlotUUID, plan.DataUUID} {
		if len(id) != 36 || strings.Count(id, "-") != 4 {
			t.Errorf("invalid UUID %q", id)
		}
		if seen[id] {
			t.Errorf("duplicate UUID %q", id)
		}
		seen[id] = true
	}
	// Assert the literal GPT type GUIDs: the BIOS boot GUID lets GRUB embed
	// core.img, so a wrong value would break grub-install on a real disk.
	if gptTypeBiosBoot != "21686148-6449-6E6F-744E-656564454649" {
		t.Errorf("BIOS boot partition type GUID = %s", gptTypeBiosBoot)
	}
	if gptTypeESP != "C12A7328-F81F-11D2-BA4B-00A0C93EC93B" {
		t.Errorf("EFI system partition type GUID = %s", gptTypeESP)
	}
	if gptTypeLinuxFS != "0FC63DAF-8483-4772-8E79-3D69D8477DE4" {
		t.Errorf("Linux filesystem partition type GUID = %s", gptTypeLinuxFS)
	}
	script := plan.Script()
	for _, want := range []string{
		"label: gpt",
		"type=21686148-6449-6E6F-744E-656564454649, name=\"oldpc2cloud-bios\"",
		"unit: sectors",
		"start=2048, size=2048, type=" + gptTypeBiosBoot + ", name=\"oldpc2cloud-bios\", uuid=" + plan.BiosUUID,
		"start=4096, size=1048576, type=" + gptTypeESP + ", name=\"oldpc2cloud-efi\", uuid=" + plan.ESPUUID,
		"start=1052672, size=" + "12582912" + ", type=" + gptTypeLinuxFS + ", name=\"oldpc2cloud-slot\", uuid=" + plan.SlotUUID,
		"name=\"oldpc2cloud-data\", uuid=" + plan.DataUUID,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("sfdisk script lacks %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "size=0") {
		t.Errorf("script contains zero size:\n%s", script)
	}
	if got := plan.SectorSize; got != 512 {
		t.Errorf("sector size = %d", got)
	}
}

func TestParseLsblkAndDiskEligibility(t *testing.T) {
	fixture := `{"blockdevices":[
		{"name":"sda","path":"/dev/sda","type":"disk","size":256060514304,"model":"TOSHIBA DT01ACA100","rm":false,"tran":"sata","log-sec":512,"mountpoints":[null],"children":[
			{"name":"sda1","path":"/dev/sda1","type":"part","size":1073741824,"label":"OLDPC2EFI","fstype":"vfat","mountpoints":["/run/live/medium"]},
			{"name":"sda2","path":"/dev/sda2","type":"part","size":10737418240,"label":"oldpc2slot","fstype":"ext4","mountpoints":[null]}
		]},
		{"name":"sdb","path":"/dev/sdb","type":"disk","size":16000000000,"rm":true,"tran":"usb","children":[
			{"name":"sdb1","path":"/dev/sdb1","type":"part","size":16000000000,"mountpoints":["/run/live/medium"]}
		]},
		{"name":"sdc","path":"/dev/sdc","type":"disk","size":32000000000,"rm":false,"tran":"sata","children":[
			{"name":"sdc1","path":"/dev/sdc1","type":"part","size":16000000000,"mountpoints":[null]}
		]}
	]}`
	disks, err := ParseLsblk([]byte(fixture))
	if err != nil {
		t.Fatalf("ParseLsblk: %v", err)
	}
	if len(disks) != 3 {
		t.Fatalf("disks = %d", len(disks))
	}
	sda, sdb, sdc := disks[0], disks[1], disks[2]
	if sda.Model != "TOSHIBA DT01ACA100" || sda.SectorSize() != 512 {
		t.Errorf("sda parsed wrong: %+v", sda)
	}
	if !sda.HostsLiveMedium() {
		t.Error("sda hosts the live medium")
	}
	if !sda.HasPartitionLabel("oldpc2slot") || sda.HasPartitionLabel("missing") {
		t.Error("HasPartitionLabel wrong for sda")
	}
	// InstallTargets excludes disks that host the live medium even when the
	// disk itself would be eligible (tested in service_test.go).
	if EligibleDisk(sdb) {
		t.Error("USB disk must not be eligible")
	}
	sdb.Children[0].Mountpoints = nil
	if EligibleDisk(sdb) {
		t.Error("removable disk must not be eligible")
	}
	if sdc.HostsLiveMedium() {
		t.Error("sdc does not host the live medium")
	}
	if !EligibleDisk(sdc) {
		t.Errorf("sdc (32 GB internal disk) must be eligible: %+v", sdc)
	}
	if sdc.SectorSize() != 512 {
		t.Errorf("default sector size = %d", sdc.SectorSize())
	}
	small := BlockDevice{Name: "sdd", Type: "disk", Size: 8 * GiB}
	if EligibleDisk(small) {
		t.Error("8 GiB disk must not be eligible")
	}
	for _, name := range []string{"loop0", "zram0", "sr0"} {
		d := BlockDevice{Name: name, Type: "disk", Size: 64 * GiB}
		if EligibleDisk(d) {
			t.Errorf("%s must not be eligible", name)
		}
	}
}

// truncatingRunner mimics sysrun.ExecRunner: Run collapses whitespace and cuts
// the output at 600 characters, RunRaw returns the full output. Structured
// parsers must use sysrun.RunRawOutput, otherwise long lsblk JSON is cut off.
type truncatingRunner struct {
	raw     string
	rawErr  error
	runUsed int
	rawUsed int
	calls   []string
}

func (r *truncatingRunner) Run(_ context.Context, name string, args ...string) (string, error) {
	r.runUsed++
	r.calls = append(r.calls, strings.TrimSpace(name+" "+strings.Join(args, " ")))
	text := strings.Join(strings.Fields(r.raw), " ")
	if len(text) > 600 {
		text = text[:597] + "..."
	}
	return strings.TrimSpace(text), r.rawErr
}

func (r *truncatingRunner) RunWithInput(ctx context.Context, _ []byte, name string, args ...string) (string, error) {
	return r.Run(ctx, name, args...)
}

func (r *truncatingRunner) LookPath(name string) (string, error) {
	return "/usr/bin/" + name, nil
}

func (r *truncatingRunner) RunRaw(_ context.Context, name string, args ...string) (string, error) {
	r.rawUsed++
	r.calls = append(r.calls, strings.TrimSpace(name+" "+strings.Join(args, " ")))
	return strings.TrimSpace(r.raw), r.rawErr
}

// longLsblkFixture is longer than the 600 character limit of Runner.Run.
const longLsblkFixture = `{"blockdevices":[
	{"name":"sda","kname":"sda","path":"/dev/sda","size":256060514304,"model":"TOSHIBA DT01ACA100","rm":false,"tran":"sata","type":"disk","label":null,"fstype":null,"mountpoints":[null],"partuuid":null,"log-sec":512,"children":[
		{"name":"sda1","kname":"sda1","path":"/dev/sda1","size":1073741824,"model":null,"rm":false,"tran":null,"type":"part","label":"OLDPC2EFI","fstype":"vfat","mountpoints":[null],"partuuid":"11111111-2222-4333-8444-555555555555","log-sec":512},
		{"name":"sda2","kname":"sda2","path":"/dev/sda2","size":10737418240,"model":null,"rm":false,"tran":null,"type":"part","label":"oldpc2slot","fstype":"ext4","mountpoints":[null],"partuuid":"66666666-7777-4888-8999-aaaaaaaaaaaa","log-sec":512}
	]},
	{"name":"sdb","kname":"sdb","path":"/dev/sdb","size":16000000000,"model":"USB DISK 3.0","rm":true,"tran":"usb","type":"disk","label":null,"fstype":null,"mountpoints":[null],"partuuid":null,"log-sec":512,"children":[
		{"name":"sdb1","kname":"sdb1","path":"/dev/sdb1","size":16000000000,"model":null,"rm":true,"tran":null,"type":"part","label":null,"fstype":"vfat","mountpoints":["/run/live/medium"],"partuuid":"bbbbbbbb-cccc-4ddd-8eee-ffffffffffff","log-sec":512}
	]}
]}`

func TestRealDiskOpsListDisksUsesRawOutput(t *testing.T) {
	flat := strings.Join(strings.Fields(longLsblkFixture), " ")
	if len(flat) <= 600 {
		t.Fatalf("fixture length = %d, must be longer than the 600 character Run limit", len(flat))
	}
	r := &truncatingRunner{raw: longLsblkFixture}
	disks, err := NewRealDiskOps(r).ListDisks(context.Background())
	if err != nil {
		t.Fatalf("ListDisks with long lsblk output: %v", err)
	}
	if len(disks) != 2 {
		t.Fatalf("disks = %d, want 2", len(disks))
	}
	if disks[0].Name != "sda" || disks[0].Size != 256060514304 || disks[0].SectorSize() != 512 {
		t.Errorf("sda parsed wrong: %+v", disks[0])
	}
	if len(disks[0].Children) != 2 || disks[0].Children[1].Label != "oldpc2slot" {
		t.Errorf("sda children parsed wrong: %+v", disks[0].Children)
	}
	if disks[1].Name != "sdb" || !disks[1].Removable || disks[1].Tran != "usb" || len(disks[1].Children) != 1 {
		t.Errorf("sdb parsed wrong: %+v", disks[1])
	}
	if len(disks[0].Children[1].Mountpoints) != 1 {
		t.Errorf("sda2 mountpoints = %v", disks[0].Children[1].Mountpoints)
	}
	if r.rawUsed != 1 || r.runUsed != 0 {
		t.Errorf("ListDisks called RunRaw %d times and Run %d times, want 1 and 0", r.rawUsed, r.runUsed)
	}
}

// longUnmountFixture lists the mounted partition after more than 600
// characters of other partitions.
func longUnmountFixture() string {
	var b strings.Builder
	b.WriteString(`{"blockdevices":[{"name":"sda","path":"/dev/sda","type":"disk","children":[`)
	for i := 0; i < 12; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"name":"sda%d","path":"/dev/sda%d","type":"part","label":"unused-partition","fstype":"ext4","mountpoints":[null]}`, i+2, i+2)
	}
	b.WriteString(`,{"name":"sda1","path":"/dev/sda1","type":"part","label":"oldpc2data","fstype":"ext4","mountpoints":["/mnt/old-data"]}]}]}`)
	return b.String()
}

func TestUnmountDiskPartitionsUsesRawOutput(t *testing.T) {
	fixture := longUnmountFixture()
	if len(strings.Join(strings.Fields(fixture), " ")) <= 600 {
		t.Fatalf("fixture must be longer than the 600 character Run limit")
	}
	r := &truncatingRunner{raw: fixture}
	if err := NewRealDiskOps(r).unmountDiskPartitions(context.Background(), "/dev/sda"); err != nil {
		t.Fatalf("unmountDiskPartitions: %v", err)
	}
	if r.rawUsed != 1 {
		t.Errorf("lsblk called with RunRaw %d times, want 1", r.rawUsed)
	}
	found := false
	for _, c := range r.calls {
		if c == "umount /mnt/old-data" {
			found = true
		}
	}
	if !found {
		t.Errorf("umount of the mounted partition was not called; calls = %v", r.calls)
	}
}

func TestUnmountDiskPartitionsReportsListFailure(t *testing.T) {
	r := &truncatingRunner{rawErr: fmt.Errorf("lsblk failed")}
	err := NewRealDiskOps(r).unmountDiskPartitions(context.Background(), "/dev/sda")
	if err == nil || !strings.Contains(err.Error(), "check mounted partitions of /dev/sda") {
		t.Fatalf("error = %v, want lsblk failure to stop PrepareDisk", err)
	}
}

func TestUnmountDiskPartitionsReportsBusyPartition(t *testing.T) {
	r := &truncatingRunner{raw: longUnmountFixture(), rawErr: nil}
	busy := &busyUmountRunner{truncatingRunner: r}
	err := NewRealDiskOps(busy).unmountDiskPartitions(context.Background(), "/dev/sda")
	if err == nil || !strings.Contains(err.Error(), "/dev/sda1 is in use (/mnt/old-data)") {
		t.Fatalf("error = %v, want busy partition message", err)
	}
}

// busyUmountRunner fails every umount command.
type busyUmountRunner struct {
	*truncatingRunner
}

func (r *busyUmountRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	if name == "umount" {
		r.calls = append(r.calls, strings.TrimSpace(name+" "+strings.Join(args, " ")))
		return "", fmt.Errorf("target is busy")
	}
	return r.truncatingRunner.Run(ctx, name, args...)
}
