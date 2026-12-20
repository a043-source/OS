// Package updater implements the system update pipeline of OldPC2Cloud: it
// finds the newest ISO in the GitHub Releases of the configured repository,
// downloads and verifies it, installs it to the internal disk (first
// installation from a live USB) or into the inactive A/B slot (installed
// system) and prepares the next boot with GRUB.
package updater

import "sync/atomic"

// Phase codes stored in Progress. The UI maps them to translated text.
const (
	PhaseDownload   = "download"
	PhaseVerify     = "verify"
	PhasePrepare    = "prepare"
	PhasePartition  = "partition"
	PhaseFormat     = "format"
	PhaseMount      = "mount"
	PhaseExtract    = "extract"
	PhaseCopy       = "copy"
	PhaseBootloader = "bootloader"
	PhaseApply      = "apply"
	PhaseSync       = "sync"
)

// Progress is a lock-free progress value shared between a background update
// job and the UI tick. A nil Progress is valid and ignores every call.
type Progress struct {
	phase atomic.Value
	done  atomic.Int64
	total atomic.Int64
}

// SetPhase stores the current phase code.
func (p *Progress) SetPhase(phase string) {
	if p == nil {
		return
	}
	p.phase.Store(phase)
}

// Phase returns the current phase code.
func (p *Progress) Phase() string {
	if p == nil {
		return ""
	}
	if v, ok := p.phase.Load().(string); ok {
		return v
	}
	return ""
}

// Set replaces the byte counters.
func (p *Progress) Set(done, total int64) {
	if p == nil {
		return
	}
	p.done.Store(done)
	p.total.Store(total)
}

// Add increases the done counter.
func (p *Progress) Add(n int64) {
	if p == nil {
		return
	}
	p.done.Add(n)
}

// Snapshot returns phase, done bytes and total bytes.
func (p *Progress) Snapshot() (phase string, done, total int64) {
	if p == nil {
		return "", 0, 0
	}
	return p.Phase(), p.done.Load(), p.total.Load()
}
