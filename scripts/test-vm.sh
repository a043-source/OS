#!/usr/bin/env bash
# test-vm.sh - boot the OldPC2Cloud ISO in a real QEMU virtual machine.
#
# Defaults are chosen to resemble an old desktop PC: legacy BIOS, 1 GiB RAM,
# 2 vCPUs, standard VGA console and a wired e1000 NIC on QEMU user networking.
# Use --uefi to exercise the UEFI boot path (requires OVMF).

set -Eeuo pipefail

REPO_ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
readonly REPO_ROOT
readonly DEFAULT_ISO="$REPO_ROOT/dist/oldpc2cloud.iso"

QEMU="${QEMU:-qemu-system-x86_64}"
FIRMWARE="bios"
MEM_MIB=1024
CPUS=2
DISPLAY_MODE="auto"
USE_KVM=1
USE_NETWORK=1
ISO_ARG=""
FIRMWARE_SET=0

usage() {
	cat <<'EOF'
Boot the OldPC2Cloud ISO in QEMU (real virtual machine, not an emulation of the app).

Usage:
  scripts/test-vm.sh [options] [path/to/oldpc2cloud.iso]

Options:
  --uefi              Boot with UEFI firmware (OVMF) instead of legacy BIOS.
  --bios              Boot with legacy BIOS (default; best match for old PCs).
  --mem MiB           Guest RAM in MiB (default: 1024; try 2048 if tight).
  --cpus N            Number of vCPUs (default: 2).
  --display MODE      auto (default), gtk, sdl, curses or none.
                      auto uses a QEMU window when DISPLAY/WAYLAND_DISPLAY is
                      set, curses in an interactive terminal, otherwise none.
  --no-kvm            Disable KVM acceleration and use software emulation (TCG).
  --no-network        Do not attach QEMU user-mode networking (e1000 NIC).
  -h, --help          Show this help.

Environment:
  QEMU                QEMU binary (default: qemu-system-x86_64)
  OVMF_CODE, OVMF_VARS Paths to OVMF firmware files for --uefi.

Notes:
  - The ISO is attached as a CD-ROM and the VM boots from it (-boot d).
  - QEMU user networking provides a wired e1000 NIC with DHCP/NAT, so Ethernet
    onboarding can be tested. Wi-Fi hardware is not emulated by this script.
  - UEFI mode needs the 'ovmf' package (Debian/Ubuntu: apt-get install ovmf).
EOF
}

die() {
	printf 'ERROR: %s\n' "$*" >&2
	exit 1
}

while (($# > 0)); do
	case "$1" in
	--uefi | --bios)
		fw="${1#--}"
		if ((FIRMWARE_SET == 1)) && [[ "$FIRMWARE" != "$fw" ]]; then
			die "--uefi and --bios cannot be combined"
		fi
		FIRMWARE="$fw"
		FIRMWARE_SET=1
		shift
		;;
	--mem)
		if (($# < 2)) || [[ ! "$2" =~ ^[0-9]+$ ]]; then
			die "--mem needs a value in MiB"
		fi
		MEM_MIB="$2"
		shift 2
		;;
	--cpus)
		if (($# < 2)) || [[ ! "$2" =~ ^[0-9]+$ ]]; then
			die "--cpus needs a positive integer"
		fi
		CPUS="$2"
		shift 2
		;;
	--display)
		(($# >= 2)) || die "--display needs a mode: auto, gtk, sdl, curses or none"
		DISPLAY_MODE="$2"
		shift 2
		;;
	--no-kvm)
		USE_KVM=0
		shift
		;;
	--no-network)
		USE_NETWORK=0
		shift
		;;
	-h | --help)
		usage
		exit 0
		;;
	--)
		shift
		while (($# > 0)); do
			[[ -z "$ISO_ARG" ]] || die "only one ISO path may be given"
			ISO_ARG="$1"
			shift
		done
		;;
	-*)
		die "unknown option: $1 (use --help)"
		;;
	*)
		[[ -z "$ISO_ARG" ]] || die "only one ISO path may be given"
		ISO_ARG="$1"
		shift
		;;
	esac
done

case "$FIRMWARE" in
bios | uefi) ;;
*) die "internal error: invalid firmware mode '$FIRMWARE'" ;;
esac
case "$DISPLAY_MODE" in
auto | gtk | sdl | curses | none) ;;
*) die "invalid --display mode '$DISPLAY_MODE' (use auto, gtk, sdl, curses or none)" ;;
esac
if ((MEM_MIB < 512)); then
	die "--mem must be at least 512 MiB"
fi
if ((CPUS < 1 || CPUS > 64)); then
	die "--cpus must be between 1 and 64"
fi

if ! command -v "$QEMU" >/dev/null 2>&1; then
	die "QEMU not found ('$QEMU'). Install it first, e.g.: sudo apt-get install qemu-system-x86"
fi
QEMU_BIN="$(command -v "$QEMU")"

ISO="${ISO_ARG:-$DEFAULT_ISO}"
if [[ ! -f "$ISO" ]]; then
	die "ISO not found: $ISO
Build it first with 'sudo ./build-iso.sh' (output: dist/oldpc2cloud.iso), or pass the ISO path as an argument."
fi
if [[ ! -s "$ISO" ]]; then
	die "ISO is empty: $ISO"
fi
ISO="$(cd -- "$(dirname -- "$ISO")" && printf '%s/%s\n' "$(pwd)" "$(basename -- "$ISO")")"

TMP_FILES=()
# shellcheck disable=SC2317 # invoked by the EXIT trap
cleanup() {
	if ((${#TMP_FILES[@]} > 0)); then
		rm -f -- "${TMP_FILES[@]}" 2>/dev/null || true
	fi
}
trap cleanup EXIT

QEMU_EXTRA=()
ACCEL_DESC=""

# ---------------------------------------------------------------------------
# CPU acceleration
# ---------------------------------------------------------------------------
if ((USE_KVM == 1)) && [[ -r /dev/kvm && -w /dev/kvm ]]; then
	QEMU_EXTRA+=(-enable-kvm -cpu host)
	ACCEL_DESC="KVM (hardware acceleration)"
else
	QEMU_EXTRA+=(-cpu qemu64)
	if ((USE_KVM == 1)); then
		ACCEL_DESC="TCG (software emulation; /dev/kvm is not accessible, this is slower)"
	else
		ACCEL_DESC="TCG (software emulation, requested with --no-kvm)"
	fi
fi

# ---------------------------------------------------------------------------
# Firmware (legacy BIOS or UEFI/OVMF)
# ---------------------------------------------------------------------------
FIRMWARE_DESC="legacy BIOS (SeaBIOS)"
if [[ "$FIRMWARE" == "uefi" ]]; then
	uefi_code="${OVMF_CODE:-}"
	uefi_vars="${OVMF_VARS:-}"
	if [[ -z "$uefi_code" || -z "$uefi_vars" ]]; then
		for fw_dir in /usr/share/OVMF /usr/share/ovmf /usr/share/edk2/ovmf /usr/share/edk2/x64 /usr/share/qemu; do
			for pair in \
				"OVMF_CODE_4M.fd:OVMF_VARS_4M.fd" \
				"OVMF_CODE.fd:OVMF_VARS.fd" \
				"ovmf_code_4m.fd:ovmf_vars_4m.fd" \
				"ovmf_code.fd:ovmf_vars.fd"; do
				candidate_code="${fw_dir}/${pair%%:*}"
				candidate_vars="${fw_dir}/${pair#*:}"
				if [[ -f "$candidate_code" && -f "$candidate_vars" ]]; then
					uefi_code="$candidate_code"
					uefi_vars="$candidate_vars"
					break 2
				fi
			done
		done
	fi

	if [[ -n "$uefi_code" && -n "$uefi_vars" && -f "$uefi_code" && -f "$uefi_vars" ]]; then
		# Never write to the system OVMF vars template: use a private copy.
		vars_copy="$(mktemp "${TMPDIR:-/tmp}/oldpc2cloud-OVMF_VARS.XXXXXX")"
		cp -- "$uefi_vars" "$vars_copy"
		TMP_FILES+=("$vars_copy")
		QEMU_EXTRA+=(
			-drive "if=pflash,format=raw,readonly=on,file=$uefi_code"
			-drive "if=pflash,format=raw,file=$vars_copy"
		)
		FIRMWARE_DESC="UEFI (OVMF: $uefi_code)"
	else
		# Some distributions ship a single combined OVMF.fd; it can be used with -bios.
		uefi_combined="${OVMF_COMBINED:-}"
		if [[ -z "$uefi_combined" ]]; then
			for candidate in \
				/usr/share/ovmf/OVMF.fd \
				/usr/share/OVMF/OVMF.fd \
				/usr/share/edk2/ovmf/OVMF.fd \
				/usr/share/qemu/OVMF.fd; do
				if [[ -f "$candidate" ]]; then
					uefi_combined="$candidate"
					break
				fi
			done
		fi
		if [[ -n "$uefi_combined" && -f "$uefi_combined" ]]; then
			QEMU_EXTRA+=(-bios "$uefi_combined")
			FIRMWARE_DESC="UEFI (combined OVMF image: $uefi_combined)"
		else
			die "UEFI boot requested, but OVMF firmware was not found. Install the 'ovmf' package, or set OVMF_CODE and OVMF_VARS (or OVMF_COMBINED)."
		fi
	fi
fi

# ---------------------------------------------------------------------------
# Display
# ---------------------------------------------------------------------------
DISPLAY_DESC=""
case "$DISPLAY_MODE" in
auto)
	if [[ -n "${DISPLAY:-}" || -n "${WAYLAND_DISPLAY:-}" ]]; then
		DISPLAY_DESC="QEMU default graphical backend (DISPLAY/WAYLAND_DISPLAY is set)"
	elif [[ -t 0 && -t 1 ]]; then
		QEMU_EXTRA+=(-display curses)
		DISPLAY_DESC="curses (in this terminal)"
	else
		QEMU_EXTRA+=(-display none)
		DISPLAY_DESC="none (headless; no visible display output)"
	fi
	;;
*)
	QEMU_EXTRA+=(-display "$DISPLAY_MODE")
	DISPLAY_DESC="$DISPLAY_MODE"
	;;
esac

# ---------------------------------------------------------------------------
# QEMU command
# ---------------------------------------------------------------------------
QEMU_ARGS=(
	-name "OldPC2Cloud Test VM"
	-machine pc
	-m "$MEM_MIB"
	-smp "$CPUS"
	-boot d
	-cdrom "$ISO"
	-vga std
)
if ((USE_NETWORK == 1)); then
	QEMU_ARGS+=(-netdev "user,id=oldpcnet0" -device "e1000,netdev=oldpcnet0")
	NETWORK_DESC="QEMU user-mode networking (wired e1000 NIC, NAT + DHCP)"
else
	NETWORK_DESC="disabled (--no-network)"
fi

printf '\nOldPC2Cloud QEMU test VM\n'
printf '  ISO:          %s\n' "$ISO"
printf '  Firmware:     %s\n' "$FIRMWARE_DESC"
printf '  Acceleration: %s\n' "$ACCEL_DESC"
printf '  Resources:    %s MiB RAM, %s vCPU(s)\n' "$MEM_MIB" "$CPUS"
printf '  Display:      %s\n' "$DISPLAY_DESC"
printf '  Network:      %s\n' "$NETWORK_DESC"
printf '  Boot device:  CD-ROM (the attached ISO)\n'
printf '  Command:      '
printf '%q ' "$QEMU_BIN" "${QEMU_ARGS[@]}" "${QEMU_EXTRA[@]}"
printf '\n\n'
printf 'Close the QEMU window, or use Restart/Shutdown inside OldPC2Cloud, to stop the VM.\n'
if [[ "$DISPLAY_MODE" == "curses" ]]; then
	printf 'Curses display: press Ctrl+Alt+2 for the QEMU monitor and type "quit" to exit.\n'
elif [[ "$DISPLAY_MODE" == "auto" && -z "${DISPLAY:-}" && -z "${WAYLAND_DISPLAY:-}" && ! (-t 0 && -t 1) ]]; then
	printf 'No graphical display detected: this QEMU instance runs headless. Stop it with Ctrl+C.\n'
fi
printf '\n'

set +e
"$QEMU_BIN" "${QEMU_ARGS[@]}" "${QEMU_EXTRA[@]}"
status=$?
set -e
exit "$status"
