package updater

import (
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
	script := plan.Script()
	for _, want := range []string{
		"label: gpt",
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
