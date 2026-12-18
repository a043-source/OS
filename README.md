# OldPC2Cloud

OldPC2Cloud is a lightweight server console for turning old desktop PCs into
home servers without a desktop environment, login prompt or shell. The
application is a single Go binary with a Bubble Tea terminal interface. It boots
directly on the first virtual console through systemd and is packaged as a
Debian Live image by `./build-iso.sh`.

This repository contains a working prototype. Features that are not implemented
yet are clearly marked **Coming Soon** and are disabled in the interface.

## Status at a glance

Implemented and used by the interface:

- First-boot onboarding wizard (welcome, language, keyboard, network, server,
  administrator account, completion) with resumable progress and no passwords on
  disk.
- Central JSON configuration in `/etc/oldpc2cloud/settings.json` with schema
  validation, defaults, migrations, unknown-field preservation, atomic writes
  and recovery of invalid files.
- Main TUI with localized English/German interface, black-and-white design
  with a selectable accent color (black or white background), live
  system statistics, filesystem list, network management and restart/shutdown
  confirmation.
- Real host actions: hostname, timezone, console keyboard layout, SSH service,
  NetworkManager Ethernet/Wi-Fi profiles, connectivity check, administrator
  account, systemd service enable/disable, reboot and power-off.
- ALSA startup sound playback (`aplay`) with configurable file and sample-level
  volume scaling; missing hardware or files never block startup.
- Module manager for real installed modules: manifest validation, dynamic menu
  entries, service start/stop/restart, status, logs, read-only configuration and
  confirmed uninstall. No demo or fake modules are bundled.
- Prepared module marketplace client (`internal/store`) and App Store
  architecture. The App Store itself and automatic updates are **Coming Soon**.
- systemd service, Debian Live Build pipeline, boot hook and QEMU VM test
  helper.

Coming Soon (visible and disabled in the interface):

- App Store module listings, installation, installation progress and updates.
- Automatic update checks.
- Editing module configuration from the TUI (viewing works; editing is
  read-only and labelled Coming Soon).

## Quick start

Requirements: Go 1.24.2 or newer, Linux for full host integration. A Debian 12
or 13 root host is required only for building the ISO. On Windows, use WSL2
with Debian or a Debian virtual machine; see
[Building on Windows](#building-and-testing-on-windows-wsl2-or-a-virtual-machine).

```sh
go build ./...
go test ./...
go vet ./...
go build -ldflags "-X main.version=0.1.0" -o oldpc2cloud ./cmd/oldpc2cloud
./oldpc2cloud --version
```

### Safe preview mode (`--root`)

`--root DIR` redirects configuration, onboarding progress and module state into
`DIR` and disables every host command with a guarded runner. It never changes
the real system. Ctrl+C leaves a preview session.

```sh
mkdir -p /tmp/oldpc-preview/root/etc/oldpc2cloud /tmp/oldpc-preview/root/var/lib/oldpc2cloud
cp configs/settings.example.json /tmp/oldpc-preview/root/etc/oldpc2cloud/settings.json
./oldpc2cloud --root /tmp/oldpc-preview/root
```

Without a completed onboarding file this opens the real onboarding wizard.
Because host commands are disabled in preview mode, the final onboarding step
cannot apply host settings or create an account there; it reports the blocked
commands and stays resumable.

To preview the main interface, seed a completed onboarding state (adjust
`completed_at` to a valid RFC 3339 time):

```sh
cat > /tmp/oldpc-preview/root/var/lib/oldpc2cloud/onboarding.json <<'EOF'
{"version":1,"step":6,"completed":true,"completed_at":"2026-01-01T10:00:00Z","language":"en-US","keyboard_layout":"us","hostname":"oldpc-server","timezone":"UTC","start_on_boot":true,"ssh_enabled":false,"network_mode":"ethernet-dhcp","network_skipped":false,"admin_username":"admin","admin_created":true}
EOF
./oldpc2cloud --root /tmp/oldpc-preview/root
```

Preview logs are written to `<root>/var/lib/oldpc2cloud/oldpc2cloud.log`. A
default `sound.startup.file` under `/usr/share/oldpc2cloud/...` is expected to
be missing on a development machine; startup logs a warning and continues.

## Normal operation and boot flow

The ISO boots as a live Debian system:

1. BIOS/UEFI and Linux kernel. The ISO boots its live entry immediately: no
   boot menu, no Debian splash image and no beep.
2. systemd starts `oldpc2cloud.service` on `/dev/tty1`.
3. OldPC2Cloud shows the splash screen and plays the startup sound when enabled.
4. Incomplete first-boot setup opens the onboarding wizard.
5. The main TUI opens and stays on the console.

Persistence: the boot command line includes `persistence`, so live-boot uses a
persistence partition on the USB stick when one exists. Create the stick on
Windows with Rufus and a **Persistent partition size** above 0 (see the Windows
section): Rufus creates an ext3 partition labelled `persistence` with
`persistence.conf` (`/ union`). After the first-boot setup, the settings
(`/etc/oldpc2cloud/settings.json`), onboarding state, administrator account
and NetworkManager profiles are stored there and the wizard does not start
again after a reboot. Without a persistence partition the image runs as a
normal live system and starts fresh on every boot. The kernel and service
journal is kept in `/var/log/journal` (on the persistence partition when one
exists) so Wi-Fi or boot problems can be diagnosed after a restart. Installation
to the internal disk is not implemented yet.

The image contains no desktop environment, no login manager and no shell prompt
on the local console. `getty@tty1`–`tty6`, `autovt@.service`,
`serial-getty@ttyS0`, `live-config.service` and `NAutoVTs` are disabled in the
image build; `oldpc2cloud.service` restarts automatically if the interface
exits unexpectedly. If the interface itself fails to start, systemd logs go to
the journal; there is no automatic shell fallback.

### First-boot onboarding

Steps: Welcome, Language (English/German), Keyboard layout, Network, Server,
Administrator account, Completion.

- Arrow keys navigate, Enter confirms, Esc goes back, Backspace edits inputs.
- Progress is saved to `/var/lib/oldpc2cloud/onboarding.json` after each step
  (mode 0600). An interrupted setup resumes at the saved step.
- Network step detects Ethernet and Wi-Fi adapters through NetworkManager,
  supports Ethernet DHCP, manual IPv4 (address in CIDR, optional gateway, DNS),
  Wi-Fi scanning, selecting a network, masked password entry, and a real HTTP
  connectivity verification after applying a profile.
- Server step validates hostname, timezone, start-on-boot and SSH preference.
- Administrator step creates a real Linux account with `useradd` and sets its
  password through `chpasswd` on stdin. The password exists only in memory
  until completion; it is never written to onboarding progress, settings,
  command-line arguments or logs. Passwords are not accepted from completed
  progress; an interrupted completion resumes at the administrator step to
  collect the password again.
- Completion saves and validates the config, applies host identity/SSH/service
  settings, creates the account once, and only then marks onboarding complete.
  If a host command fails, the wizard shows the actual errors and allows retry
  or going back; configuration already saved remains valid.

### Main interface

Menu entries: Dashboard, App Store (Coming Soon), Installed Modules, Network,
Storage, System Information, Settings, one entry per installed module, Restart
and Shutdown. All screens are localized in English and German, use no emojis,
and adapt to 80x24 terminals as well as larger windows.

- **Dashboard** shows real data read from `/proc`, `/sys`, `statfs` and
  NetworkManager: CPU usage and load, memory and swap, root disk usage, network
  interfaces and IPv4 addresses, uptime, hostname, OS/kernel and installed
  modules. Statistics refresh on the configured interval.
- **App Store** shows a disabled, clearly marked Coming Soon screen. No apps are
  listed and no installation is simulated.
- **Installed Modules** lists real modules found on disk and their systemd
  state. See [Modules](#modules-and-app-store).
- **Network** lists real interfaces and offers: configure Ethernet (DHCP or
  manual IPv4), connect to Wi-Fi (scan, select, supported security including
  WPA/WPA2/WPA3-Personal and open networks; unsupported WEP/enterprise security
  is rejected), verify internet connectivity by HTTP, and refresh interfaces.
  Applied connections are re-read from NetworkManager and connectivity is
  verified before success is shown. Before listing interfaces, OldPC2Cloud
  checks the RTL8821AU USB driver (`rtw88_8821au`), firmware, rfkill and the
  NetworkManager radio. If the driver was not loaded, it loads it and tries
  safe repairs. When no Wi-Fi adapter is listed, the onboarding and Network
  screens show a Wi-Fi diagnosis (kernel, USB adapter and bound driver, module,
  firmware, kernel interfaces, NetworkManager, rfkill and the last kernel log
  lines). A copy is written to `/var/lib/oldpc2cloud/wifi-diag.log`, and
  journald keeps logs across reboots.
- **Storage** shows mounted real filesystems with usage bars and warning/critical
  thresholds from configuration.
- **System Information** shows hostname, OS, kernel, architecture, CPU model,
  cores/load, memory/swap, uptime and boot time.
- **Settings** provides ten categories: General, Appearance, Sounds, Boot,
  Network, Storage, Security, Updates (Coming Soon), App Store (Coming Soon),
  Advanced. Editing uses a draft; Save validates, writes atomically and applies
  supported changes, reporting apply failures as warnings. Leaving with unsaved
  changes asks before discarding. Read-only Coming Soon fields cannot change
  the config.
- **Restart / Shutdown** open an explicit confirmation dialog. The default is
  No. Nothing is executed until Yes is selected and confirmed. Success shows a
  waiting state; failure shows the real systemd error and keeps the dialog.

Ctrl+C never exits production mode (root `/`). It exits only an alternate-root
preview.

## Configuration

Central file: `/etc/oldpc2cloud/settings.json`. The complete schema with defaults
is in `internal/config/types.go`, `internal/config/defaults.go` and
`configs/settings.example.json`. Sections:

- `system`: name, hostname, language (`en-US`/`de-DE`), IANA timezone, keyboard
  layout code.
- `boot`: `show_logo`, `startup_delay` (0–10 seconds), `start_on_boot`.
- `sound`: `enabled`, and `startup.enabled`, `startup.file`, `startup.volume`
  (0–100).
- `interface`: `theme` (`dark` = black background, `light` = white background),
  `accent` (`white`, `amber`, `orange`, `red`, `green`, `blue`, `purple`; the
  interface itself is always black and white), `animations`, `show_clock`,
  `show_system_stats`, `refresh_interval_seconds` (1–10).
- `network`: `dhcp`, `wifi_enabled`, `ethernet_enabled`,
  `connectivity_check_url`, `dns` list.
- `storage`: warning/critical thresholds (1–99, warning below critical) and
  `show_virtual_filesystems`.
- `security`: `ssh_enabled`, `ssh_port` (1–65535), `ssh_password_auth`.
- `updates`: `channel` (reserved; only `stable` is valid),
  `auto_check` (must stay false; Coming Soon).
- `store`: `enabled` (must stay false; Coming Soon), `repository`,
  `index_path`, `refresh_hours`.
- `modules`: `log_lines` (1–5000).
- `advanced`: `log_level`, `command_timeout_seconds` (5–300).

Configuration guarantees:

- Validate before any change is applied or saved.
- Defaults for missing sections and fields.
- Migrations from older unversioned and version 1 files to the current version 2.
- Unknown JSON fields are preserved at every object nesting level when a valid
  file is saved.
- An existing invalid file is never overwritten. The app shows an error screen
  with Retry and Recover; Recover moves the invalid file to
  `<file>.invalid-<timestamp>` and restores defaults (or resets progress).
- Writes are atomic with restrictive permissions.
- Secrets never belong in `settings.json`. `internal/config/secrets.go` provides
  an optional `secrets.json` store with mode 0600 for future integrations;
  current flows keep passwords out of JSON entirely. Wi-Fi passwords go only
  into root-only (0600) NetworkManager keyfiles; the administrator password is
  sent to `chpasswd` via stdin.

Live vs startup-only settings: General hostname, timezone, keyboard layout,
language, theme, interface flags, storage thresholds, module log lines and SSH
settings apply on save where supported. Startup delay, boot logo, startup sound
(and sound file/volume) and `boot.start_on_boot` take effect at the next boot.
Sound file and volume changes are saved; changing `boot.start_on_boot` enables
or disables `oldpc2cloud.service` immediately.

### Startup sound

Defaults: `sound.enabled=true`, `sound.startup.enabled=true`,
`sound.startup.file=/usr/share/oldpc2cloud/sounds/startup.wav`,
`sound.startup.volume=70`. `assets/sounds/startup.wav` is a generated PCM WAV
shipped in the image. Playback decodes uncompressed PCM WAV (8/16/24/32-bit,
mono or stereo), scales samples for volume, writes a private temporary file
(0600) and plays it with `aplay -q`. Non-PCM formats, missing files, missing
`aplay`, or audio hardware errors are reported to the log and never interrupt
the TUI. The file/volume playback itself is performed by `aplay`; no software
fallback pretends to play audio.

## Modules and App Store

A module is a real directory `/usr/share/oldpc2cloud/modules/<id>/` with a
`module.json` manifest and an optional systemd unit installed at
`/etc/systemd/system/oldpc2cloud-module-<id>.service`. Nothing is bundled.

Minimal manifest:

```json
{
  "schema_version": 1,
  "id": "backup-server",
  "name": "Backup Server",
  "version": "1.0.0",
  "description": "Backs up selected directories.",
  "compatibility": {"architectures": ["any"], "min_oldpc2cloud": "0.1.0"},
  "dependencies": [],
  "config_defaults": "defaults.json"
}
```

- `id` must be a safe lowercase identifier matching the directory name; the
  manifest is validated and rejected manifests are listed on the modules screen.
- `compatibility.architectures` accepts `any`, `amd64`, `x86_64`, `i386`,
  `i686`, `386`, `arm64`, `aarch64`; `min_oldpc2cloud` is checked against the
  app version.
- `dependencies` lists required module IDs. Missing dependencies are shown and
  service start/restart is refused until they exist.
- `config_defaults` (optional) names a JSON file beside the manifest. On first
  use it is copied to `/var/lib/oldpc2cloud/modules/<id>/config.json`; the TUI
  shows it read-only with a Coming Soon notice for editing.
- Installed valid modules automatically appear as main-menu entries. Opening one
  shows its real service state and actions: Start, Stop, Restart, View logs
  (`journalctl -u <unit>`), View configuration, Uninstall.
- Service state comes from `systemctl show`; service actions run real
  `systemctl` commands only when the unit exists and dependencies are present.
- Uninstall requires an explicit confirmation, stops and disables the unit,
  removes the unit, module directory and module state directory, then reloads
  systemd. It never touches other modules.
- Modules without a unit show "No service" and disable service actions.

The App Store is intentionally a Coming Soon screen. The marketplace
foundation in `internal/store` already implements the future GitHub raw index
URL builder, HTTP index fetch with limits, strict schema validation, dependency
resolution and update comparison. It is not connected to any repository, and
`store.enabled=true` or `updates.auto_check=true` are rejected by config
validation. `https://github.com/USER/REPO` is a placeholder for the future
repository, not a live catalog. Installation, downloads, progress and updates
are not implemented and never simulated.

## ISO builder and VM testing

`./build-iso.sh` uses Debian Live Build (`lb config` + `lb build`). It does not
create a source archive or a fake image.

```sh
./build-iso.sh --check          # dependency and input check (read-only)
sudo ./build-iso.sh             # build dist/oldpc2cloud.iso + .sha256
sudo ./build-iso.sh --install-deps
sudo ./build-iso.sh --vm        # build, then start scripts/test-vm.sh
sudo ./build-iso.sh --stage app # run one build stage (see --help)
./build-iso.sh --help
```

The build must run as root on an x86_64 Debian/Ubuntu host with `live-build`,
`debootstrap`, `xorriso`, `squashfs-tools`, GRUB/Syslinux tools, `file` and a
Go toolchain >= 1.24.2 (`GO=/path/to/go` or `--go` selects a non-default one).
`--release` selects Debian `trixie` (default) or `bookworm`; mirror URLs can be
overridden.

PowerShell and Git Bash on Windows cannot run the build directly. Debian Live
Build needs a Linux kernel, root rights, `chroot` and bind mounts. Use WSL2 or
a Linux virtual machine as described in
[Building and testing on Windows](#building-and-testing-on-windows-wsl2-or-a-virtual-machine).

Stages:

1. Check root, x86_64 host, tools, keyring, Go version and repository inputs.
2. Build a static linux/amd64 binary with version ldflags.
3. Run `lb config` for an `iso-hybrid` amd64 image with Syslinux BIOS and
   GRUB UEFI bootloaders, systemd init, live-boot initramfs, backports archive
   enabled, no installer and no desktop; copy `build/live-build/` templates
   (package list, chroot hooks, default keyboard and console-setup files).
4. Stage the binary, example settings, startup WAV, themes, units, logind and
   tmpfiles configuration into the live filesystem.
5. Run `lb build`, logging to `build/iso-build.log`. GitHub Actions runs
   `lb bootstrap`, `lb chroot` and `lb binary` as separate steps.
6. Verify the result is ISO 9660, large enough, and has BIOS + UEFI El Torito
   boot entries (with a hybrid-boot warning check), then publish
   `dist/oldpc2cloud.iso` and `dist/oldpc2cloud.iso.sha256`.

Runtime packages include systemd, NetworkManager, wpasupplicant, iw, rfkill,
wireless-regdb, isc-dhcp-client, ALSA utilities, OpenSSH server (disabled by
default), sudo, console tools (`kbd`, `console-setup`), `passwd`, storage tools
(e2fsprogs, dosfstools, ntfs-3g, exfatprogs), hardware tools and free firmware;
live-build adds the amd64 kernel, live-boot and non-free firmware through
`--firmware-chroot`. See `build/README.md` for the full breakdown and staged
paths.

The 0200 kernel hook replaces Debian 13's 6.12 kernel with `linux-image-amd64`
from `trixie-backports` (Linux 7.x). That kernel includes the `rtw88_8821au`
USB Wi-Fi driver (mainline since Linux 6.14) for RTL8812AU/RTL8821AU sticks
such as the TP-Link Archer T2U Plus (`2357:0120`); `firmware-realtek` supplies
`rtw88/rtw8821a_fw.bin`. The hook fails the build if the new kernel or that
module is missing. The old 6.12 kernel packages are removed again, and no
compiler or kernel headers stay in the image.

The chroot hook verifies staged files, enables `oldpc2cloud.service` and
`oldpc2cloud-ssh-hostkeys.service`, masks local gettys/autovt/live-config and
`ctrl-alt-del.target` (so an unconfirmed Ctrl+Alt+Del does not reboot), keeps
SSH off, and removes build-time SSH host keys so `ssh-keygen -A` runs per boot.
The kernel command line keeps the console on `tty1` and prevents live-config
from creating a live user or autologin.

Test the result in a real QEMU VM (QEMU is not emulating the application; it
boots the actual ISO):

```sh
./scripts/test-vm.sh                 # legacy BIOS, 1024 MiB RAM, 2 vCPU, e1000 NIC
./scripts/test-vm.sh --uefi          # UEFI via OVMF
./scripts/test-vm.sh --mem 2048 --display gtk
./scripts/test-vm.sh path/to/oldpc2cloud.iso
```

`scripts/test-vm.sh` uses KVM when `/dev/kvm` is accessible, otherwise TCG
software emulation. It supports legacy BIOS, UEFI, curses/GTK/SDL/headless
display modes and QEMU user networking with an e1000 NIC for Ethernet testing.
Wi-Fi hardware is not emulated by QEMU.

Notes:

- The ISO is a live image. On a USB stick with a persistence partition (for
  example created by Rufus with a persistent partition size above 0), the
  finished onboarding, `/etc/oldpc2cloud/settings.json`, the administrator
  account and NetworkManager profiles survive a reboot. Without a persistence
  partition, changes last until power-off and every boot starts fresh
  first-boot onboarding. Installation to the internal disk is not implemented
  yet.
- Writing to USB from Windows: use Rufus (<https://rufus.ie>), select the ISO
  and the stick, set **Persistent partition size** above 0 (for example
  8192 MB) and choose ISO Image mode when asked. On Linux:
  `sudo dd if=dist/oldpc2cloud.iso of=/dev/sdX bs=4M status=progress conv=fsync`
  (this erases the whole target device; for persistence add an ext4 partition
  labelled `persistence` with `/ union` in `persistence.conf`).

### Building and testing on Windows (Docker, WSL2 or a virtual machine)

Native Windows cannot run `build-iso.sh` directly. The app binary itself
cross-compiles on Windows (`CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build
./cmd/oldpc2cloud`), but the ISO wrap needs a Linux host: Debian Live Build uses
`chroot`, bind mounts and root, and Go cannot create those on Windows. Use one
of the options below to build the ISO, then boot the ISO in a virtual machine
as described at the end of this section.

#### Option 0: GitHub Actions (no WSL2, VirtualBox or Docker needed)

GitHub builds the ISO for you on a Linux machine. You only need a web browser
and a GitHub repository with this project.

1. Create an empty repository on GitHub (private is fine).
2. Upload the project. In Git Bash, from the project folder (this pushes your
   code to GitHub):
   ```sh
   git add -A
   git commit -m "OldPC2Cloud"
   git branch -M main
   git remote add origin https://github.com/<YourName>/<Repo>.git
   git push -u origin main
   ```
3. On the GitHub page open **Actions**, click **Build ISO**, then **Run
   workflow**. The build takes 15-30 minutes.
4. Open the finished run and download the **oldpc2cloud-iso** artifact. It
   contains `oldpc2cloud.iso` and `oldpc2cloud.iso.sha256`.
5. To get a release link instead: create a tag `v0.1.0` with
   `git tag v0.1.0 && git push origin v0.1.0`. The same workflow attaches the
   ISO to a new GitHub Release.

Notes:

- The workflow file is `.github/workflows/build-iso.yml`. Each build stage is a
  separate step (build tools, app binary, live-build configuration, Debian base
  system, packages/live system, ISO image, verification), so the run page shows
  the current step and which step failed. Artifacts are kept for 14 days. The
  workflow also uploads `build/iso-build.log` to the run page.
- The ISO is a live image. It boots straight into OldPC2Cloud from USB or CD
  and does not install to disk. Write it to a USB stick with Rufus and a
  persistent partition size above 0 so the setup survives a reboot; see
  "Normal operation and boot flow" and "Test the ISO on Windows" below.
- Do not put passwords or private keys in the repository; the runner builds
  whatever is in the repository.

#### Option 1: Docker Desktop (no WSL2 needed)

Docker Desktop runs Linux containers in its own small virtual machine. It does
not need WSL2 or the WSL app. On Windows 11 Pro it can use the Hyper-V backend
(all-users install) or the Docker VMM engine. Docker VMM needs the Windows
Hypervisor Platform feature turned on by an administrator:

```powershell
Enable-WindowsOptionalFeature -Online -FeatureName HypervisorPlatform -All
```

Then restart Windows. Install Docker Desktop, open it once, and check that
`docker version` shows a Linux engine in PowerShell or Git Bash.

From the project folder in Git Bash:

```sh
docker build -t oldpc2cloud-builder .
docker run --rm --privileged -v "${PWD}:/src" oldpc2cloud-builder
```

The container uses Debian 13 (trixie), installs the build tools and Go, copies
the project to `/work` inside the container, and runs the same
`./build-iso.sh` build. The finished files appear as `dist/oldpc2cloud.iso`
and `dist/oldpc2cloud.iso.sha256` in the project folder. Extra options go after
the image name, for example
`docker run --rm --privileged -v "${PWD}:/src" oldpc2cloud-builder --release bookworm`.

Notes:

- `--privileged` lets the container mount filesystems and run `chroot`, which
  live-build needs. Only run this command with the project's `Dockerfile`;
  the container can do almost anything on its Linux VM.
- The build runs from a copy, so Windows file permissions cannot break it.
  `--keep-work` does not keep anything after the container exits. To inspect a
  failed build, rerun without `--rm` and with `--entrypoint bash` to open a
  shell, then run `/work/build-iso.sh` (or `./build-iso.sh`) by hand.
- The first build pulls the Debian image and packages and can take 15-30
  minutes. Reserve at least 15 GB of free disk space for Docker.
- Debian's `golang-go` in trixie may be older than the 1.24.2 that `go.mod`
  needs. In that case, start the container with a shell, install Go from
  <https://go.dev/dl/> into `/usr/local/go`, and run
  `./build-iso.sh --go /usr/local/go/bin/go`.
- `docker version` must show a Linux engine. If it shows a Windows engine,
  switch Docker Desktop to Linux containers.
- Docker Desktop on Windows 11 Insider builds can fail. If the Docker VMM
  engine hangs, switch the backend in Settings > General > Virtual Machine
  Manager, or use Option B.

#### Option A: WSL2 with Debian

WSL2 runs a real Linux kernel inside Windows. Install WSL2 and Debian in an
Administrator PowerShell:

```powershell
wsl --install -d Debian
```

Restart Windows when the installer asks. Start Debian once from the Start menu
to create your Linux user. Then open a root shell:

```powershell
wsl -d Debian -u root
```

Copy the project into the Linux filesystem. Do not build from `/mnt/c/...`:
Windows folders are slow and can break `chroot` permissions and symlinks.

```sh
apt-get update
apt-get install -y git ca-certificates curl
cp -r /mnt/c/Users/<YourName>/OldPC2Cloud /root/oldpc2cloud
cd /root/oldpc2cloud
chmod +x build-iso.sh scripts/test-vm.sh build/live-build/hooks/live/0100-oldpc2cloud.hook.chroot
sed -i 's/\r$//' build-iso.sh scripts/test-vm.sh build/live-build/hooks/live/0100-oldpc2cloud.hook.chroot
./build-iso.sh --install-deps
```

`--install-deps` installs the Debian build tools, runs the checks and then
builds the ISO. It tries to install Debian's `golang-go`. If that Go version is
older than 1.24.2, install Go from <https://go.dev/dl/> into `/usr/local/go`
and run:

```sh
./build-iso.sh --go /usr/local/go/bin/go
```

Copy the finished ISO back to Windows:

```sh
cp dist/oldpc2cloud.iso dist/oldpc2cloud.iso.sha256 /mnt/c/Users/<YourName>/Desktop/
```

Reserve about 15 GB of free disk space in WSL2 and keep network access to the
Debian mirror. If `lb build` reports a mount or `chroot` error in WSL2, switch to
Option B or to Option 1 (Docker Desktop).

#### Option B: Debian virtual machine

1. Install VirtualBox, VMware Workstation, or enable Hyper-V (Windows Pro).
2. Create an x86_64 Debian 13 virtual machine with at least 4 GB RAM and 20 GB
   disk space.
3. Inside the VM, install `git` and copy the project into `/root/oldpc2cloud`
   (shared folder, `scp`, or Git). Keep it off a Windows shared mount if
   possible.
4. As root, run `chmod +x build-iso.sh scripts/test-vm.sh build/live-build/hooks/live/*.hook.chroot`.
   Then run `./build-iso.sh --install-deps`.
5. Copy `dist/oldpc2cloud.iso` and `dist/oldpc2cloud.iso.sha256` back to
   Windows.

You can also use a second virtual machine to test the ISO (see the next
section). The build VM and the test VM must be separate machines.

#### Test the ISO on Windows

`scripts/test-vm.sh` is a Linux helper and needs QEMU. On Windows, boot the ISO
in a virtual machine instead:

1. Create a new x86_64 VM with at least 1024 MiB RAM and 2 vCPUs.
2. Attach `oldpc2cloud.iso` as the CD/DVD image and boot from it.
3. Use a wired virtual network adapter (NAT is enough for the connectivity
   check). Wi-Fi hardware is not emulated.
4. To use a real USB Wi-Fi stick inside VirtualBox, install the Oracle
   VirtualBox Extension Pack (same version as VirtualBox) first: without it
   VirtualBox cannot pass USB 2.0/3.0 devices to the VM, even when Windows
   sees the stick. Then open the VM Settings, USB, enable the USB controller
   (USB 2.0 is enough for most sticks) and add the stick with the small USB
   plug button. While the VM runs, the stick is also listed under Devices,
   USB. While it is attached to the VM, Windows cannot use it. The image
   boots the Debian 13 backports kernel (Linux 7.x) with the in-kernel rtw88
   driver for RTL8812AU/RTL8821AU sticks (for example the TP-Link Archer T2U
   Plus) and includes common Wi-Fi firmware.
5. For a UEFI test, enable EFI firmware in the VM settings. Disable Secure Boot
   if the VM does not boot the unsigned prototype image.
6. Repeat with legacy BIOS firmware to test both boot modes.

The image is a live system. With a persistence partition on the USB stick the
setup and settings survive a reboot; without one, each boot starts fresh
first-boot onboarding and no changes survive a power-off.

To create the USB stick on Windows, use Rufus (<https://rufus.ie>). Select
`oldpc2cloud.iso`, choose the stick, set **Persistent partition size** above 0
(for example 8192 MB) and click Start. Choose ISO Image mode if Rufus asks.
Rufus creates an ext3 partition labelled `persistence` with `persistence.conf`
(`/ union`) and adds the `persistence` boot option. Boot the PC from the stick,
finish onboarding, then reboot from the stick again: the setup stays complete.

## Project structure

```
cmd/oldpc2cloud/        entrypoint, flags, environment wiring
internal/config/        schema, defaults, validation, migration, atomic load/save, secrets
internal/onboarding/    resumable first-boot progress (no passwords)
internal/tui/           Bubble Tea application, onboarding, main menu, screens
internal/system/        real stats collector and host actions
internal/network/       NetworkManager/nmcli service, validation, keyfiles, connectivity
internal/sound/         PCM WAV decoding/scaling and aplay playback
internal/modules/       manifest scan/validation, lifecycle, logs, config, uninstall
internal/store/         future marketplace client (URL, fetch, parse, install order, updates)
internal/i18n/          inline English/German helper
internal/sysrun/        command runner boundary; ExecRunner and GuardedRunner
internal/fileutil/      atomic file writes
internal/paths/         root-relative system paths
internal/testutil/      FakeRunner for tests
internal/version/       default version string
assets/                 embedded theme JSON and startup.wav
configs/                settings.example.json
systemd/                service, SSH host-key unit, logind and tmpfiles config
build/live-build/       Live Build package list, hook, default keyboard file
scripts/test-vm.sh      QEMU VM test helper
build-iso.sh            ISO build entrypoint
```

The command boundary is `internal/sysrun.Runner`. Production uses `ExecRunner`;
`--root` previews use `GuardedRunner`, which rejects every command. Tests use
`FakeRunner` and temp roots, so no test touches host services.

## Hardware and resource notes

- Target: x86_64 initially, chosen for broad old-PC compatibility and UEFI/BIOS
  hybrid boot. The code separates architecture checks in module compatibility
  and uses only amd64 in the ISO builder; i386 is not built yet and needs a
  second builder/unit configuration.
- No desktop environment; one Go TUI binary, systemd and console utilities.
  No Node/Electron/Python runtime is installed. The QEMU helper defaults to
  1024 MiB RAM and 2 vCPUs; the VM test script is not a performance guarantee.
- Supports SATA HDDs/SSDs and other block devices through Linux and
  NetworkManager; Ethernet is the primary network path. Wi-Fi depends on the
  kernel driver/firmware for the adapter. The image includes firmware-realtek,
  firmware-mediatek, firmware-atheros, firmware-brcm80211 and firmware-iwlwifi,
  and boots the Debian 13 backports kernel (Linux 7.x) instead of 6.12, so the
  in-kernel rtw88 driver for RTL8812AU/RTL8821AU USB adapters (for example the
  TP-Link Archer T2U Plus) is available. Hardware with no
  supported Wi-Fi driver or no audio device gets graceful errors, not simulated
  success.
- Console interface uses terminal colors and Unicode box drawing; it runs on
  the Linux text console (`TERM=linux`) and standard terminal emulators.
- Podman is the intended container runtime for future modules, but it is not
  installed or integrated in this prototype yet.

## Security notes

- Production runs as root because it applies host identity, network, service and
  account changes from the local console. The console is local only; no web
  server or remote API is exposed.
- SSH is installed but disabled in the image and config by default. Enabling it
  from onboarding/Settings writes a drop-in to
  `/etc/ssh/sshd_config.d/10-oldpc2cloud.conf`, validates with `sshd -t`, then
  enables/restarts `ssh.service`. Settings changes roll back the drop-in and
  service state if validation fails.
- Admin account creation validates usernames/passwords, refuses system names,
  ensures the `sudo` group exists, and never places the password in argv.
- Wi-Fi passwords are validated before any file is written and stored only in
  NetworkManager keyfiles with mode 0600 (pure WPA3 uses `key-mgmt=sae`, WPA2
  and transition modes use `wpa-psk`).
- Reboot and power-off require explicit confirmation; uninstall requires
  explicit confirmation.
- Invalid config/progress files are backed up, never silently overwritten.

## Testing and verification status

Run the checks:

```sh
go test ./...
go vet ./...
go build ./...
```

Unit tests cover configuration validation/migration/unknown-field preservation,
system action command sequences, statistics parsing, NetworkManager parsing and
profiles, WAV decoding/volume/errors, module lifecycle/validation/uninstall,
store URL parsing/fetch/order/update logic, onboarding persistence/recovery,
the command runner, and full TUI flows with a fake host runner (onboarding,
settings, network, modules, power confirmation, error recovery, localization and
Ctrl+C behavior).

Verified in the development environment for this prototype:

- `go build ./...`, `go vet ./...` and `go test ./...` pass (see final report
  for exact results).
- The real TUI was run in a pseudo-terminal (tmux) against an alternate root at
  100x30 and 80x24: onboarding screens, validation errors, completion error
  scrolling, main menu, Dashboard, App Store, Storage, System Information,
  Network error state, Settings (edit, validation, save, theme change, warning
  when host apply is blocked), Installed Modules with a fixture module in the
  temp root, and German/English rendering. Settings JSON writes and module
  config generation were observed on disk.
- The startup sound decoder/player logic and the shipped `startup.wav` are
  tested with a fake runner. In preview mode with the default absolute path the
  sound file is absent and startup logs a warning and continues.

Not verified in the development environment (must be checked on a real Debian
host/VM before relying on it):

- Building the ISO: this environment is non-root and lacks `live-build`,
  `debootstrap`, `xorriso`, `squashfs-tools`, `cpio` and other host tools.
  `./build-iso.sh --check` reports these missing requirements. No
  `dist/oldpc2cloud.iso` was produced here.
- Booting the ISO under BIOS or UEFI in QEMU or on physical hardware, the
  systemd service/autostart chain, tty ownership, and the absence of login
  prompts on the built image.
- Real host apply commands on Debian: `hostnamectl`, `timedatectl`, `setupcon`
  or `loadkeys`, `systemctl` service changes, `useradd`/`chpasswd` against the
  real `/etc/passwd`/`/etc/group`, SSH drop-in validation, and real
  NetworkManager profiles/connectivity. These are exercised only through fake
  runners and unit tests here.
- Actual audio output through ALSA hardware, Wi-Fi hardware/drivers, and
  physical old-PC hardware.

## License / status

Prototype source tree. No license file is included; add one before distributing.
