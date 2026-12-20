package updater

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"oldpc2cloud/internal/fileutil"
)

// Partition labels and GPT names of an OldPC2Cloud installation.
const (
	SlotPartitionLabel = "oldpc2slot"
	DataPartitionLabel = "oldpc2data"
	EFIPartitionLabel  = "OLDPC2EFI"

	slotDirName     = "oldpc2cloud"
	slotsSubDir     = "slots"
	slotKernelName  = "vmlinuz"
	slotInitrdName  = "initrd.img"
	slotSquashName  = "filesystem.squashfs"
	slotMetaName    = "slot.json"
	persistenceConf = "/ union\n"
)

// Slots of the A/B system.
const (
	SlotA = "a"
	SlotB = "b"
)

// SlotKernelArgs is the kernel command line of an installed slot. live-boot
// reads the squashfs from the slot partition and keeps user data on the
// persistence partition labelled oldpc2data.
func SlotKernelArgs(slot string) string {
	return "boot=live quiet loglevel=3 splash console=tty1 live-config.nocomponents noautologin persistence" +
		" persistence-label=" + DataPartitionLabel +
		" live-media=/dev/disk/by-label/" + SlotPartitionLabel +
		" live-media-path=" + SlotDirRel(slot) +
		" oldpc2cloud.slot=" + slot +
		" panic=10"
}

// SlotDirRel returns the slot directory relative to the slot partition root.
func SlotDirRel(slot string) string {
	return slotDirName + "/" + slotsSubDir + "/" + slot
}

// SlotDir returns the absolute slot directory below slotRoot (the mounted
// slot partition).
func SlotDir(slotRoot, slot string) string {
	return slotRoot + "/" + SlotDirRel(slot)
}

// OtherSlot returns the other slot of the A/B system.
func OtherSlot(slot string) string {
	if slot == SlotB {
		return SlotA
	}
	return SlotB
}

// CmdlineParam returns the value of key in a kernel command line, or "".
func CmdlineParam(cmdline, key string) string {
	prefix := key + "="
	for _, field := range strings.Fields(cmdline) {
		if strings.HasPrefix(field, prefix) {
			return strings.Trim(strings.TrimPrefix(field, prefix), `"'`)
		}
	}
	return ""
}

// SlotMeta describes the contents of one installed slot.
type SlotMeta struct {
	Tag       string `json:"tag"`
	Name      string `json:"name,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	Size      int64  `json:"size,omitempty"`
	Kernel    int64  `json:"kernel_size,omitempty"`
	Initrd    int64  `json:"initrd_size,omitempty"`
	SquashFS  int64  `json:"squashfs_size,omitempty"`
	AppliedAt string `json:"applied_at,omitempty"`
}

// DisplayTag returns the tag shown in menus and GRUB entries.
func (m SlotMeta) DisplayTag() string {
	if tag := strings.TrimSpace(m.Tag); tag != "" {
		return tag
	}
	return "installed"
}

// InstallInfo is stored on the persistence partition and records the layout
// of the installation.
type InstallInfo struct {
	Version           int       `json:"version"`
	Disk              string    `json:"disk,omitempty"`
	DiskModel         string    `json:"disk_model,omitempty"`
	DiskSize          uint64    `json:"disk_size,omitempty"`
	ESPPartitionUUID  string    `json:"efi_partition_uuid,omitempty"`
	SlotPartitionUUID string    `json:"slot_partition_uuid,omitempty"`
	DataPartitionUUID string    `json:"data_partition_uuid,omitempty"`
	SlotA             *SlotMeta `json:"slot_a,omitempty"`
	SlotB             *SlotMeta `json:"slot_b,omitempty"`
	InstalledAt       string    `json:"installed_at,omitempty"`
	UpdatedAt         string    `json:"updated_at,omitempty"`
}

// ReleaseInfo is the build information staged at /usr/share/oldpc2cloud/release.json.
type ReleaseInfo struct {
	Tag        string `json:"tag"`
	Commit     string `json:"commit,omitempty"`
	AppVersion string `json:"app_version,omitempty"`
	BuiltAt    string `json:"built_at,omitempty"`
}

// ---- GRUB environment block ----

const (
	grubEnvSize      = 1024
	grubEnvSignature = "# GRUB Environment Block\n"
)

// GrubEnv is the parsed content of a GRUB grubenv file.
type GrubEnv map[string]string

// ParseGrubEnv parses a GRUB environment block.
func ParseGrubEnv(data []byte) (GrubEnv, error) {
	if !bytes.HasPrefix(data, []byte(grubEnvSignature)) {
		return nil, errors.New("not a GRUB environment block")
	}
	env := GrubEnv{}
	rest := data[len(grubEnvSignature):]
	for len(rest) > 0 {
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			break
		}
		line := string(rest[:i])
		rest = rest[i+1:]
		if line == "" || strings.HasPrefix(line, "#") {
			break
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || key == "" {
			continue
		}
		env[key] = unescapeEnvValue(value)
	}
	return env, nil
}

// EncodeGrubEnv renders env as a 1024 byte GRUB environment block.
func EncodeGrubEnv(env GrubEnv) ([]byte, error) {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b bytes.Buffer
	b.WriteString(grubEnvSignature)
	for _, k := range keys {
		if k == "" || strings.ContainsAny(k, "=\n") {
			return nil, fmt.Errorf("invalid GRUB environment variable %q", k)
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(escapeEnvValue(env[k]))
		b.WriteByte('\n')
		if b.Len() > grubEnvSize {
			return nil, errors.New("GRUB environment block is too large")
		}
	}
	for b.Len() < grubEnvSize {
		b.WriteByte('#')
	}
	return b.Bytes(), nil
}

func escapeEnvValue(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	return strings.ReplaceAll(v, "\n", `\n`)
}

func unescapeEnvValue(v string) string {
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		if v[i] == '\\' && i+1 < len(v) {
			i++
			if v[i] == 'n' {
				b.WriteByte('\n')
			} else {
				b.WriteByte(v[i])
			}
			continue
		}
		b.WriteByte(v[i])
	}
	return b.String()
}

// UpdateGrubEnv reads the grubenv file at path (a missing file starts empty)
// and applies updates: a nil value removes the variable. The result is written
// back atomically.
func UpdateGrubEnv(path string, updates map[string]*string) error {
	env := GrubEnv{}
	if data, err := os.ReadFile(path); err == nil {
		parsed, perr := ParseGrubEnv(data)
		if perr != nil {
			return fmt.Errorf("%s: %w", path, perr)
		}
		env = parsed
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", path, err)
	}
	for k, v := range updates {
		if v == nil {
			delete(env, k)
		} else {
			env[k] = *v
		}
	}
	data, err := EncodeGrubEnv(env)
	if err != nil {
		return err
	}
	if err := fileutil.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// ---- GRUB configuration ----

// RenderGrubConfig generates the grub.cfg of the installed system.
//
// slots holds the installed slots; pending, when not empty, is the slot that
// was just written and must be tried first. GRUB boots the pending slot,
// saves new_booted=1 in grubenv and updates the app after the start
// (commitBoot). If the pending slot does not reach that point, the next boot
// sees new_booted=1 and falls back to the previous slot.
func RenderGrubConfig(slots map[string]SlotMeta, pending string) string {
	order := make([]string, 0, 2)
	for _, slot := range []string{SlotA, SlotB} {
		if _, ok := slots[slot]; ok {
			order = append(order, slot)
		}
	}
	indexOf := func(slot string) int {
		for i, s := range order {
			if s == slot {
				return i
			}
		}
		return -1
	}
	var b strings.Builder
	b.WriteString("# Managed by OldPC2Cloud. Manual changes are overwritten by the updater.\n")
	b.WriteString("insmod part_gpt\n")
	b.WriteString("insmod ext2\n")
	b.WriteString("insmod search_label\n")
	b.WriteString("insmod test\n")
	b.WriteString("insmod loadenv\n")
	b.WriteString("set timeout=0\n")
	b.WriteString("set timeout_style=hidden\n")
	b.WriteString("search --label --set=root " + SlotPartitionLabel + "\n")

	hasPending := pending != "" && indexOf(pending) >= 0
	hasOther := hasPending && len(order) == 2
	switch {
	case hasOther:
		other := OtherSlot(pending)
		pi, oi := indexOf(pending), indexOf(other)
		b.WriteString("load_env\n")
		fmt.Fprintf(&b, "set fallback=%d\n", oi)
		fmt.Fprintf(&b, "if [ \"${new_slot}\" = \"%s\" ]; then\n", pending)
		fmt.Fprintf(&b, "    if [ \"${new_booted}\" = \"1\" ]; then\n        set default=%d\n    else\n        set default=%d\n    fi\n", oi, pi)
		fmt.Fprintf(&b, "elif [ \"${ok_slot}\" = \"%s\" ]; then\n    set default=%d\nelse\n    set default=%d\nfi\n", pending, pi, oi)
	case hasPending:
		b.WriteString("load_env\n")
		fmt.Fprintf(&b, "if [ \"${new_slot}\" = \"%s\" ]; then\n    set default=%d\nelse\n    set default=0\nfi\n", pending, indexOf(pending))
	default:
		b.WriteString("set default=0\n")
	}

	for _, slot := range order {
		meta := slots[slot]
		title := fmt.Sprintf("OldPC2Cloud %s (slot %s)", strings.ReplaceAll(meta.DisplayTag(), `"`, "'"), slot)
		fmt.Fprintf(&b, "\nmenuentry %q --id oldpc2cloud-%s {\n", title, slot)
		// A slot that was just written is marked as booted before the kernel
		// starts. Booting any other slot while that mark is present means the
		// new slot failed: make this slot the confirmed one again.
		fmt.Fprintf(&b, "    if [ \"${new_slot}\" = \"%s\" ]; then\n", slot)
		b.WriteString("        if [ \"${new_booted}\" != \"1\" ]; then\n            set new_booted=1\n            save_env new_booted\n        fi\n")
		fmt.Fprintf(&b, "    elif [ \"${new_booted}\" = \"1\" ]; then\n        set new_slot=\"\"\n        set new_booted=\"\"\n        set ok_slot=\"%s\"\n        save_env new_slot new_booted ok_slot\n    fi\n", slot)
		fmt.Fprintf(&b, "    linux /%s/%s %s\n", SlotDirRel(slot), slotKernelName, SlotKernelArgs(slot))
		fmt.Fprintf(&b, "    initrd /%s/%s\n", SlotDirRel(slot), slotInitrdName)
		b.WriteString("}\n")
	}
	return b.String()
}
