package updater

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGrubEnvRoundTripAndFileUpdate(t *testing.T) {
	env := GrubEnv{}
	empty := ""
	env["new_slot"] = "b"
	env["new_booted"] = "1"
	env["ok_slot"] = "a"
	env["empty"] = empty
	data, err := EncodeGrubEnv(env)
	if err != nil {
		t.Fatalf("EncodeGrubEnv: %v", err)
	}
	if len(data) != 1024 {
		t.Fatalf("block size = %d, want 1024", len(data))
	}
	if !bytes.HasPrefix(data, []byte(grubEnvSignature)) {
		t.Fatalf("missing GRUB signature")
	}
	if !bytes.HasSuffix(data, []byte("####")) {
		t.Fatalf("block is not padded with #")
	}
	parsed, err := ParseGrubEnv(data)
	if err != nil {
		t.Fatalf("ParseGrubEnv: %v", err)
	}
	if parsed["new_slot"] != "b" || parsed["new_booted"] != "1" || parsed["ok_slot"] != "a" || parsed["empty"] != "" {
		t.Errorf("parsed = %+v", parsed)
	}
	if _, err := ParseGrubEnv([]byte("garbage")); err == nil {
		t.Error("garbage accepted as GRUB environment")
	}

	path := filepath.Join(t.TempDir(), "grub", "grubenv")
	newSlot, okSlot := "b", "a"
	if err := UpdateGrubEnv(path, map[string]*string{"new_slot": &newSlot, "ok_slot": &okSlot}); err != nil {
		t.Fatalf("UpdateGrubEnv: %v", err)
	}
	if err := UpdateGrubEnv(path, map[string]*string{"new_slot": nil}); err != nil {
		t.Fatalf("UpdateGrubEnv delete: %v", err)
	}
	raw, _ := os.ReadFile(path)
	got, err := ParseGrubEnv(raw)
	if err != nil {
		t.Fatalf("parse written env: %v", err)
	}
	if _, exists := got["new_slot"]; exists {
		t.Errorf("new_slot was not removed: %+v", got)
	}
	if got["ok_slot"] != "a" {
		t.Errorf("ok_slot = %q", got["ok_slot"])
	}
}

func TestRenderGrubConfigTwoSlots(t *testing.T) {
	slots := map[string]SlotMeta{
		"a": {Tag: "build-12"},
		"b": {Tag: "build-13"},
	}
	cfg := RenderGrubConfig(slots, "b")
	for _, want := range []string{
		"search --label --set=root oldpc2slot",
		"load_env",
		`if [ "${new_slot}" = "b" ]; then`,
		`if [ "${new_booted}" = "1" ]; then`,
		"set default=0",
		"set default=1",
		`elif [ "${ok_slot}" = "b" ]; then`,
		"set fallback=0",
		"menuentry \"OldPC2Cloud build-12 (slot a)\" --id oldpc2cloud-a",
		"menuentry \"OldPC2Cloud build-13 (slot b)\" --id oldpc2cloud-b",
		"linux /oldpc2cloud/slots/a/vmlinuz boot=live",
		"linux /oldpc2cloud/slots/b/vmlinuz boot=live",
		"oldpc2cloud.slot=a",
		"oldpc2cloud.slot=b",
		"persistence-label=oldpc2data",
		"live-media=/dev/disk/by-label/oldpc2slot",
		"live-media-path=oldpc2cloud/slots/b",
		"initrd /oldpc2cloud/slots/a/initrd.img",
		"initrd /oldpc2cloud/slots/b/initrd.img",
		"set new_booted=1",
		"save_env new_booted",
		`set ok_slot="a"`,
		"save_env new_slot new_booted ok_slot",
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("grub.cfg does not contain %q\n%s", want, cfg)
		}
	}
	// Pending slot b must be the default while new_booted is not set; the
	// fallback branch (new_booted=1) must select slot a (index 0).
	if !strings.Contains(cfg, "if [ \"${new_booted}\" = \"1\" ]; then\n        set default=0\n    else\n        set default=1\n    fi") {
		t.Errorf("pending/fallback default logic is wrong:\n%s", cfg)
	}
	if strings.Contains(cfg, "oldpc2cloud.slot="+"a oldpc2cloud.slot="+"b") {
		t.Error("unexpected duplicated slot args")
	}
}

func TestRenderGrubConfigSingleSlot(t *testing.T) {
	cfg := RenderGrubConfig(map[string]SlotMeta{"a": {Tag: "build-12"}}, "")
	if !strings.Contains(cfg, "set default=0") {
		t.Errorf("single slot config lacks default:\n%s", cfg)
	}
	if strings.Contains(cfg, "load_env") || strings.Contains(cfg, "oldpc2cloud-b") {
		t.Errorf("single slot config must not reference slot b or env:\n%s", cfg)
	}
	if !strings.Contains(cfg, `menuentry "OldPC2Cloud build-12 (slot a)" --id oldpc2cloud-a`) {
		t.Errorf("menuentry missing:\n%s", cfg)
	}
	// Without a pending slot the entry must not enable the boot counter.
	if strings.Contains(cfg, "set new_booted=1") && !strings.Contains(cfg, `if [ "${new_slot}" = "a" ]`) {
		t.Errorf("boot counter without pending guard:\n%s", cfg)
	}
	// A tag with a double quote must not break the menuentry line.
	cfg2 := RenderGrubConfig(map[string]SlotMeta{"a": {Tag: `x"y`}}, "")
	if strings.Contains(cfg2, `menuentry "OldPC2Cloud x"y`) {
		t.Errorf("quote in tag broke menuentry:\n%s", cfg2)
	}
}

func TestSlotKernelArgsAndCmdline(t *testing.T) {
	args := SlotKernelArgs("b")
	for _, want := range []string{
		"boot=live", "persistence", "persistence-label=oldpc2data",
		"live-media=/dev/disk/by-label/oldpc2slot",
		"live-media-path=oldpc2cloud/slots/b",
		"oldpc2cloud.slot=b",
		"console=tty1",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("SlotKernelArgs lacks %q: %s", want, args)
		}
	}
	cmdline := "BOOT_IMAGE=/boot/vmlinuz root=/dev/ram0 boot=live quiet oldpc2cloud.slot=a panic=10"
	if got := CmdlineParam(cmdline, "oldpc2cloud.slot"); got != "a" {
		t.Errorf("CmdlineParam = %q, want a", got)
	}
	if got := CmdlineParam("boot=live quiet", "oldpc2cloud.slot"); got != "" {
		t.Errorf("CmdlineParam without slot = %q, want empty", got)
	}
	if OtherSlot("a") != "b" || OtherSlot("b") != "a" {
		t.Error("OtherSlot is wrong")
	}
}
