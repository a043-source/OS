package system

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func approx(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

func TestParseCPUSample(t *testing.T) {
	s, err := parseCPUSample("cpu  450 0 150 900 100 0 0 0 0 0")
	if err != nil {
		t.Fatalf("parseCPUSample: %v", err)
	}
	if s.total != 1600 || s.idle != 1000 {
		t.Errorf("sample = %+v, want total=1600 idle=1000", s)
	}
	// Short lines are padded with zeroes.
	s, err = parseCPUSample("cpu 10 20 30 40")
	if err != nil {
		t.Fatalf("short sample: %v", err)
	}
	if s.total != 100 || s.idle != 40 {
		t.Errorf("short sample = %+v, want total=100 idle=40", s)
	}
	for _, bad := range []string{"", "cpu", "cpu 1 2", "cpu a b c d e", "intr 1 2 3 4 5", "cpu -1 0 0 0 0"} {
		if _, err := parseCPUSample(bad); err == nil {
			t.Errorf("parseCPUSample(%q) unexpectedly succeeded", bad)
		}
	}
}

func TestCPUPercentBetween(t *testing.T) {
	prev := cpuSample{total: 1000, idle: 800}
	cur := cpuSample{total: 1600, idle: 1000}
	if got := cpuPercentBetween(prev, cur); !approx(got, 66.6667, 0.001) {
		t.Errorf("cpu percent = %v, want 66.6667", got)
	}
	// No delta yields zero rather than NaN.
	if got := cpuPercentBetween(cur, cur); got != 0 {
		t.Errorf("same sample percent = %v, want 0", got)
	}
	if got := cpuPercentBetween(cur, prev); got != 0 {
		t.Errorf("counter reset percent = %v, want 0", got)
	}
	// Idle counters that do not grow clamp to 0% busy.
	if got := cpuPercentBetween(cpuSample{total: 100, idle: 90}, cpuSample{total: 200, idle: 90}); got != 100 {
		t.Errorf("clamped busy percent = %v, want 100", got)
	}
	if got := cpuPercentBetween(cpuSample{total: 100, idle: 10}, cpuSample{total: 200, idle: 200}); got != 0 {
		t.Errorf("idle-delta-overflow percent = %v, want 0", got)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newFixtureCollector(t *testing.T) (*Collector, string) {
	t.Helper()
	tmp := t.TempDir()
	proc := filepath.Join(tmp, "proc")
	writeFile(t, filepath.Join(proc, "stat"), "cpu  450 0 150 900 100 0 0 0 0 0\ncpu0 1 2 3 4\n")
	writeFile(t, filepath.Join(proc, "meminfo"),
		"MemTotal:        8388608 kB\nMemFree:         1000000 kB\nMemAvailable:    3145728 kB\nBuffers:          100000 kB\nCached:           200000 kB\nSwapTotal:       2097152 kB\nSwapFree:        1048576 kB\n")
	writeFile(t, filepath.Join(proc, "loadavg"), "0.50 0.75 1.00 1/123 4567\n")
	writeFile(t, filepath.Join(proc, "uptime"), "3661.50 7000.00\n")
	writeFile(t, filepath.Join(proc, "cpuinfo"), "processor\t: 0\nvendor_id\t: GenuineTest\nmodel name\t: Test CPU Model 3000\n")
	writeFile(t, filepath.Join(proc, "sys", "kernel", "osrelease"), "6.12.0-test\n")
	osRelease := filepath.Join(tmp, "os-release")
	writeFile(t, osRelease, "NAME=\"Debian GNU/Linux\"\nPRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\n")
	mounts := filepath.Join(tmp, "mounts")
	writeFile(t, mounts, strings.Join([]string{
		"/dev/sda1 / ext4 rw,relatime 0 0",
		"tmpfs /run tmpfs rw,nosuid,nodev 0 0",
		"/dev/sda2 /home ext4 ro,relatime 0 0",
		`/dev/sdb1 /media/My\040Disk ext4 rw 0 0`,
		"garbage line",
		"/dev/zero /zero ext4 rw 0 0",
		"/dev/broken /broken ext4 rw 0 0",
	}, "\n"))

	fixedNow := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	c := &Collector{
		procDir:         proc,
		osReleasePath:   osRelease,
		mountsPath:      mounts,
		now:             func() time.Time { return fixedNow },
		cpuSampleDelay:  0,
		previousCPU:     cpuSample{total: 1000, idle: 800},
		havePreviousCPU: true,
		statfs: func(path string, buf *syscall.Statfs_t) error {
			switch path {
			case "/":
				*buf = syscall.Statfs_t{Blocks: 1000, Bfree: 400, Bavail: 350, Bsize: 4096}
			case "/run":
				*buf = syscall.Statfs_t{Blocks: 50, Bfree: 49, Bavail: 49, Bsize: 4096}
			case "/home":
				*buf = syscall.Statfs_t{Blocks: 100, Bfree: 20, Bavail: 10, Bsize: 4096}
			case "/media/My Disk":
				*buf = syscall.Statfs_t{Blocks: 10, Bfree: 5, Bavail: 3, Bsize: 4096}
			case "/zero":
				*buf = syscall.Statfs_t{Blocks: 0, Bfree: 0, Bavail: 0, Bsize: 4096}
			default:
				return os.ErrNotExist
			}
			return nil
		},
	}
	return c, tmp
}

func TestCollectorCollectsRealFixtureData(t *testing.T) {
	c, _ := newFixtureCollector(t)
	snap, err := c.Collect(false)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if !approx(snap.CPUPercent, 66.6667, 0.001) {
		t.Errorf("CPUPercent = %v, want 66.6667", snap.CPUPercent)
	}
	if snap.CPUCores <= 0 || snap.Architecture == "" {
		t.Errorf("architecture/cores missing: %+v", snap)
	}
	if snap.CPUModel != "Test CPU Model 3000" {
		t.Errorf("CPUModel = %q", snap.CPUModel)
	}
	if snap.OSName != "Debian GNU/Linux 13 (trixie)" {
		t.Errorf("OSName = %q", snap.OSName)
	}
	if snap.KernelVersion != "6.12.0-test" {
		t.Errorf("KernelVersion = %q", snap.KernelVersion)
	}
	if snap.Hostname == "" {
		t.Error("Hostname is empty")
	}
	wantMemTotal := uint64(8) * 1024 * 1024 * 1024
	wantMemUsed := uint64(5) * 1024 * 1024 * 1024
	if snap.Memory.TotalBytes != wantMemTotal || snap.Memory.UsedBytes != wantMemUsed || snap.Memory.AvailableBytes != 3*1024*1024*1024 {
		t.Errorf("memory = %+v", snap.Memory)
	}
	if !approx(snap.Memory.UsedPercent, 62.5, 0.0001) {
		t.Errorf("memory percent = %v", snap.Memory.UsedPercent)
	}
	if snap.Memory.SwapTotalBytes != 2*1024*1024*1024 || snap.Memory.SwapUsedBytes != 1024*1024*1024 {
		t.Errorf("swap = %+v", snap.Memory)
	}
	if snap.Load1 != 0.5 || snap.Load5 != 0.75 || snap.Load15 != 1.0 {
		t.Errorf("load = %v %v %v", snap.Load1, snap.Load5, snap.Load15)
	}
	if snap.Uptime != time.Hour+time.Minute+1500*time.Millisecond {
		t.Errorf("Uptime = %v", snap.Uptime)
	}
	if !snap.BootTime.Equal(snap.CollectedAt.Add(-snap.Uptime)) || !snap.CollectedAt.Equal(time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("boot/collected time wrong: %v %v", snap.BootTime, snap.CollectedAt)
	}
	// tmpfs /run is hidden, /zero (zero total) and /broken (statfs error) are skipped.
	if len(snap.Filesystems) != 3 {
		t.Fatalf("filesystems = %+v, want 3", snap.Filesystems)
	}
	if snap.Filesystems[0].Mount != "/" || snap.Filesystems[0].Device != "/dev/sda1" {
		t.Errorf("root not first: %+v", snap.Filesystems[0])
	}
	root := snap.RootFilesystem
	if root.TotalBytes != 1000*4096 || root.UsedBytes != 600*4096 || root.FreeBytes != 400*4096 {
		t.Errorf("root usage = %+v", root)
	}
	if !approx(root.UsedPercent, 600.0/950.0*100, 0.001) {
		t.Errorf("root percent = %v", root.UsedPercent)
	}
	if root.ReadOnly || root.Virtual {
		t.Errorf("root flags wrong: %+v", root)
	}
	home := snap.Filesystems[1]
	if home.Mount != "/home" || !home.ReadOnly || home.UsedBytes != 80*4096 {
		t.Errorf("home = %+v", home)
	}
	disk := snap.Filesystems[2]
	if disk.Mount != "/media/My Disk" || disk.Device != "/dev/sdb1" {
		t.Errorf("escaped mount not unescaped or sorted: %+v", disk)
	}
	if !approx(disk.UsedPercent, 5.0/8.0*100, 0.001) {
		t.Errorf("disk percent = %v", disk.UsedPercent)
	}

	// Virtual filesystems appear when requested, and the previous CPU sample
	// advances to the sample just read.
	snap2, err := c.Collect(true)
	if err != nil {
		t.Fatalf("Collect(true): %v", err)
	}
	if len(snap2.Filesystems) != 4 {
		t.Fatalf("virtual filesystem missing: %+v", snap2.Filesystems)
	}
	foundRun := false
	for _, fs := range snap2.Filesystems {
		if fs.Mount == "/run" {
			foundRun = true
			if !fs.Virtual || fs.TotalBytes != 50*4096 {
				t.Errorf("virtual fs wrong: %+v", fs)
			}
		}
	}
	if !foundRun {
		t.Error("tmpfs /run not listed with showVirtual=true")
	}
	if snap2.CPUPercent != 0 {
		t.Errorf("CPU percent without new ticker delta = %v, want 0", snap2.CPUPercent)
	}
	if c.previousCPU.total != 1600 {
		t.Errorf("previous CPU sample not updated: %+v", c.previousCPU)
	}
}

func TestCollectorErrorsOnMissingKernelFiles(t *testing.T) {
	c := &Collector{procDir: t.TempDir(), osReleasePath: filepath.Join(t.TempDir(), "os-release"), mountsPath: filepath.Join(t.TempDir(), "mounts"), cpuSampleDelay: 0, now: time.Now, statfs: syscall.Statfs}
	if _, err := c.Collect(false); err == nil || !strings.Contains(err.Error(), "CPU") {
		t.Errorf("missing /proc/stat error = %v", err)
	}
	tmp := t.TempDir()
	writeFile(t, filepath.Join(tmp, "stat"), "cpu 1 2 3 4 5\n")
	c.procDir = tmp
	if _, err := c.Collect(false); err == nil || !strings.Contains(err.Error(), "memory") {
		t.Errorf("missing /proc/meminfo error = %v", err)
	}
	writeFile(t, filepath.Join(tmp, "meminfo"), "MemTotal: 1000 kB\nMemAvailable: 500 kB\n")
	if _, err := c.Collect(false); err == nil || !strings.Contains(err.Error(), "uptime") {
		t.Errorf("missing /proc/uptime error = %v", err)
	}
}

func TestMemoryFallbackWithoutMemAvailable(t *testing.T) {
	tmp := t.TempDir()
	writeFile(t, filepath.Join(tmp, "meminfo"),
		"MemTotal: 400 kB\nMemFree: 100 kB\nBuffers: 50 kB\nCached: 150 kB\n")
	mem, err := (&Collector{procDir: tmp}).memory()
	if err != nil {
		t.Fatalf("memory: %v", err)
	}
	if mem.TotalBytes != 400*1024 || mem.AvailableBytes != 300*1024 || mem.UsedBytes != 100*1024 {
		t.Errorf("fallback memory = %+v", mem)
	}
	if !approx(mem.UsedPercent, 25, 0.0001) {
		t.Errorf("fallback percent = %v", mem.UsedPercent)
	}
	if mem.SwapTotalBytes != 0 || mem.SwapUsedBytes != 0 {
		t.Errorf("swap without fields = %+v", mem)
	}
	writeFile(t, filepath.Join(tmp, "meminfo"), "MemFree: 100 kB\n")
	if _, err := (&Collector{procDir: tmp}).memory(); err == nil {
		t.Error("missing MemTotal must fail")
	}
}

func TestFirstCPUSampleTakesSecondReading(t *testing.T) {
	tmp := t.TempDir()
	writeFile(t, filepath.Join(tmp, "stat"), "cpu 100 0 50 850 0 0 0 0\n")
	c := &Collector{procDir: tmp, cpuSampleDelay: time.Millisecond, now: time.Now}
	pct, err := c.cpuPercent()
	if err != nil {
		t.Fatalf("cpuPercent: %v", err)
	}
	if pct != 0 || !c.havePreviousCPU {
		t.Errorf("first reading equal samples: pct=%v havePrev=%v", pct, c.havePreviousCPU)
	}
	// Simulate a changed second reading by updating only the current sample.
	c.previousCPU = cpuSample{total: 1000, idle: 800}
	writeFile(t, filepath.Join(tmp, "stat"), "cpu 450 0 150 900 100 0 0 0\n")
	pct, err = c.cpuPercent()
	if err != nil {
		t.Fatalf("cpuPercent second: %v", err)
	}
	if !approx(pct, 66.6667, 0.001) {
		t.Errorf("measured CPU percent = %v", pct)
	}
}

func TestParseFilesystemsDeduplicatesAndFilters(t *testing.T) {
	data := []byte(strings.Join([]string{
		"/dev/a /mnt/data vfat rw 0 0",
		"/dev/a /mnt/data ext4 rw 0 0",
		"proc /proc proc rw 0 0",
		"sysfs /sys sysfs rw 0 0",
	}, "\n"))
	statfs := func(path string, buf *syscall.Statfs_t) error {
		switch path {
		case "/mnt/data":
			*buf = syscall.Statfs_t{Blocks: 100, Bfree: 25, Bavail: 25, Bsize: 1024}
		case "/proc":
			*buf = syscall.Statfs_t{Blocks: 10, Bfree: 0, Bavail: 0, Bsize: 4096}
		default:
			*buf = syscall.Statfs_t{Blocks: 10, Bfree: 10, Bavail: 10, Bsize: 4096}
		}
		return nil
	}
	got := parseFilesystems(data, false, statfs)
	if len(got) != 1 {
		t.Fatalf("got %+v, want only /mnt/data", got)
	}
	if got[0].Type != "ext4" || got[0].UsedBytes != 75*1024 || !approx(got[0].UsedPercent, 75, 0.0001) {
		t.Errorf("deduplicated filesystem = %+v", got[0])
	}
	all := parseFilesystems(data, true, statfs)
	if len(all) != 3 || all[0].Mount != "/mnt/data" {
		t.Fatalf("with virtual filesystems = %+v", all)
	}
}
