#!/usr/bin/env bash
# build-iso.sh - build the bootable OldPC2Cloud Debian Live ISO.
#
# This script really runs Debian Live Build (lb config + lb build). It does not
# create a source-only archive or a fake image. Run it as root on an x86_64
# Debian/Ubuntu host with live-build installed:
#
#   sudo ./build-iso.sh
#   sudo ./build-iso.sh --check          # check dependencies/inputs only
#   sudo ./build-iso.sh --install-deps   # apt-get install host packages first
#   sudo ./build-iso.sh --clean          # remove build/live-work and outputs
#   sudo ./build-iso.sh --stage app      # run one build stage (see --help)
#
# On Windows without WSL, run the same build in a Debian container (needs
# Docker Desktop with a Linux container engine):
#
#   docker build -t oldpc2cloud-builder .
#   docker run --rm --privileged -v "${PWD}:/src" oldpc2cloud-builder
#
# Result: dist/oldpc2cloud.iso (hybrid BIOS + UEFI ISO 9660 image).

set -Eeuo pipefail

# ---------------------------------------------------------------------------
# Paths and configurable defaults
# ---------------------------------------------------------------------------
REPO_ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly REPO_ROOT
readonly BUILD_DIR="$REPO_ROOT/build"
readonly WORK_DIR="$BUILD_DIR/live-work"
readonly TEMPLATE_DIR="$BUILD_DIR/live-build"
readonly APP_BIN="$BUILD_DIR/oldpc2cloud"
readonly BUILD_LOG="$BUILD_DIR/iso-build.log"
readonly DIST_DIR="$REPO_ROOT/dist"
readonly DIST_ISO="$DIST_DIR/oldpc2cloud.iso"
readonly DIST_SUM="$DIST_ISO.sha256"

# Override any of these from the environment or the matching CLI flag.
DEBIAN_RELEASE="${DEBIAN_RELEASE:-trixie}"
DEBIAN_MIRROR="${DEBIAN_MIRROR:-http://deb.debian.org/debian/}"
DEBIAN_SECURITY_MIRROR="${DEBIAN_SECURITY_MIRROR:-http://deb.debian.org/debian-security/}"
EXTRA_PACKAGES="${EXTRA_PACKAGES:-}"
APP_VERSION="${APP_VERSION:-0.1.0}"
# Release tag and commit of this build. They are written to
# /usr/share/oldpc2cloud/release.json, which the Updates app compares with the
# newest GitHub Release. CI sets RELEASE_TAG=build-<run number>.
RELEASE_TAG="${RELEASE_TAG:-local}"
RELEASE_COMMIT="${RELEASE_COMMIT:-}"
GO_BIN="${GO:-go}"
KEEP_WORK="${KEEP_WORK:-0}"

# Host packages needed to run live-build. Go is handled separately because the
# distro package can be older than the Go version required by go.mod.
HOST_APT_PACKAGES=(
	live-build
	debootstrap
	xorriso
	squashfs-tools
	mtools
	dosfstools
	syslinux-common
	isolinux
	syslinux-utils
	grub-common
	grub-pc-bin
	grub-efi-amd64-bin
	debian-archive-keyring
	ca-certificates
	file
	wget
	xz-utils
	cpio
	gzip
	bzip2
)

# Runtime kernel command line. "live-config.nocomponents noautologin" makes
# sure Debian's live-config never creates a live user or an autologin getty;
# OldPC2Cloud itself provides the only console interface. "persistence" makes
# live-boot use a persistence partition on the USB stick when one exists
# (partition label "persistence" with persistence.conf containing "/ union");
# without such a partition the image boots as a normal live system.
readonly BOOTAPPEND_LIVE="boot=live quiet loglevel=3 splash console=tty1 live-config.nocomponents noautologin persistence"
readonly BOOTAPPEND_FAILSAFE="${BOOTAPPEND_LIVE} noapic noapm nodma nomce nolapic nomodeset nosmp vga=normal"

# ---------------------------------------------------------------------------
# Small output helpers
# ---------------------------------------------------------------------------
usage() {
	cat <<'EOF'
OldPC2Cloud ISO builder (Debian Live Build, amd64)

Usage:
  sudo ./build-iso.sh [options]
  ./build-iso.sh --check
  ./build-iso.sh --clean

Options:
  --check                  Check host dependencies, privileges, Go version and
                           repository inputs. Does not build anything.
  --install-deps           Install missing host packages with apt-get (root),
                           then continue normally.
  --clean                  Remove build/live-work, build/oldpc2cloud, the ISO
                           build log and dist/oldpc2cloud.iso(.sha256), then exit.
  --keep-work              Keep build/live-work after a successful build.
  --stage NAME             Run only one build stage, then exit. Stages in
                           order: deps (install host packages and check),
                           app (build the Go binary), config (prepare lb
                           config and stage files), bootstrap (lb bootstrap),
                           chroot (lb chroot), binary (lb binary), verify
                           (verify the ISO, write dist/ and clean up).
                           Used by the GitHub Actions workflow.
  --vm                     Launch scripts/test-vm.sh for the finished ISO.
  --release CODENAME       Debian release to build (default: trixie).
  --mirror URL             Debian package mirror.
  --security-mirror URL    Debian security mirror.
  --extra-packages "A B"   Extra packages to add to the live image.
  --go PATH                Go toolchain to use (default: go from PATH).
  --in-container           For Docker: copy the project to /work, install the
                           host packages and build there, then copy the ISO back
                           to the mounted project (dist/). Combine with
                           --release, --mirror, --extra-packages, --keep-work.
  -h, --help               Show this help.

Environment overrides:
  DEBIAN_RELEASE, DEBIAN_MIRROR, DEBIAN_SECURITY_MIRROR, EXTRA_PACKAGES,
  APP_VERSION, RELEASE_TAG, RELEASE_COMMIT, GO, KEEP_WORK

Output:
  dist/oldpc2cloud.iso          Bootable hybrid ISO (BIOS + UEFI, amd64)
  dist/oldpc2cloud.iso.sha256   SHA-256 checksum of the ISO
  build/iso-build.log           Full log of the last lb build

Requirements:
  - x86_64 Debian or Ubuntu host, root privileges for lb build
  - live-build, debootstrap, xorriso, squashfs-tools, wget, xz-utils, cpio,
    gzip, GRUB/Syslinux tools (--install-deps installs the apt packages listed
    in this script)
  - Go toolchain matching the version in go.mod (Go >= 1.24)
  - Repository inputs: cmd/oldpc2cloud, go.mod/go.sum,
    configs/settings.example.json, assets/sounds/startup.wav, assets/themes/

Example:
  sudo apt-get update && sudo apt-get install -y live-build debootstrap xorriso \
    squashfs-tools mtools dosfstools syslinux-common isolinux syslinux-utils \
    grub-common grub-pc-bin grub-efi-amd64-bin debian-archive-keyring file
  sudo GO=/usr/local/go/bin/go ./build-iso.sh
  ./scripts/test-vm.sh                  # test the ISO in QEMU (legacy BIOS)
  ./scripts/test-vm.sh --uefi           # test UEFI boot
EOF
}

log() {
	printf '==> %s\n' "$*"
}

warn() {
	printf 'WARNING: %s\n' "$*" >&2
}

die() {
	printf 'ERROR: %s\n' "$*" >&2
	exit 1
}

# ---------------------------------------------------------------------------
# Version / toolchain helpers
# ---------------------------------------------------------------------------
go_required_version() {
	local required=""
	if [[ -f "$REPO_ROOT/go.mod" ]]; then
		required="$(awk '$1 == "go" { print $2; exit }' "$REPO_ROOT/go.mod" 2>/dev/null || true)"
	fi
	printf '%s\n' "${required:-1.24.0}"
}

version_ge() { # installed required
	local installed="$1" required="$2" sorted
	[[ -n "$installed" && -n "$required" ]] || return 1
	[[ "$installed" =~ ^[0-9]+(\.[0-9]+)* ]] || return 1
	[[ "$required" =~ ^[0-9]+(\.[0-9]+)* ]] || return 1
	sorted="$(printf '%s\n%s\n' "$required" "$installed" | sort -V)"
	[[ "$sorted" == "$required"$'\n'"$installed" ]]
}

go_cmd_path() {
	local candidate=""
	if [[ "$GO_BIN" == */* ]]; then
		[[ -x "$GO_BIN" ]] || return 1
		candidate="$(cd -- "$(dirname -- "$GO_BIN")" && printf '%s/%s\n' "$(pwd)" "$(basename -- "$GO_BIN")")"
	else
		candidate="$(command -v -- "$GO_BIN" 2>/dev/null || true)"
	fi
	[[ -n "$candidate" && -x "$candidate" ]] || return 1
	printf '%s\n' "$candidate"
}

installed_go_version() {
	local go_path="$1" raw ver
	raw="$("$go_path" version 2>/dev/null || true)"
	ver="$(awk 'NR == 1 { print $3 }' <<<"$raw")"
	printf '%s\n' "${ver#go}"
}

go_is_sufficient() {
	local go_path go_ver
	go_path="$(go_cmd_path)" || return 1
	go_ver="$(installed_go_version "$go_path")"
	version_ge "$go_ver" "$(go_required_version)"
}

normalize_mirror() {
	local url="$1"
	[[ "$url" =~ ^(https?|file)://[^[:space:]]+$ ]] || die "Invalid mirror URL: $url"
	printf '%s\n' "${url%/}/"
}

validate_build_parameters() {
	[[ "$DEBIAN_RELEASE" =~ ^[a-z][a-z0-9-]*$ ]] || die "Invalid Debian release codename: $DEBIAN_RELEASE"
	[[ "$APP_VERSION" =~ ^[0-9A-Za-z][0-9A-Za-z._+-]*$ ]] || die "Invalid APP_VERSION: $APP_VERSION"
	[[ "$RELEASE_TAG" =~ ^[0-9A-Za-z][0-9A-Za-z._+-]*$ ]] || die "Invalid RELEASE_TAG: $RELEASE_TAG"
	[[ -z "$RELEASE_COMMIT" || "$RELEASE_COMMIT" =~ ^[0-9a-fA-F]{6,64}$ ]] || die "Invalid RELEASE_COMMIT: $RELEASE_COMMIT"
	DEBIAN_MIRROR="$(normalize_mirror "$DEBIAN_MIRROR")" || exit 1
	DEBIAN_SECURITY_MIRROR="$(normalize_mirror "$DEBIAN_SECURITY_MIRROR")" || exit 1

	# Disable pathname expansion while splitting on whitespace so tokens such as
	# "*" are rejected instead of being expanded to repository file names.
	set -f
	local pkg
	for pkg in $EXTRA_PACKAGES; do
		if [[ ! "$pkg" =~ ^[A-Za-z0-9][A-Za-z0-9.+:_=-]*$ ]]; then
			set +f
			die "Invalid package name in EXTRA_PACKAGES: $pkg"
		fi
	done
	set +f
}

# ---------------------------------------------------------------------------
# Dependency checks
# ---------------------------------------------------------------------------
CHECK_FAILURES=0
CHECK_ROOT_FAILED=0
CHECK_APT_FAILED=0
CHECK_GO_FAILED=0
CHECK_INPUTS_FAILED=0

check_pass() {
	printf '  [ OK ] %s\n' "$*"
}

check_fail() {
	printf '  [FAIL] %s\n' "$*"
	CHECK_FAILURES=$((CHECK_FAILURES + 1))
}

check_info() {
	printf '  [INFO] %s\n' "$*"
}

run_checks() {
	local phase="$1"
	CHECK_FAILURES=0
	CHECK_ROOT_FAILED=0
	CHECK_APT_FAILED=0
	CHECK_GO_FAILED=0
	CHECK_INPUTS_FAILED=0

	printf '==> Checking requirements (%s)\n' "$phase"

	if ((EUID == 0)); then
		check_pass "running as root"
	else
		CHECK_ROOT_FAILED=1
		if [[ "$phase" == "build" ]]; then
			check_fail "root privileges are required to run lb build (current user: $(id -un)); run: sudo ./build-iso.sh"
		else
			check_fail "root privileges are required for lb build (current user: $(id -un)); run the build with sudo"
		fi
	fi

	local host_arch
	host_arch="$(uname -m)"
	if [[ "$host_arch" == "x86_64" ]]; then
		check_pass "host architecture: x86_64 (target: amd64)"
	else
		CHECK_APT_FAILED=1
		check_fail "host architecture is '$host_arch'; this builder targets amd64 and needs an x86_64 build host"
	fi

	local -a missing_cmds=()
	local cmd
	for cmd in lb debootstrap xorriso mksquashfs file sha256sum awk sort tee grep wget xz cpio gzip; do
		if command -v "$cmd" >/dev/null 2>&1; then
			continue
		fi
		missing_cmds+=("$cmd")
	done
	if ((${#missing_cmds[@]} == 0)); then
		check_pass "host tools present: lb, debootstrap, xorriso, mksquashfs, wget, xz, cpio, gzip, file"
	else
		CHECK_APT_FAILED=1
		check_fail "missing host tools: ${missing_cmds[*]}"
	fi

	if [[ -s /usr/share/keyrings/debian-archive-keyring.gpg || -s /usr/share/keyrings/debian-archive-keyring.asc ]]; then
		check_pass "Debian archive keyring present"
	else
		CHECK_APT_FAILED=1
		check_fail "Debian archive keyring missing (/usr/share/keyrings/debian-archive-keyring.gpg); install debian-archive-keyring"
	fi

	local go_path go_ver go_req
	go_req="$(go_required_version)"
	if go_path="$(go_cmd_path)"; then
		go_ver="$(installed_go_version "$go_path")"
		if version_ge "$go_ver" "$go_req"; then
			check_pass "Go $go_ver ($go_path) satisfies requirement >= $go_req"
		else
			CHECK_GO_FAILED=1
			check_fail "Go ${go_ver:-unknown} at $go_path is older than required $go_req; install Go >= $go_req from https://go.dev/dl/ or pass GO=/path/to/go"
		fi
	else
		CHECK_GO_FAILED=1
		check_fail "Go toolchain not found ('$GO_BIN'); install Go >= $go_req from https://go.dev/dl/ or pass GO=/path/to/go"
	fi

	# Repository inputs (the main application tree is written in parallel with
	# this script; a missing input fails clearly instead of producing a broken ISO).
	local -a missing_inputs=()
	local rel
	if [[ ! -f "$REPO_ROOT/go.mod" ]]; then
		missing_inputs+=("go.mod")
	fi
	if [[ ! -d "$REPO_ROOT/cmd/oldpc2cloud" ]] || ! compgen -G "$REPO_ROOT/cmd/oldpc2cloud/*.go" >/dev/null; then
		missing_inputs+=("cmd/oldpc2cloud/*.go")
	fi
	for rel in \
		configs/settings.example.json \
		assets/sounds/startup.wav \
		systemd/oldpc2cloud.service \
		systemd/oldpc2cloud-ssh-hostkeys.service \
		systemd/oldpc2cloud-logind.conf \
		systemd/oldpc2cloud.tmpfiles.conf \
		build/live-build/package-lists/oldpc2cloud.list.chroot \
		build/live-build/hooks/live/0100-oldpc2cloud.hook.chroot \
		build/live-build/hooks/live/0200-oldpc2cloud-kernel.hook.chroot \
		build/live-build/includes.chroot/usr/share/plymouth/themes/oldpc2cloud/oldpc2cloud.plymouth \
		build/live-build/includes.chroot/usr/share/plymouth/themes/oldpc2cloud/oldpc2cloud.script \
		build/live-build/includes.chroot/etc/default/keyboard \
		build/live-build/includes.chroot/etc/default/console-setup \
		build/live-build/bootloaders/isolinux/isolinux.cfg \
		build/live-build/bootloaders/isolinux/live.cfg.in \
		build/live-build/bootloaders/grub-pc/config.cfg \
		build/live-build/bootloaders/splash.svg; do
		if [[ ! -e "$REPO_ROOT/$rel" ]]; then
			missing_inputs+=("$rel")
		fi
	done
	if ! compgen -G "$REPO_ROOT/assets/themes/*.json" >/dev/null; then
		missing_inputs+=("assets/themes/*.json")
	fi
	if ((${#missing_inputs[@]} > 0)); then
		CHECK_INPUTS_FAILED=1
		check_fail "missing repository inputs: ${missing_inputs[*]}"
	else
		check_pass "repository inputs present (Go app, settings example, sound, themes, units, live-build templates, bootloader configs)"
	fi

	if [[ -f "$REPO_ROOT/assets/sounds/startup.wav" ]]; then
		local wav_magic=""
		wav_magic="$(dd if="$REPO_ROOT/assets/sounds/startup.wav" bs=1 count=4 2>/dev/null || true)"
		if [[ -s "$REPO_ROOT/assets/sounds/startup.wav" && "$wav_magic" == "RIFF" ]]; then
			check_pass "assets/sounds/startup.wav is a non-empty RIFF/WAV file"
		else
			CHECK_INPUTS_FAILED=1
			check_fail "assets/sounds/startup.wav is empty or is not a RIFF/WAV file"
		fi
	fi

	if ((${#missing_cmds[@]} == 0)) && command -v lb >/dev/null 2>&1; then
		local lb_version=""
		lb_version="$(lb --version 2>/dev/null | head -n 1 || true)"
		check_info "live-build: ${lb_version:-version unknown}"
	fi

	if ((CHECK_FAILURES > 0)); then
		printf '\n==> %d requirement check(s) failed.\n' "$CHECK_FAILURES"
		return 1
	fi
	printf '\n==> All requirements are satisfied.\n'
	return 0
}

print_check_hints() {
	printf '\nHints:\n'
	if ((CHECK_APT_FAILED > 0)); then
		printf '  - Install host packages (Debian/Ubuntu):\n'
		printf '      sudo apt-get update && sudo apt-get install -y --no-install-recommends %s\n' "${HOST_APT_PACKAGES[*]}"
		printf '    Or rerun as root with: sudo ./build-iso.sh --install-deps\n'
	fi
	if ((CHECK_GO_FAILED > 0)); then
		printf '  - Install Go >= %s from https://go.dev/dl/ (or a newer distro package),\n' "$(go_required_version)"
		printf '    then rerun with GO=/path/to/go if it is not on PATH.\n'
	fi
	if ((CHECK_ROOT_FAILED > 0)); then
		printf '  - Run the actual build as root: sudo ./build-iso.sh\n'
	fi
	if ((CHECK_INPUTS_FAILED > 0)); then
		printf '  - Restore the missing repository inputs listed above (Go app, configs,\n'
		printf '    sound/theme assets, systemd units, live-build templates).\n'
	fi
}

install_host_deps() {
	if ((EUID != 0)); then
		die "--install-deps requires root; run: sudo ./build-iso.sh --install-deps"
	fi
	command -v apt-get >/dev/null 2>&1 || die "apt-get not found; install these packages with your package manager: ${HOST_APT_PACKAGES[*]}"

	local -a packages=("${HOST_APT_PACKAGES[@]}")
	if ! go_is_sufficient; then
		if [[ "$GO_BIN" == "go" ]]; then
			packages+=(golang-go)
		else
			warn "Go toolchain '$GO_BIN' is missing or older than $(go_required_version); not installing golang-go because GO/--go was given explicitly."
		fi
	fi

	log "Installing host packages with apt-get: ${packages[*]}"
	if ! DEBIAN_FRONTEND=noninteractive apt-get update; then
		die "apt-get update failed"
	fi
	if ! DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends "${packages[@]}"; then
		die "apt-get install failed; install the packages manually and rerun ./build-iso.sh --check"
	fi
	log "Host package installation finished"
}

# ---------------------------------------------------------------------------
# Cleanup
# ---------------------------------------------------------------------------
clean_all() {
	log "Cleaning OldPC2Cloud build artifacts"
	rm -rf -- "$WORK_DIR"
	rm -f -- "$APP_BIN" "$BUILD_LOG" "$DIST_ISO" "$DIST_SUM"
	rm -f -- "$DIST_DIR"/.oldpc2cloud.iso*.tmp.*
	log "Removed build/live-work, build/oldpc2cloud, build/iso-build.log and dist/oldpc2cloud.iso(.sha256)"
}

# Build inside the Docker image (see Dockerfile). The project may be mounted from
# a Windows folder, which cannot hold live-build's chroot, symlinks and device
# nodes, so the build runs from a copy at /work. Only the ISO and its checksum
# are copied back into the mounted project.
run_in_container() {
	local work=/work
	local mount=/src
	if [[ "$REPO_ROOT" != "$mount" ]]; then
		die "--in-container expects the project mounted at $mount; run it from the repository root with: docker run ... -v \"\${PWD}:$mount\" oldpc2cloud-builder"
	fi
	[[ -f "$REPO_ROOT/go.mod" && -d "$REPO_ROOT/build/live-build" ]] || die "$mount does not contain the OldPC2Cloud project"

	log "Copying project from $mount to $work"
	rm -rf -- "$work"
	mkdir -p -- "$work/dist"
	cp -a -- "$mount/." "$work/" || die "could not copy $mount to $work"
	cd "$work"

	local -a args=(--install-deps)
	if ((OPT_KEEP_WORK == 1)); then
		args+=(--keep-work)
	fi
	if [[ "$KEEP_WORK" == "1" || "$KEEP_WORK" == "true" || "$KEEP_WORK" == "yes" ]]; then
		args+=(--keep-work)
	fi
	# The copy's go.mod selects the Go version. GO/--go paths from the Windows
	# host do not exist in the container, so use the container's default 'go'.
	if ! GO_BIN="go" "$work/build-iso.sh" "${args[@]}"; then
		die "container build failed. With Docker, --keep-work has no effect after the container exits; rerun without --rm and with a shell to inspect /work/build/live-work."
	fi

	[[ -s "$work/dist/oldpc2cloud.iso" ]] || die "build finished without $work/dist/oldpc2cloud.iso"
	if [[ "$REPO_ROOT" != "$work" ]]; then
		log "Copying dist/oldpc2cloud.iso and dist/oldpc2cloud.iso.sha256 to $mount/dist"
		mkdir -p -- "$mount/dist"
		cp -- "$work/dist/oldpc2cloud.iso" "$work/dist/oldpc2cloud.iso.sha256" "$mount/dist/" || die "could not copy the ISO to $mount/dist"
	fi
	log "Container build complete: $mount/dist/oldpc2cloud.iso"
}

cleanup_publish_temps() {
	rm -f -- "$DIST_DIR"/.oldpc2cloud.iso*.tmp.* 2>/dev/null || true
}

# ---------------------------------------------------------------------------
# Build stages
# ---------------------------------------------------------------------------
build_app_binary() {
	log "Building the OldPC2Cloud binary (linux/amd64, CGO disabled, version $APP_VERSION)"
	mkdir -p "$BUILD_DIR"

	local go_path
	if ! go_path="$(go_cmd_path)"; then
		die "Go toolchain not found ('$GO_BIN'); cannot build the application"
	fi
	if ! go_is_sufficient; then
		die "Go toolchain at '$go_path' is older than required $(go_required_version) (found $(installed_go_version "$go_path"))"
	fi

	(
		cd "$REPO_ROOT"
		CGO_ENABLED=0 GOOS=linux GOARCH=amd64 "$go_path" build \
			-trimpath \
			-ldflags "-s -w -X main.version=${APP_VERSION}" \
			-o build/oldpc2cloud \
			./cmd/oldpc2cloud
	)
	[[ -x "$APP_BIN" ]] || die "Go build finished without creating an executable at $APP_BIN"
	log "Built $APP_BIN ($(stat -c '%s' "$APP_BIN") bytes)"
}

prepare_live_config() {
	log "Preparing Debian Live Build configuration (Debian $DEBIAN_RELEASE, amd64, iso-hybrid BIOS+UEFI)"
	mkdir -p "$BUILD_DIR"
	# A fresh work directory avoids stale live-build stage caches after config changes.
	rm -rf -- "$WORK_DIR"
	mkdir -p "$WORK_DIR"

	local -a lb_args=(
		noauto
		--ignore-system-defaults
		--mode debian
		--distribution "$DEBIAN_RELEASE"
		--parent-distribution "$DEBIAN_RELEASE"
		--architecture amd64
		--linux-flavours amd64
		--binary-images iso-hybrid
		--bootloaders "syslinux grub-efi"
		--debian-installer none
		--initsystem systemd
		--initramfs live-boot
		--memtest none
		--win32-loader false
		--loadlin false
		--source false
		--zsync false
		--checksums sha256
		--archive-areas "main non-free-firmware"
		--parent-archive-areas "main non-free-firmware"
		--firmware-chroot true
		--firmware-binary false
		--apt-recommends false
		--apt-source-archives false
		--updates true
		--backports true
		--security true
		--debconf-frontend noninteractive
		--debconf-priority critical
		--mirror-bootstrap "$DEBIAN_MIRROR"
		--mirror-chroot "$DEBIAN_MIRROR"
		--mirror-chroot-security "$DEBIAN_SECURITY_MIRROR"
		--mirror-binary "$DEBIAN_MIRROR"
		--mirror-binary-security "$DEBIAN_SECURITY_MIRROR"
		--parent-mirror-bootstrap "$DEBIAN_MIRROR"
		--parent-mirror-chroot "$DEBIAN_MIRROR"
		--parent-mirror-chroot-security "$DEBIAN_SECURITY_MIRROR"
		--parent-mirror-binary "$DEBIAN_MIRROR"
		--parent-mirror-binary-security "$DEBIAN_SECURITY_MIRROR"
		--bootappend-live "$BOOTAPPEND_LIVE"
		--bootappend-live-failsafe "$BOOTAPPEND_FAILSAFE"
		--image-name oldpc2cloud
		--iso-application "OldPC2Cloud"
		--iso-preparer "OldPC2Cloud build-iso.sh"
		--iso-publisher "OldPC2Cloud"
		--iso-volume "OLD_PC2CLOUD"
	)

	if ! (cd "$WORK_DIR" && DEBIAN_FRONTEND=noninteractive lb config "${lb_args[@]}"); then
		die "lb config failed"
	fi

	# Copy static live-build templates (package list, hooks, keyboard files and
	# the silent direct-boot bootloader overrides).
	cp -a -- "$TEMPLATE_DIR/." "$WORK_DIR/config/"

	# The bootloader overrides remove the Debian boot menu and hard-hat splash.
	# Fail early instead of silently building an ISO with the default menu.
	local boot_file
	for boot_file in \
		"$WORK_DIR/config/bootloaders/isolinux/isolinux.cfg" \
		"$WORK_DIR/config/bootloaders/isolinux/live.cfg.in" \
		"$WORK_DIR/config/bootloaders/grub-pc/config.cfg" \
		"$WORK_DIR/config/bootloaders/splash.svg"; do
		[[ -f "$boot_file" ]] || die "live-build bootloader template missing: $boot_file"
	done

	local hook_file
	for hook_file in "$WORK_DIR"/config/hooks/live/*.hook.chroot; do
		[[ -f "$hook_file" ]] || die "live-build hook missing from templates: $hook_file"
		chmod 0755 "$hook_file"
	done

	# Optional extra packages (validated earlier).
	if [[ -n "$EXTRA_PACKAGES" ]]; then
		local pkg
		for pkg in $EXTRA_PACKAGES; do
			printf '%s\n' "$pkg" >>"$WORK_DIR/config/package-lists/oldpc2cloud.list.chroot"
		done
	fi

	# Stage chroot includes. These land directly in the live filesystem.
	local inc="$WORK_DIR/config/includes.chroot"
	install -d -m 0755 \
		"$inc/usr/bin" \
		"$inc/usr/share/oldpc2cloud" \
		"$inc/usr/share/oldpc2cloud/sounds" \
		"$inc/usr/share/oldpc2cloud/themes" \
		"$inc/etc/oldpc2cloud" \
		"$inc/usr/lib/systemd/system" \
		"$inc/usr/lib/tmpfiles.d" \
		"$inc/etc/systemd/logind.conf.d"

	install -m 0755 "$APP_BIN" "$inc/usr/bin/oldpc2cloud"
	install -m 0644 "$REPO_ROOT/assets/sounds/startup.wav" "$inc/usr/share/oldpc2cloud/sounds/startup.wav"
	install -m 0644 "$REPO_ROOT/configs/settings.example.json" "$inc/etc/oldpc2cloud/settings.json"
	install -m 0644 "$REPO_ROOT/systemd/oldpc2cloud.service" "$inc/usr/lib/systemd/system/oldpc2cloud.service"
	install -m 0644 "$REPO_ROOT/systemd/oldpc2cloud-ssh-hostkeys.service" "$inc/usr/lib/systemd/system/oldpc2cloud-ssh-hostkeys.service"
	install -m 0644 "$REPO_ROOT/systemd/oldpc2cloud-logind.conf" "$inc/etc/systemd/logind.conf.d/10-oldpc2cloud.conf"
	install -m 0644 "$REPO_ROOT/systemd/oldpc2cloud.tmpfiles.conf" "$inc/usr/lib/tmpfiles.d/oldpc2cloud.conf"

	# Build identity for the Updates app (compared with the GitHub releases).
	printf '{\n  "tag": "%s",\n  "commit": "%s",\n  "app_version": "%s",\n  "built_at": "%s"\n}\n' \
		"$RELEASE_TAG" "$RELEASE_COMMIT" "$APP_VERSION" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
		>"$inc/usr/share/oldpc2cloud/release.json"
	chmod 0644 "$inc/usr/share/oldpc2cloud/release.json"

	local theme theme_count=0
	for theme in "$REPO_ROOT"/assets/themes/*.json; do
		[[ -f "$theme" ]] || continue
		install -m 0644 "$theme" "$inc/usr/share/oldpc2cloud/themes/$(basename -- "$theme")"
		theme_count=$((theme_count + 1))
	done
	((theme_count > 0)) || die "No theme JSON files found in assets/themes/"

	# Early sanity check: fail before the long lb build if staging is incomplete.
	[[ -x "$inc/usr/bin/oldpc2cloud" ]] || die "staged /usr/bin/oldpc2cloud missing"
	[[ -s "$inc/etc/oldpc2cloud/settings.json" ]] || die "staged settings.json missing"
	[[ -s "$inc/usr/share/oldpc2cloud/sounds/startup.wav" ]] || die "staged startup.wav missing"
	[[ -s "$inc/usr/share/oldpc2cloud/release.json" ]] || die "staged release.json missing"

	log "live-build config prepared in $WORK_DIR (packages, app, assets, $theme_count theme(s), systemd units, hooks, silent boot configs, release $RELEASE_TAG)"
}

run_lb_build() {
	log "Running lb build. This downloads Debian packages and can take 10-30+ minutes."
	log "Full log: $BUILD_LOG"
	if ! (cd "$WORK_DIR" && DEBIAN_FRONTEND=noninteractive lb build) 2>&1 | tee "$BUILD_LOG"; then
		die "lb build failed. See $BUILD_LOG; the work directory was kept at $WORK_DIR for inspection (use --clean to remove it)."
	fi
}

# Run one live-build stage (lb bootstrap, lb chroot or lb binary) and append its
# output to $BUILD_LOG. The GitHub Actions workflow calls the stages as separate
# steps so the run page shows where the build is.
run_lb_stage() {
	local stage="$1" label="$2"
	log "$label (lb $stage)"
	log "Full log: $BUILD_LOG"
	if ! (cd "$WORK_DIR" && DEBIAN_FRONTEND=noninteractive lb "$stage") 2>&1 | tee -a "$BUILD_LOG"; then
		die "lb $stage failed. See $BUILD_LOG; the work directory was kept at $WORK_DIR for inspection (use --clean to remove it)."
	fi
}

find_built_iso() {
	local candidate
	for candidate in \
		"$WORK_DIR/oldpc2cloud-amd64.hybrid.iso" \
		"$WORK_DIR/live-image-amd64.hybrid.iso"; do
		if [[ -s "$candidate" ]]; then
			printf '%s\n' "$candidate"
			return 0
		fi
	done
	while IFS= read -r candidate; do
		if [[ -s "$candidate" ]]; then
			printf '%s\n' "$candidate"
			return 0
		fi
	done < <(find "$WORK_DIR" -maxdepth 2 -type f \( -name '*.hybrid.iso' -o -name '*.iso' \) 2>/dev/null | sort)
	return 1
}

verify_and_publish_iso() {
	local iso_file size file_desc el_torito bios_count uefi_count hybrid_count
	if ! iso_file="$(find_built_iso)"; then
		die "lb build finished without an ISO in $WORK_DIR (see $BUILD_LOG)"
	fi

	size="$(stat -c '%s' "$iso_file")"
	if ((size < 10485760)); then
		die "built image is unexpectedly small (${size} bytes): $iso_file"
	fi

	file_desc="$(file -b "$iso_file")"
	if [[ "$file_desc" != *"ISO 9660"* ]]; then
		die "built image is not an ISO 9660 image: $file_desc"
	fi

	el_torito="$(xorriso -indev "$iso_file" -report_el_torito plain 2>/dev/null || true)"
	bios_count="$(grep -cE '^El Torito boot img *:.*[[:space:]]BIOS[[:space:]]' <<<"$el_torito" || true)"
	uefi_count="$(grep -cE '^El Torito boot img *:.*[[:space:]]UEFI[[:space:]]' <<<"$el_torito" || true)"
	hybrid_count="$(grep -cE '^Boot record *:.*El Torito.*(MBR|GPT)' <<<"$el_torito" || true)"

	if ((bios_count < 1 || uefi_count < 1)); then
		printf '%s\n' "$el_torito" >&2
		die "built ISO is missing a BIOS or UEFI boot image (BIOS entries: $bios_count, UEFI entries: $uefi_count)"
	fi
	if ((hybrid_count < 1)); then
		warn "xorriso did not report an MBR/GPT hybrid system area; the image has El Torito boot entries but may not boot from USB"
	fi

	log "Verified bootable ISO: $file_desc"
	log "El Torito entries: BIOS=$bios_count UEFI=$uefi_count hybrid=$hybrid_count"

	mkdir -p "$DIST_DIR"
	local tmp_iso="$DIST_DIR/.oldpc2cloud.iso.tmp.$$"
	local tmp_sum="$DIST_DIR/.oldpc2cloud.iso.sha256.tmp.$$"
	cp -- "$iso_file" "$tmp_iso"
	chmod 0644 "$tmp_iso"
	mv -f -- "$tmp_iso" "$DIST_ISO"

	local hash
	hash="$(sha256sum "$DIST_ISO" | awk '{print $1}')"
	printf '%s  %s\n' "$hash" "oldpc2cloud.iso" >"$tmp_sum"
	chmod 0644 "$tmp_sum"
	mv -f -- "$tmp_sum" "$DIST_SUM"

	log "Published dist/oldpc2cloud.iso ($(stat -c '%s' "$DIST_ISO") bytes, SHA-256 $hash)"
	log "Checksum written to dist/oldpc2cloud.iso.sha256"
}

# Run a single build stage for staged/CI builds (--stage NAME). Each stage uses
# the outputs of the previous one in build/ and build/live-work/.
run_stage() {
	local stage="$1"

	case "$stage" in
	deps)
		install_host_deps
		;;
	app | config | bootstrap | chroot | binary | verify)
		if ((EUID != 0)); then
			die "Root privileges are required for stage '$stage'. Run: sudo ./build-iso.sh --stage $stage"
		fi
		;;
	esac

	case "$stage" in
	deps)
		if ! run_checks "build"; then
			print_check_hints
			exit 1
		fi
		log "Stage complete: build tools installed and checked"
		;;
	app)
		if ! run_checks "build"; then
			print_check_hints
			exit 1
		fi
		build_app_binary
		log "Stage complete: OldPC2Cloud binary built"
		;;
	config)
		[[ -x "$APP_BIN" ]] || die "Stage 'config' needs $APP_BIN; run --stage app first"
		prepare_live_config
		log "Stage complete: live-build configuration prepared"
		;;
	bootstrap)
		[[ -d "$WORK_DIR/config" ]] || die "Stage 'bootstrap' needs $WORK_DIR/config; run --stage config first"
		mkdir -p "$BUILD_DIR"
		: >"$BUILD_LOG"
		run_lb_stage bootstrap "Downloading the Debian base system"
		log "Stage complete: Debian base system bootstrapped"
		;;
	chroot)
		[[ -d "$WORK_DIR/config" ]] || die "Stage 'chroot' needs $WORK_DIR/config; run --stage config first"
		[[ -d "$WORK_DIR/chroot" ]] || die "Stage 'chroot' needs $WORK_DIR/chroot; run --stage bootstrap first"
		run_lb_stage chroot "Installing packages and configuring the live system"
		log "Stage complete: live system built"
		;;
	binary)
		[[ -d "$WORK_DIR/chroot" ]] || die "Stage 'binary' needs $WORK_DIR/chroot; run --stage chroot first"
		run_lb_stage binary "Creating the bootable ISO image"
		log "Stage complete: ISO image created"
		;;
	verify)
		verify_and_publish_iso
		if ((OPT_KEEP_WORK == 1)) || [[ "$KEEP_WORK" == "1" || "$KEEP_WORK" == "true" || "$KEEP_WORK" == "yes" ]]; then
			log "Keeping live-build work directory at $WORK_DIR"
		else
			log "Removing live-build work directory $WORK_DIR (pass --keep-work to keep it)"
			rm -rf -- "$WORK_DIR"
		fi
		log "Build complete: dist/oldpc2cloud.iso"
		;;
	esac
}

# ---------------------------------------------------------------------------
# Argument parsing
# ---------------------------------------------------------------------------
OPT_CHECK=0
OPT_INSTALL_DEPS=0
OPT_CLEAN=0
OPT_KEEP_WORK=0
OPT_STAGE=""
OPT_VM=0
OPT_IN_CONTAINER=0

while (($# > 0)); do
	case "$1" in
	--check)
		OPT_CHECK=1
		shift
		;;
	--install-deps)
		OPT_INSTALL_DEPS=1
		shift
		;;
	--clean)
		OPT_CLEAN=1
		shift
		;;
	--keep-work)
		OPT_KEEP_WORK=1
		shift
		;;
	--vm)
		OPT_VM=1
		shift
		;;
	--in-container)
		OPT_IN_CONTAINER=1
		shift
		;;
	--stage)
		if (($# < 2)) || [[ -z "$2" ]]; then
			printf 'ERROR: --stage needs a stage name: deps, app, config, bootstrap, chroot, binary, verify or all\n' >&2
			usage >&2
			exit 2
		fi
		case "$2" in
		deps | app | config | bootstrap | chroot | binary | verify | all)
			OPT_STAGE="$2"
			;;
		*)
			printf 'ERROR: unknown stage: %s (use deps, app, config, bootstrap, chroot, binary, verify or all)\n' "$2" >&2
			usage >&2
			exit 2
			;;
		esac
		shift 2
		;;
	--release)
		if (($# < 2)) || [[ -z "$2" ]]; then
			printf 'ERROR: --release needs a Debian codename\n' >&2
			usage >&2
			exit 2
		fi
		DEBIAN_RELEASE="$2"
		shift 2
		;;
	--mirror)
		if (($# < 2)) || [[ -z "$2" ]]; then
			printf 'ERROR: --mirror needs a URL\n' >&2
			usage >&2
			exit 2
		fi
		DEBIAN_MIRROR="$2"
		shift 2
		;;
	--security-mirror)
		if (($# < 2)) || [[ -z "$2" ]]; then
			printf 'ERROR: --security-mirror needs a URL\n' >&2
			usage >&2
			exit 2
		fi
		DEBIAN_SECURITY_MIRROR="$2"
		shift 2
		;;
	--extra-packages)
		if (($# < 2)) || [[ -z "$2" ]]; then
			printf 'ERROR: --extra-packages needs a space-separated package list\n' >&2
			usage >&2
			exit 2
		fi
		EXTRA_PACKAGES="$2"
		shift 2
		;;
	--go)
		if (($# < 2)) || [[ -z "$2" ]]; then
			printf 'ERROR: --go needs a path to a Go toolchain\n' >&2
			usage >&2
			exit 2
		fi
		GO_BIN="$2"
		shift 2
		;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		printf 'ERROR: unknown option: %s\n' "$1" >&2
		usage >&2
		exit 2
		;;
	esac
done

trap cleanup_publish_temps EXIT

# ---------------------------------------------------------------------------
# Main
# ---------------------------------------------------------------------------
if ((OPT_CLEAN == 1)); then
	clean_all
	exit 0
fi

validate_build_parameters

if [[ -n "$OPT_STAGE" && "$OPT_STAGE" != "all" ]]; then
	if ((OPT_CHECK == 1 || OPT_CLEAN == 1 || OPT_VM == 1 || OPT_IN_CONTAINER == 1)); then
		die "--stage cannot be combined with --check, --clean, --vm or --in-container"
	fi
fi

if ((OPT_IN_CONTAINER == 1)); then
	if ((OPT_VM == 1)); then
		die "--vm needs QEMU and cannot be used with --in-container; test dist/oldpc2cloud.iso in a virtual machine on the host"
	fi
	if ((OPT_CHECK == 1 || OPT_CLEAN == 1)); then
		die "--in-container cannot be combined with --check or --clean; use sudo ./build-iso.sh in a Debian host or the Dockerfile"
	fi
	run_in_container
	exit 0
fi

if ((OPT_INSTALL_DEPS == 1)); then
	install_host_deps
fi

if [[ -n "$OPT_STAGE" && "$OPT_STAGE" != "all" ]]; then
	run_stage "$OPT_STAGE"
	exit 0
fi

check_phase="build"
if ((OPT_CHECK == 1)); then
	check_phase="check"
fi

if ! run_checks "$check_phase"; then
	print_check_hints
	exit 1
fi

if ((OPT_CHECK == 1)); then
	log "Check complete. The host is ready to build with: sudo ./build-iso.sh --release $DEBIAN_RELEASE"
	exit 0
fi

if ((EUID != 0)); then
	die "Root privileges are required to run lb build. Run: sudo ./build-iso.sh"
fi

log "OldPC2Cloud ISO build starting"
log "Target: Debian $DEBIAN_RELEASE, amd64 | mirror: $DEBIAN_MIRROR | security: $DEBIAN_SECURITY_MIRROR"
log "Kernel command line: $BOOTAPPEND_LIVE"

build_app_binary
prepare_live_config
run_lb_build
verify_and_publish_iso

if ((OPT_KEEP_WORK == 1)) || [[ "$KEEP_WORK" == "1" || "$KEEP_WORK" == "true" || "$KEEP_WORK" == "yes" ]]; then
	log "Keeping live-build work directory at $WORK_DIR"
else
	log "Removing live-build work directory $WORK_DIR (pass --keep-work to keep it)"
	rm -rf -- "$WORK_DIR"
fi

log "Build complete: dist/oldpc2cloud.iso"
log "Test it with: ./scripts/test-vm.sh            (legacy BIOS)"
log "         or: ./scripts/test-vm.sh --uefi      (UEFI boot)"

if ((OPT_VM == 1)); then
	log "Launching QEMU test VM"
	"$REPO_ROOT/scripts/test-vm.sh" "$DIST_ISO"
fi
