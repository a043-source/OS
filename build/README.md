# OldPC2Cloud ISO build pipeline

`./build-iso.sh` builds a genuinely bootable Debian Live image with Debian Live
Build (`lb config` + `lb build`). It is not a source archive or a mock image.

## Output

| Path | Description |
| --- | --- |
| `dist/oldpc2cloud.iso` | Hybrid ISO 9660 image for amd64 (legacy BIOS + UEFI boot) |
| `dist/oldpc2cloud.iso.sha256` | SHA-256 checksum |
| `build/oldpc2cloud` | Static Go binary built from `./cmd/oldpc2cloud` |
| `build/iso-build.log` | Full log of the last `lb build` |

`build/live-work/` is the temporary live-build directory. It needs roughly
10-15 GB, is removed after a successful build, and is kept after a failure for
inspection. `--clean` removes it together with the outputs above.

## Requirements

Run the build as root on an x86_64 Debian or Ubuntu host:

- `live-build`, `debootstrap`, `xorriso`, `squashfs-tools`
- `wget`, `xz-utils`, `cpio`, `gzip`, `bzip2` (host helpers used by live-build)
- Syslinux and GRUB packages for the ISO bootloaders (`syslinux-common`,
  `isolinux`, `syslinux-utils`, `grub-common`, `grub-pc-bin`,
  `grub-efi-amd64-bin`)
- `debian-archive-keyring`, `file`, `ca-certificates`
- A Go toolchain that satisfies the `go` directive in `go.mod` (>= 1.24.2)
- Network access to the Debian mirror during the build

`--install-deps` installs the apt packages with root privileges. It also tries
`golang-go` when no suitable Go is found, but distribution Go packages can be
older than the required version; in that case install Go from
<https://go.dev/dl/> and pass `GO=/path/to/go` or `--go /path/to/go`.

The script cannot build the ISO directly on Windows because Debian Live Build
needs Linux `chroot`, bind mounts and root privileges. The Go binary itself
cross-compiles on Windows with `CGO_ENABLED=0 GOOS=linux GOARCH=amd64`, but the
ISO wrap does not. On Windows use Docker Desktop (`docker build -t
oldpc2cloud-builder .` then `docker run --rm --privileged -v "${PWD}:/src"
oldpc2cloud-builder`), WSL2 with Debian, or a Debian/Ubuntu virtual machine.
Keep the project inside the WSL or VM filesystem, not on `/mnt/c`. See the
Windows section in the top-level `README.md` for steps.

## Usage

```sh
# Read-only check; safe as a normal user (reports that building needs root)
./build-iso.sh --check

# Check, install host packages if needed, build the ISO
sudo ./build-iso.sh --install-deps

# Normal build
sudo ./build-iso.sh

# Build and immediately boot the result in QEMU
sudo ./build-iso.sh --vm

# Remove build/live-work, build outputs and dist/oldpc2cloud.iso(.sha256)
./build-iso.sh --clean
```

Options: `--check`, `--install-deps`, `--clean`, `--keep-work`, `--vm`,
`--stage NAME`, `--release CODENAME`, `--mirror URL`, `--security-mirror URL`,
`--extra-packages "pkg1 pkg2"`, `--go PATH`, `--help`.

`--stage NAME` runs only one build stage and stops. The stages, in order, are
`deps` (install host packages and check), `app` (build the Go binary), `config`
(prepare `lb config` and stage files), `bootstrap` (`lb bootstrap`), `chroot`
(`lb chroot`), `binary` (`lb binary`) and `verify` (verify the ISO, copy it to
`dist/` and clean up). The GitHub Actions workflow runs the build as six
chained jobs (Build app binary, Prepare live-build config, Download Debian
base, Build live system, Create and verify ISO, Publish release). The workflow
graph therefore shows one card per build phase, and every card lists its own
steps and log. The jobs pass their intermediate results as artifacts: the app
binary, the tarred live-build configuration, the tarred live-build work
directory after `bootstrap` and after `chroot`, and the finished ISO. The tar
archives keep file modes, ownership, symlinks, device nodes and extended
attributes of the chroot when it moves to a fresh runner. The hand-off
artifacts expire after one day; a failed stage also uploads its own build log
for three days. Without `--stage`, the script runs the complete build as
before.

Environment overrides: `DEBIAN_RELEASE` (default `trixie`), `DEBIAN_MIRROR`,
`DEBIAN_SECURITY_MIRROR`, `EXTRA_PACKAGES`, `APP_VERSION`, `GO`, `KEEP_WORK`.
`bookworm` is also supported with `--release bookworm` or
`DEBIAN_RELEASE=bookworm`.

Examples for slower or restricted networks:

```sh
sudo ./build-iso.sh --release bookworm \
  --mirror http://ftp.de.debian.org/debian/ \
  --security-mirror http://security.debian.org/debian-security/
```

## Build stages

1. Check host tools, root, architecture, Go version, archive keyring and
   required repository inputs (app sources, settings example, startup sound,
   theme files, systemd units, live-build templates).
2. Build `build/oldpc2cloud` with `CGO_ENABLED=0 GOOS=linux GOARCH=amd64`,
   `-trimpath` and `-ldflags "-s -w -X main.version=0.1.0"`.
3. Create a fresh `build/live-work` and run `lb config` for Debian
   `trixie` (or the selected release), amd64, `iso-hybrid`, bootloaders
   `syslinux` + `grub-efi`, archive areas `main non-free-firmware`, the
   backports archive enabled (`--backports true`), firmware included, no
   Debian installer, no desktop.
4. Copy templates from `build/live-build/` into the live-build config:
   - `package-lists/oldpc2cloud.list.chroot`: runtime packages (NetworkManager,
     wpasupplicant, iw, rfkill, ALSA utilities, console tools, OpenSSH server,
     sudo, storage tools, hardware tools, update tools: `fdisk` for `sfdisk`,
     `grub-common`, `grub2-common`, `grub-pc-bin` and `grub-efi-amd64-bin` for
     `grub-install` with the i386-pc and x86_64-efi modules), free firmware plus firmware-realtek,
     firmware-mediatek, firmware-atheros, firmware-brcm80211 and
     firmware-iwlwifi.
   - `hooks/live/0100-oldpc2cloud.hook.chroot`: verifies the staged files
     (including `/usr/share/oldpc2cloud/release.json` and the update tools
     `grub-install`, `sfdisk`, `mkfs.vfat`, `mkfs.ext4` plus both GRUB module
     directories), enables the OldPC2Cloud units, masks gettys/autovt/live-config, disables
     SSH, removes build-time SSH host keys, enables console-setup and sets
     journald to `Storage=persistent` so logs survive a reboot.
   - `hooks/live/0200-oldpc2cloud-kernel.hook.chroot`: installs
     `linux-image-amd64` from `<release>-backports` (Linux 7.x on trixie)
     because Debian 13's 6.12 kernel lacks the rtw88 USB driver for
     RTL8812AU/RTL8821AU sticks (for example the TP-Link Archer T2U Plus).
     The kernel includes `rtw88_8821au`; firmware-realtek provides
     `rtw88/rtw8821a_fw.bin`. The hook verifies the module and firmware, writes
     `/etc/modules-load.d/oldpc2cloud-wifi.conf` so `rtw88_8821au` loads at
     boot, removes the old 6.12 kernel packages and fails the build if the
     module or firmware is missing.
   - `includes.chroot/etc/default/keyboard`: US default; onboarding changes it.
   - `includes.chroot/etc/default/console-setup`: Terminus 12x24 console font,
     so the interface is larger on high-resolution screens.
5. Stage files in `config/includes.chroot/`:

   | In the live image | Source |
   | --- | --- |
   | `/usr/bin/oldpc2cloud` | built binary |
   | `/etc/oldpc2cloud/settings.json` | `configs/settings.example.json` |
   | `/usr/share/oldpc2cloud/sounds/startup.wav` | `assets/sounds/startup.wav` |
   | `/usr/share/oldpc2cloud/themes/*.json` | `assets/themes/*.json` |
   | `/usr/share/oldpc2cloud/release.json` | written by `build-iso.sh` from `RELEASE_TAG`, `RELEASE_COMMIT`, `APP_VERSION` |
   | `/usr/lib/systemd/system/oldpc2cloud.service` | `systemd/oldpc2cloud.service` |
   | `/usr/lib/systemd/system/oldpc2cloud-ssh-hostkeys.service` | `systemd/oldpc2cloud-ssh-hostkeys.service` |
   | `/etc/systemd/logind.conf.d/10-oldpc2cloud.conf` | `systemd/oldpc2cloud-logind.conf` |
   | `/usr/lib/tmpfiles.d/oldpc2cloud.conf` | `systemd/oldpc2cloud.tmpfiles.conf` |

6. Run `lb build`, logging to `build/iso-build.log`. In GitHub Actions this is
   split into the visible jobs `Download Debian base` (`lb bootstrap`),
   `Build live system` (`lb chroot`) and `Create and verify ISO` (`lb binary`
   followed by `verify`).
7. Verify the resulting image: ISO 9660 format, minimum size, El Torito boot
   entries for both BIOS and UEFI, hybrid MBR/GPT system area. Copy it
   atomically to `dist/oldpc2cloud.iso` and write the SHA-256 file.

## Boot behaviour in the image

Kernel command line (live and failsafe entries):

```
boot=live quiet loglevel=3 console=tty1 live-config.nocomponents noautologin persistence
```

- `quiet loglevel=3 console=tty1` hides normal kernel chatter and keeps the
  console on tty1. No serial console or debug shell is configured.
- `live-config.nocomponents noautologin` prevents Debian's live-config from
  creating a default live user or a tty autologin.
- `console-setup.service` applies the Terminus 12x24 console font before
  OldPC2Cloud starts.
- `persistence` lets live-boot use a persistence volume on the USB stick when
  one exists (partition label `persistence` with `persistence.conf` containing
  `/ union`, as created by Rufus's persistent partition option). Onboarding
  state, settings, the administrator account and NetworkManager profiles then
  survive a reboot. If no such volume exists, live-boot boots a normal
  non-persistent live system.
- The chroot hook masks `getty@tty1` through `getty@tty6`, `autovt@.service`,
  `serial-getty@ttyS0.service`, `live-config.service` and
  `ctrl-alt-del.target`, removes stale getty wants, and sets `NAutoVTs=0` in
  logind. Ctrl+Alt+F2 and similar keys do not expose a login prompt, and
  Ctrl+Alt+Del cannot reboot without the TUI confirmation.

`systemd/oldpc2cloud.service` then starts `/usr/bin/oldpc2cloud` directly on
`/dev/tty1` as root:

- ordered after local filesystems, udev trigger, NetworkManager and sound;
- `TTYPath=/dev/tty1`, `TTYReset=yes`, `TTYVHangup=yes`,
  `TTYVTDisallocate=yes`, `StandardInput=tty-force`, `StandardOutput=tty`,
  `StandardError=journal`, `TERM=linux`, `LANG=C.UTF-8`;
- `Conflicts=getty@tty1.service`, `Restart=on-failure`, `RestartSec=2`,
  `StartLimitIntervalSec=0`, so an unexpected exit retries the UI instead of
  leaving the console blank or at a shell;
- `StateDirectory=oldpc2cloud` plus a tmpfiles entry provide
  `/var/lib/oldpc2cloud` and its `modules` subdirectory.

The application itself shows its splash screen, runs first-boot onboarding
when `/var/lib/oldpc2cloud/onboarding.json` is not complete, and then opens the
main TUI. Onboarding creates the administrator account; no account or password
is baked into the image.

OpenSSH server is installed but kept off in the image. The app enables it from
Settings when requested. `oldpc2cloud-ssh-hostkeys.service` runs `ssh-keygen -A`
once per boot when `/etc/ssh/ssh_host_ed25519_key` is missing, so every live
boot has fresh host keys.

## Testing in QEMU

```sh
./scripts/test-vm.sh                 # legacy BIOS, 1024 MiB, 2 vCPUs, e1000 NIC
./scripts/test-vm.sh --uefi          # UEFI boot (needs the ovmf package)
./scripts/test-vm.sh --mem 2048
./scripts/test-vm.sh path/to/other.iso
```

The helper uses KVM when `/dev/kvm` is accessible and falls back to TCG
otherwise. It attaches the ISO as a CD-ROM (`-boot d`), uses QEMU user-mode
networking with an e1000 NIC so Ethernet onboarding can be tested, and selects
a display automatically (QEMU window with a desktop session, curses in an
interactive terminal, otherwise headless). Wi-Fi hardware cannot be emulated
by this helper; test Wi-Fi on real hardware or with a USB Wi-Fi passthrough.

Expected boot flow: BIOS/UEFI -> Linux kernel -> OldPC2Cloud splash (and startup
sound if audio is present) -> onboarding wizard -> main TUI. The ISO boots its
live entry immediately. The bootloader overrides in
`build/live-build/bootloaders/` remove the Debian boot menu, the hard-hat splash
image and the GRUB beep; both the BIOS/ISOLINUX and the UEFI/GRUB paths use a
plain black screen until OldPC2Cloud starts. No login prompt or shell is shown
during normal operation.

## ISO image modules

The image ships `qemu-system-x86`, `qemu-utils`, `ovmf` and `xz-utils` so the
App Store can install normal ISO files (for example Home Assistant OS) from a
USB stick or the local import folder and run them as VM modules. The Home
Assistant Installer ISO bundles a compressed HAOS image (`haos_*.img.xz`);
the installer writes it to the VM disk with `xz -dc` and `qemu-img convert`
and marks the module to boot from that disk. Each module runs as a
systemd unit that starts `/usr/bin/oldpc2cloud vm-run <id>`; the module screen
shows `View (VM console)`, which runs `/usr/bin/oldpc2cloud vm-console
<socket>` and connects to the serial console of the VM.

The chroot hook fails the build when `qemu-system-x86_64`, `qemu-img`, `xz`,
`ip`, `mount`, `umount`, `lsblk` or the OVMF firmware (`OVMF_CODE*.fd`) is
missing.
QEMU uses KVM when `/dev/kvm` is accessible and falls back to software
emulation otherwise. With an Ethernet cable connected the VM is bridged via
`macvtap` and gets its own LAN IP; otherwise it uses QEMU user-mode NAT with
host port forwards (default 8123).

## Notes and limitations

- This is a live image. With a persistence partition on the USB stick (Rufus
  persistent partition or ext4 partition labelled `persistence` with
  `/ union` in `persistence.conf`), changes made through OldPC2Cloud survive a
  reboot. Without it, changes last until power-off and booting the same ISO
  again starts a fresh first-boot onboarding. The Updates app installs the
  ISO onto the internal disk (first installation from the USB stick) or into
  the inactive slot (A/B) and restarts. `release.json` carries the build tag
  (`RELEASE_TAG`, in CI `build-<run number>`), which the app compares with
  the newest GitHub Release.
- The build cannot be executed in environments without root or live-build;
  `./build-iso.sh --check` reports exactly what is missing.
- Writing the ISO to a USB stick: `sudo dd if=dist/oldpc2cloud.iso of=/dev/sdX
  bs=4M status=progress conv=fsync` (replace `/dev/sdX` with the whole device;
  this erases the stick). For optical media or VMs, attach the ISO directly.
- The build uses the selected Debian mirror at build time; package versions
  follow the selected release.
- Native Windows cannot run the build. Use Docker Desktop (Option 0 in the
  top-level `README.md`), WSL2 with Debian, or a Debian VM. Test the finished
  ISO in VirtualBox, VMware, Hyper-V, or QEMU.
