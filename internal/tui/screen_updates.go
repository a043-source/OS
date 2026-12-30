package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"oldpc2cloud/internal/i18n"
	"oldpc2cloud/internal/sysrun"
	"oldpc2cloud/internal/updater"
)

// updateRebootDelay is the short pause between a successful install and the
// restart request, so the success message stays readable for a moment.
const updateRebootDelay = 3 * time.Second

// Job kinds of the update screen.
const (
	updJobDownload = "download"
	updJobApply    = "apply"
	updJobReboot   = "reboot"
)

// updatesState is the state of the Updates app. Opening the app checks GitHub;
// with updates.auto_check enabled a needed update or first installation runs
// completely automatically: download, apply and restart.
type updatesState struct {
	initialized bool
	checking    bool
	checked     bool
	checkErr    string
	release     *updater.Release
	checkedAt   time.Time

	runtime    updater.Runtime
	targets    *updater.InstallTargets
	targetsErr string

	// job
	busy          bool
	jobKind       string
	applyWhenDone bool
	progress      *updater.Progress
	cancel        context.CancelFunc

	dl     *updater.Downloaded
	result *updater.ApplyResult

	// first installation: choose the target disk
	choosingDisk bool
	disks        []updater.BlockDevice
	diskSel      int
	diskChoice   *updater.BlockDevice

	// restart
	rebootAt   time.Time
	rebootBusy bool
	rebootSent bool

	notice string
	errMsg string
}

type updateCheckMsg struct {
	release    *updater.Release
	runtime    updater.Runtime
	targets    *updater.InstallTargets
	targetsErr string
	err        error
}

type updateDownloadMsg struct {
	dl  *updater.Downloaded
	err error
}

type updateApplyMsg struct {
	res *updater.ApplyResult
	err error
}

type updateRebootMsg struct {
	err error
}

// updatesLocked reports whether host changes are disabled (preview root).
func (m *MainModel) updatesLocked() bool {
	_, guarded := m.env.Runner.(sysrun.GuardedRunner)
	return guarded
}

// updatesNeedWork reports whether an update or a first installation is
// required: an installed system needs a newer release tag, a live USB system
// always needs the installation to the internal disk.
func updatesNeedWork(rt updater.Runtime, rel *updater.Release) bool {
	if rel == nil {
		return false
	}
	if rt.Installed {
		return updater.IsNewer(rt.Tag, rel.Tag)
	}
	return true
}

// initUpdatesState is called when the Updates app opens. It starts a GitHub
// check unless a job is already running.
func (m *MainModel) initUpdatesState() tea.Cmd {
	m.upd.initialized = true
	if m.upd.busy || m.upd.checking {
		return nil
	}
	return m.startUpdateCheck()
}

// startUpdateCheck asks GitHub for the newest release and reads the local boot
// state and (on a live system) the internal disks.
func (m *MainModel) startUpdateCheck() tea.Cmd {
	u := &m.upd
	lang := m.cfg.System.Language
	if u.busy || u.checking {
		return nil
	}
	svc := m.env.Updater
	if svc == nil || m.updatesLocked() {
		u.checked = true
		u.checking = false
		u.checkErr = i18n.T(lang, "System updates are disabled in preview mode.", "System-Updates sind im Vorschaumodus deaktiviert.")
		return nil
	}
	u.checking = true
	u.checkErr = ""
	u.errMsg = ""
	u.notice = ""
	repo := strings.TrimSpace(m.cfg.Updates.Repository)
	client := svc.HTTPClient()
	cmd := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		msg := updateCheckMsg{runtime: svc.Runtime(ctx)}
		if !msg.runtime.Installed {
			targets, err := svc.InstallTargets(ctx)
			if err != nil {
				msg.targetsErr = err.Error()
			} else {
				msg.targets = &targets
			}
		}
		rel, err := updater.Check(ctx, client, repo)
		if err != nil {
			msg.err = err
		} else {
			msg.release = rel
		}
		return msg
	}
	return m.withBusyTick(withSearchPause(m.cfg.Interface.Animations, cmd))
}

// updateUpdatesMsg handles the asynchronous messages of the update screen.
func (m *MainModel) updateUpdatesMsg(msg tea.Msg) (bool, tea.Cmd) {
	u := &m.upd
	lang := m.cfg.System.Language
	switch msg := msg.(type) {
	case updateCheckMsg:
		u.checking = false
		u.checked = true
		u.checkedAt = time.Now()
		u.runtime = msg.runtime
		u.targets = msg.targets
		u.targetsErr = msg.targetsErr
		if msg.err != nil {
			u.checkErr = msg.err.Error()
			u.release = nil
			m.env.logger().Warn("update check failed", "error", msg.err.Error())
			return true, nil
		}
		u.checkErr = ""
		u.release = msg.release
		// A different release invalidates an older download or result.
		if u.release != nil && !u.busy {
			if u.dl != nil && u.dl.Tag != u.release.Tag {
				u.dl = nil
			}
			if u.result != nil && u.result.Tag != u.release.Tag {
				u.result = nil
			}
		}
		return true, m.maybeAutoUpdate()
	case updateDownloadMsg:
		u.busy = false
		u.jobKind = ""
		u.progress = nil
		u.cancel = nil
		if msg.err != nil {
			if errors.Is(msg.err, context.Canceled) {
				u.applyWhenDone = false
				u.notice = i18n.T(lang, "The download was canceled.", "Der Download wurde abgebrochen.")
				return true, nil
			}
			u.applyWhenDone = false
			u.errMsg = msg.err.Error()
			return true, nil
		}
		u.dl = msg.dl
		u.errMsg = ""
		if u.applyWhenDone {
			u.applyWhenDone = false
			return true, m.startUpdateApply()
		}
		u.notice = i18n.T(lang, "The ISO image was downloaded and verified. Press Enter to install it and restart the PC.", "Das ISO-Abbild wurde heruntergeladen und geprüft. Drücke Enter, um es zu installieren und den PC neu zu starten.")
		return true, nil
	case updateApplyMsg:
		u.busy = false
		u.jobKind = ""
		u.progress = nil
		if msg.err != nil {
			u.errMsg = msg.err.Error()
			u.notice = ""
			m.env.logger().Warn("applying update failed", "error", msg.err.Error())
			return true, nil
		}
		u.result = msg.res
		u.errMsg = ""
		u.notice = ""
		// The applied image and the verified download are no longer needed.
		if u.dl != nil {
			_ = os.Remove(u.dl.Path)
			u.dl = nil
		}
		if msg.res.Mode == updater.ApplyModeInstall {
			// Restarting while the USB stick is still attached could boot the
			// live stick again. The PC waits until the stick is removed and
			// the user presses Enter.
			u.rebootAt = time.Time{}
		} else {
			u.rebootAt = time.Now().Add(updateRebootDelay)
		}
		return true, nil
	case updateRebootMsg:
		u.busy = false
		u.jobKind = ""
		u.rebootBusy = false
		if msg.err != nil {
			u.rebootAt = time.Time{}
			u.errMsg = i18n.T(lang, "The restart could not be started: ", "Der Neustart konnte nicht gestartet werden: ") + msg.err.Error()
			return true, nil
		}
		u.rebootSent = true
		return true, nil
	}
	return false, nil
}

// maybeAutoUpdate starts the automatic flow after a successful check: when
// automatic updates are enabled and an update or first installation is
// needed, the ISO is downloaded, applied and the PC restarts.
func (m *MainModel) maybeAutoUpdate() tea.Cmd {
	u := &m.upd
	if u.busy || u.checking || !u.checked || u.checkErr != "" || u.release == nil || u.errMsg != "" || u.result != nil {
		return nil
	}
	if !(m.focusContent && m.activeTarget == targetUpdates) {
		return nil
	}
	if !m.cfg.Updates.AutoCheck || !updatesNeedWork(u.runtime, u.release) {
		return nil
	}
	if u.dl != nil && u.dl.Tag == u.release.Tag {
		return nil
	}
	if m.updatesLocked() {
		return nil
	}
	if !u.runtime.Installed && u.targets != nil && u.targets.Auto == nil && len(u.targets.Candidates) > 1 && u.diskChoice == nil {
		// More than one internal disk: ask before anything is downloaded.
		u.disks = u.targets.Candidates
		// A disk with an old installation is listed first; preselect it.
		u.diskSel = 0
		u.choosingDisk = true
		return nil
	}
	return m.startUpdateDownload(true)
}

// startUpdateDownload downloads and verifies the ISO of the newest release.
// auto continues with applying and restarting as soon as the download is
// complete.
func (m *MainModel) startUpdateDownload(auto bool) tea.Cmd {
	u := &m.upd
	lang := m.cfg.System.Language
	svc := m.env.Updater
	if svc == nil || u.release == nil || u.busy || u.checking {
		return nil
	}
	if m.updatesLocked() {
		u.errMsg = i18n.T(lang, "System updates are disabled in preview mode.", "System-Updates sind im Vorschaumodus deaktiviert.")
		return nil
	}
	if !u.runtime.Installed {
		if u.targets == nil {
			if u.targetsErr != "" {
				u.errMsg = u.targetsErr
			} else {
				u.errMsg = i18n.T(lang, "No suitable internal disk was found. OldPC2Cloud needs an internal disk with at least 16 GiB.", "Es wurde keine geeignete interne Festplatte gefunden. OldPC2Cloud braucht eine interne Festplatte mit mindestens 16 GiB.")
			}
			return nil
		}
		if u.targets.Auto == nil && u.diskChoice == nil {
			if len(u.targets.Candidates) == 0 {
				u.errMsg = i18n.T(lang, "No suitable internal disk was found. OldPC2Cloud needs an internal disk with at least 16 GiB.", "Es wurde keine geeignete interne Festplatte gefunden. OldPC2Cloud braucht eine interne Festplatte mit mindestens 16 GiB.")
				return nil
			}
			u.disks = u.targets.Candidates
			if u.diskSel >= len(u.disks) {
				u.diskSel = 0
			}
			u.choosingDisk = true
			return nil
		}
	}
	if free, ok := updater.FreeBytes(m.env.Paths.StateDir()); ok && u.release.ISO.Size > 0 && free < uint64(u.release.ISO.Size)+256*1024*1024 {
		u.errMsg = fmt.Sprintf(i18n.T(lang, "Not enough free space for the download: %s available, %s needed.", "Nicht genug freier Speicher für den Download: %s verfügbar, %s benötigt."), formatBytes(free), formatBytes(uint64(u.release.ISO.Size)+256*1024*1024))
		return nil
	}
	rel := *u.release
	dir := filepath.Join(m.env.Paths.StateDir(), "updates")
	prog := &updater.Progress{}
	prog.SetPhase(updater.PhaseDownload)
	ctx, cancel := context.WithCancel(context.Background())
	u.progress = prog
	u.cancel = cancel
	u.busy = true
	u.jobKind = updJobDownload
	u.applyWhenDone = auto
	u.errMsg = ""
	u.notice = ""
	u.checkErr = ""
	client := svc.HTTPClient()
	return m.withBusyTick(func() tea.Msg {
		dl, err := updater.DownloadRelease(ctx, client, &rel, dir, prog)
		return updateDownloadMsg{dl: dl, err: err}
	})
}

// startUpdateApply installs the downloaded ISO: into the inactive slot on an
// installed system, or onto the chosen internal disk from a live USB system.
func (m *MainModel) startUpdateApply() tea.Cmd {
	u := &m.upd
	lang := m.cfg.System.Language
	svc := m.env.Updater
	if svc == nil || u.release == nil || u.busy || u.checking {
		return nil
	}
	if m.updatesLocked() {
		u.errMsg = i18n.T(lang, "System updates are disabled in preview mode.", "System-Updates sind im Vorschaumodus deaktiviert.")
		return nil
	}
	if u.dl == nil || u.dl.Tag != u.release.Tag {
		return m.startUpdateDownload(true)
	}
	diskPath := ""
	if !u.runtime.Installed {
		switch {
		case u.diskChoice != nil:
			diskPath = u.diskChoice.Path
		case u.targets != nil && u.targets.Auto != nil:
			diskPath = u.targets.Auto.Path
		case u.targets != nil && len(u.targets.Candidates) > 0:
			u.disks = u.targets.Candidates
			u.choosingDisk = true
			return nil
		default:
			u.errMsg = i18n.T(lang, "No suitable internal disk was found. OldPC2Cloud needs an internal disk with at least 16 GiB.", "Es wurde keine geeignete interne Festplatte gefunden. OldPC2Cloud braucht eine interne Festplatte mit mindestens 16 GiB.")
			return nil
		}
	}
	prog := &updater.Progress{}
	dl := *u.dl
	rel := *u.release
	u.progress = prog
	u.busy = true
	u.jobKind = updJobApply
	u.applyWhenDone = false
	u.errMsg = ""
	u.notice = ""
	u.rebootAt = time.Time{}
	u.rebootSent = false
	return m.withBusyTick(func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
		defer cancel()
		res, err := svc.Apply(ctx, &dl, &rel, diskPath, prog)
		return updateApplyMsg{res: res, err: err}
	})
}

// startUpdateReboot asks systemd to reboot into the new slot or installation.
func (m *MainModel) startUpdateReboot() tea.Cmd {
	u := &m.upd
	if u.rebootBusy || u.rebootSent || u.jobKind == updJobReboot {
		return nil
	}
	mgr := m.env.System
	u.busy = true
	u.jobKind = updJobReboot
	u.rebootBusy = true
	return m.withBusyTick(func() tea.Msg {
		if mgr == nil {
			return updateRebootMsg{err: errors.New("system service is not available")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return updateRebootMsg{err: mgr.Reboot(ctx)}
	})
}

// updatesTick starts the restart when the short pause after a successful
// install has passed.
func (m *MainModel) updatesTick() tea.Cmd {
	u := &m.upd
	if u.result == nil || u.rebootAt.IsZero() || u.rebootBusy || u.rebootSent {
		return nil
	}
	if time.Now().Before(u.rebootAt) {
		return nil
	}
	return m.startUpdateReboot()
}

// activateUpdateAction runs the main action of the Enter key.
func (m *MainModel) activateUpdateAction() tea.Cmd {
	u := &m.upd
	if u.checking || u.busy || u.rebootSent {
		return nil
	}
	if u.result != nil {
		// Installed: Enter restarts (after a first installation once the USB
		// stick has been removed) or retries a failed restart.
		return m.startUpdateReboot()
	}
	if u.checkErr != "" || u.release == nil || !updatesNeedWork(u.runtime, u.release) {
		return m.startUpdateCheck()
	}
	if u.dl != nil && u.dl.Tag == u.release.Tag {
		return m.startUpdateApply()
	}
	return m.startUpdateDownload(true)
}

// updateUpdatesKey handles the keys of the Updates screen. back=true asks to
// leave the screen.
func (m *MainModel) updateUpdatesKey(msg tea.KeyMsg) (bool, tea.Cmd) {
	u := &m.upd
	key := msg.String()
	if u.busy {
		if u.jobKind == updJobDownload {
			switch key {
			case "enter":
				u.applyWhenDone = true
			case "esc", "backspace":
				if u.cancel != nil {
					u.cancel()
				}
			}
		}
		return false, nil
	}
	if u.choosingDisk {
		switch key {
		case "up", "k":
			if u.diskSel > 0 {
				u.diskSel--
			}
		case "down", "j":
			if u.diskSel < len(u.disks)-1 {
				u.diskSel++
			}
		case "enter":
			if u.diskSel >= 0 && u.diskSel < len(u.disks) {
				d := u.disks[u.diskSel]
				u.diskChoice = &d
				u.choosingDisk = false
				return false, m.startUpdateDownload(true)
			}
		case "esc", "backspace":
			u.choosingDisk = false
		}
		return false, nil
	}
	switch key {
	case "esc", "backspace":
		return true, nil
	case "r":
		return false, m.startUpdateCheck()
	case "enter":
		return false, m.activateUpdateAction()
	}
	return false, nil
}

// updatePhaseLabel translates a progress phase code.
func updatePhaseLabel(code, lang string) string {
	switch code {
	case updater.PhaseDownload:
		return i18n.T(lang, "Downloading the ISO image...", "ISO-Abbild wird heruntergeladen...")
	case updater.PhaseVerify:
		return i18n.T(lang, "Checking the SHA-256 checksum...", "SHA-256-Prüfsumme wird geprüft...")
	case updater.PhasePrepare:
		return i18n.T(lang, "Preparing the update...", "Update wird vorbereitet...")
	case updater.PhasePartition:
		return i18n.T(lang, "Partitioning the internal disk...", "Interne Festplatte wird partitioniert...")
	case updater.PhaseFormat:
		return i18n.T(lang, "Formatting partitions...", "Partitionen werden formatiert...")
	case updater.PhaseMount:
		return i18n.T(lang, "Mounting partitions...", "Partitionen werden eingehängt...")
	case updater.PhaseExtract:
		return i18n.T(lang, "Unpacking the ISO image...", "ISO-Abbild wird entpackt...")
	case updater.PhaseCopy:
		return i18n.T(lang, "Copying saved settings and data...", "Gespeicherte Einstellungen und Daten werden übernommen...")
	case updater.PhaseBootloader:
		return i18n.T(lang, "Installing the boot loader...", "Bootloader wird installiert...")
	case updater.PhaseApply:
		return i18n.T(lang, "Writing the boot configuration...", "Startkonfiguration wird geschrieben...")
	case updater.PhaseSync:
		return i18n.T(lang, "Writing data to disk...", "Daten werden auf die Festplatte geschrieben...")
	default:
		return i18n.T(lang, "Working...", "Wird bearbeitet...")
	}
}

func (m *MainModel) updatesSpinner(preview bool) string {
	frame := m.frame
	if !m.cfg.Interface.Animations || preview {
		frame = -1
	}
	return spinnerFrame(frame)
}

// renderUpdates draws the Updates app.
func (m *MainModel) renderUpdates(w, h int, preview bool, lang string) string {
	s := m.styles
	u := &m.upd
	lines := []string{""}
	if preview || !u.initialized {
		intro := i18n.T(lang,
			"Updates loads the newest ISO image from the GitHub Releases of the configured repository, installs it on the internal disk and restarts the PC.",
			"Aktualisierungen lädt das neueste ISO-Abbild aus den GitHub-Releases des eingestellten Repositorys, installiert es auf der internen Festplatte und startet den PC neu.")
		for _, l := range wrapText(intro, w-6) {
			lines = append(lines, "  "+s.muted().Render(l))
		}
		lines = append(lines, "")
		for _, l := range wrapText(i18n.T(lang,
			"Open Updates from the menu to check GitHub and install the newest version.",
			"Öffne Aktualisierungen im Menü, um GitHub zu prüfen und die neueste Version zu installieren."), w-6) {
			lines = append(lines, "  "+s.muted().Render(l))
		}
		return strings.Join(lines, "\n")
	}

	repo := strings.TrimSpace(m.cfg.Updates.Repository)
	anim := m.cfg.Interface.Animations && !preview
	status := ""
	switch {
	case u.checking:
		status = s.sectionLabel(m.updatesSpinner(preview) + " " + i18n.T(lang, "Checking GitHub for a new release...", "GitHub wird nach einem neuen Release durchsucht..."))
	case !u.checkedAt.IsZero() && u.checkErr == "":
		status = s.muted().Render(fmt.Sprintf(i18n.T(lang, "Checked at %s", "Geprüft um %s"), u.checkedAt.Local().Format("15:04:05")))
	}
	if status != "" {
		lines = append(lines, "  "+status)
		if u.checking {
			lines = append(lines, "  "+s.searchBar(m.frame, w-8, anim))
		}
	}

	labelW := 16
	// Installed version and boot location.
	versionText := u.runtime.Tag
	if u.runtime.Installed {
		versionText += fmt.Sprintf(i18n.T(lang, "  (slot %s, internal disk)", "  (Slot %s, interne Festplatte)"), strings.ToUpper(u.runtime.Slot))
	} else {
		versionText += i18n.T(lang, "  (live USB stick, not installed)", "  (Live-USB-Stick, nicht installiert)")
	}
	if u.runtime.Tag == "" {
		versionText = i18n.T(lang, "unknown", "unbekannt")
	}
	lines = append(lines, kvLines(i18n.T(lang, "Installed", "Installiert"), versionText, labelW, w, s)...)
	newest := "–"
	if u.release != nil {
		newest = u.release.Tag
		if u.release.ISO.Size > 0 {
			newest += "  (" + formatBytes(uint64(u.release.ISO.Size)) + ")"
		}
		if !u.release.PublishedAt.IsZero() {
			newest += "  -  " + u.release.PublishedAt.Local().Format("2006-01-02 15:04")
		}
	}
	lines = append(lines, kvLines(i18n.T(lang, "Newest release", "Neueste Version"), newest, labelW, w, s)...)
	lines = append(lines, kvLines(i18n.T(lang, "Source", "Quelle"), fmt.Sprintf("github.com/%s  -  %s: %s", repo, i18n.T(lang, "channel", "Kanal"), m.cfg.Updates.Channel), labelW, w, s)...)
	lines = append(lines, "")

	// Errors and notices.
	if u.checkErr != "" {
		lines = append(lines, s.errorLines(i18n.T(lang, "GitHub check failed: ", "GitHub-Prüfung fehlgeschlagen: ")+u.checkErr, w)...)
	}
	if u.errMsg != "" {
		lines = append(lines, s.errorLines(u.errMsg, w)...)
	}
	if u.notice != "" {
		for _, l := range wrapText(u.notice, w-6) {
			lines = append(lines, "  "+s.success().Render(l))
		}
	}

	bar := func(pct float64) string {
		barW := w - 8
		if barW > 48 {
			barW = 48
		}
		if barW < 8 {
			barW = 8
		}
		return s.bar(pct, barW, s.T.Accent)
	}

	// Progress of a running job.
	if u.busy {
		lines = append(lines, "  "+s.sectionLabel(m.updatesSpinner(preview)+" "+m.updateBusyText(lang)))
		if u.progress == nil {
			lines = append(lines, "  "+s.searchBar(m.frame, w-8, anim))
		}
		if u.progress != nil {
			phase, done, total := u.progress.Snapshot()
			phaseText := updatePhaseLabel(phase, lang)
			if u.jobKind == updJobDownload && phase == updater.PhaseDownload && total > 0 {
				pct := float64(done) * 100 / float64(total)
				lines = append(lines, "  "+s.text().Render(fmt.Sprintf("%s  %s / %s  (%.0f%%)", phaseText, formatBytes(uint64(done)), formatBytes(uint64(total)), pct)))
				lines = append(lines, "  "+bar(pct))
			} else if total > 0 && done > 0 {
				pct := float64(done) * 100 / float64(total)
				lines = append(lines, "  "+s.text().Render(fmt.Sprintf("%s  %s / %s", phaseText, formatBytes(uint64(done)), formatBytes(uint64(total)))))
				lines = append(lines, "  "+bar(pct))
			} else {
				lines = append(lines, "  "+s.muted().Render(phaseText))
			}
		}
		if u.jobKind == updJobDownload && u.applyWhenDone {
			for _, l := range wrapText(i18n.T(lang, "The update is applied and the PC restarts automatically after the download.", "Das Update wird nach dem Download automatisch angewendet und der PC neu gestartet."), w-6) {
				lines = append(lines, "  "+s.muted().Render(l))
			}
		}
	}

	// Disk choice for the first installation.
	if u.choosingDisk && !u.busy {
		lines = append(lines, "  "+s.sectionLabel(i18n.T(lang, "Choose the internal disk. All data on it will be erased:", "Wähle die interne Festplatte. Alle Daten darauf werden gelöscht:")))
		for i, d := range u.disks {
			row := fmt.Sprintf("%s  %s  %s", d.Path, strings.TrimSpace(d.Model), formatBytes(d.Size))
			if i == u.diskSel && m.cfg.Interface.Animations && !preview {
				row = s.pulseGlyph("›", m.frame) + " " + row
			}
			lines = append(lines, s.option(row, i == u.diskSel, true, w))
		}
		lines = append(lines, "")
	}

	// Result and restart countdown.
	if u.result != nil {
		tag := u.result.Tag
		if tag == "" {
			tag = i18n.T(lang, "new version", "neue Version")
		}
		if u.rebootSent {
			lines = append(lines, "  "+s.accentBold().Render(i18n.T(lang, "Restart requested. The PC is restarting into the new version...", "Neustart angefordert. Der PC startet in die neue Version neu...")))
		} else if u.busy && u.jobKind == updJobReboot {
			lines = append(lines, "  "+s.accentBold().Render(m.updatesSpinner(preview)+" "+i18n.T(lang, "Asking systemd to restart the PC...", "systemd wird zum Neustart des PCs aufgefordert...")))
		} else {
			lines = append(lines, "  "+s.success().Render(fmt.Sprintf(i18n.T(lang, "%s was installed successfully.", "%s wurde erfolgreich installiert."), tag)))
			switch {
			case u.result.Mode == updater.ApplyModeInstall && u.rebootAt.IsZero():
				// After a first installation the live USB stick must be removed
				// before the restart, otherwise the PC boots the stick again.
				for _, l := range wrapText(i18n.T(lang, "Remove the USB stick now, then press Enter to restart the PC from the internal disk.", "Ziehe jetzt den USB-Stick ab und drücke dann Enter, um den PC von der internen Festplatte neu zu starten."), w-6) {
					lines = append(lines, "  "+s.accentBold().Render(l))
				}
			case u.rebootAt.IsZero():
				lines = append(lines, "  "+s.muted().Render(i18n.T(lang, "Press Enter to try the restart again.", "Drücke Enter, um den Neustart erneut zu versuchen.")))
			default:
				remaining := int(time.Until(u.rebootAt).Seconds() + 0.999)
				if remaining < 0 {
					remaining = 0
				}
				lines = append(lines, "  "+s.accentBold().Render(fmt.Sprintf(i18n.T(lang, "The PC restarts automatically in %d s...", "Der PC startet in %d s automatisch neu..."), remaining)))
			}
		}
		lines = append(lines, "")
	}

	// Main action row when idle.
	if !u.busy && !u.choosingDisk && u.result == nil {
		switch {
		case u.checking:
			// Status line already shows the check.
		case u.checkErr != "" || (u.checked && u.release == nil):
			lines = append(lines, s.option(i18n.T(lang, "Enter: Check GitHub again", "Enter: GitHub erneut prüfen"), true, true, w))
		case u.release != nil && updatesNeedWork(u.runtime, u.release):
			action := ""
			switch {
			case u.dl != nil && u.dl.Tag == u.release.Tag:
				action = fmt.Sprintf(i18n.T(lang, "Enter: Install %s and restart the PC", "Enter: %s installieren und den PC neu starten"), u.release.Tag)
			case !u.runtime.Installed:
				action = fmt.Sprintf(i18n.T(lang, "Enter: Install %s on the internal disk and restart the PC", "Enter: %s auf der internen Festplatte installieren und den PC neu starten"), u.release.Tag)
			default:
				action = fmt.Sprintf(i18n.T(lang, "Enter: Install %s and restart the PC", "Enter: %s installieren und den PC neu starten"), u.release.Tag)
			}
			if m.cfg.Interface.Animations && !preview {
				action = s.pulseGlyph("›", m.frame) + " " + action
			}
			lines = append(lines, s.option(action, true, true, w))
			if !u.runtime.Installed {
				for _, l := range wrapText(i18n.T(lang, "The PC is currently running from the USB stick. The ISO image is unpacked onto the internal disk, GRUB is installed and the PC then boots from the internal disk without the USB stick.", "Der PC läuft gerade vom USB-Stick. Das ISO-Abbild wird auf der internen Festplatte entpackt, GRUB installiert und der PC startet danach ohne USB-Stick von der internen Festplatte."), w-6) {
					lines = append(lines, "  "+s.muted().Render(l))
				}
			}
		case u.release != nil:
			lines = append(lines, "  "+s.success().Render(i18n.T(lang, "OldPC2Cloud is up to date.", "OldPC2Cloud ist aktuell.")))
			lines = append(lines, "  "+s.muted().Render(i18n.T(lang, "Press R to check GitHub again.", "Drücke R, um GitHub erneut zu prüfen.")))
		case u.targetsErr != "" && !u.runtime.Installed:
			lines = append(lines, s.errorLines(i18n.T(lang, "The internal disks could not be read: ", "Die internen Festplatten konnten nicht gelesen werden: ")+u.targetsErr, w)...)
		}
	}
	return strings.Join(sliceForView(lines, h, 0), "\n")
}

// updateBusyText describes the running job.
func (m *MainModel) updateBusyText(lang string) string {
	u := &m.upd
	switch u.jobKind {
	case updJobDownload:
		return i18n.T(lang, "Downloading and verifying the ISO image...", "ISO-Abbild wird heruntergeladen und geprüft...")
	case updJobApply:
		if u.runtime.Installed {
			return i18n.T(lang, "Applying the update to the inactive slot...", "Update wird in den freien Slot geschrieben...")
		}
		return i18n.T(lang, "Installing OldPC2Cloud on the internal disk...", "OldPC2Cloud wird auf der internen Festplatte installiert...")
	case updJobReboot:
		return i18n.T(lang, "Restarting the PC...", "PC wird neu gestartet...")
	}
	return ""
}

// updatesFooter returns the key hints of the Updates screen.
func (m *MainModel) updatesFooter(lang string) string {
	s := m.styles
	u := &m.upd
	if u.busy {
		if u.jobKind == updJobDownload {
			if u.applyWhenDone {
				return s.keyHints("Esc|" + i18n.T(lang, "Cancel", "Abbrechen"))
			}
			return s.keyHints(
				"Enter|"+i18n.T(lang, "Apply after download", "Danach automatisch anwenden"),
				"Esc|"+i18n.T(lang, "Cancel", "Abbrechen"),
			)
		}
		return s.muted().Render(i18n.T(lang, "Please wait - do not switch off the PC.", "Bitte warten - den PC nicht ausschalten."))
	}
	if u.choosingDisk {
		return s.keyHints("↑↓|"+i18n.T(lang, "Select", "Auswählen"), "Enter|"+i18n.T(lang, "Install on this disk", "Auf dieser Festplatte installieren"), "Esc|"+i18n.T(lang, "Back", "Zurück"))
	}
	if u.rebootSent {
		return s.muted().Render(i18n.T(lang, "Please wait - the PC restarts into the new version.", "Bitte warten - der PC startet in die neue Version neu."))
	}
	if u.result != nil {
		return s.keyHints("Enter|"+i18n.T(lang, "Restart now", "Jetzt neu starten"), "Esc|"+i18n.T(lang, "Back", "Zurück"))
	}
	enter := i18n.T(lang, "Check again", "Erneut prüfen")
	if u.release != nil && updatesNeedWork(u.runtime, u.release) {
		if u.dl != nil && u.dl.Tag == u.release.Tag {
			enter = i18n.T(lang, "Install and restart", "Installieren und neu starten")
		} else {
			enter = i18n.T(lang, "Install / Update", "Installieren / Aktualisieren")
		}
	}
	return s.keyHints("Enter|"+enter, "R|"+i18n.T(lang, "Check now", "Jetzt prüfen"), "Esc|"+i18n.T(lang, "Back", "Zurück"))
}
