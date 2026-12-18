// Package system collects real host statistics and applies system settings.
package system

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Filesystem describes one mounted filesystem with real usage numbers.
type Filesystem struct {
	Device      string
	Mount       string
	Type        string
	Options     string
	TotalBytes  uint64
	UsedBytes   uint64
	FreeBytes   uint64
	UsedPercent float64
	Virtual     bool
	ReadOnly    bool
}

// MemoryStats contains real values from /proc/meminfo.
type MemoryStats struct {
	TotalBytes     uint64
	AvailableBytes uint64
	UsedBytes      uint64
	SwapTotalBytes uint64
	SwapUsedBytes  uint64
	UsedPercent    float64
}

// Snapshot is a consistent set of real host statistics for one refresh.
type Snapshot struct {
	Hostname       string
	OSName         string
	KernelVersion  string
	Architecture   string
	CPUModel       string
	CPUCores       int
	CPUPercent     float64
	Load1          float64
	Load5          float64
	Load15         float64
	Memory         MemoryStats
	RootFilesystem Filesystem
	Filesystems    []Filesystem
	Uptime         time.Duration
	BootTime       time.Time
	CollectedAt    time.Time
}

type cpuSample struct {
	total uint64
	idle  uint64
}

// Collector reads real statistics from procfs and statfs. It keeps the previous
// CPU sample so repeated Collect calls compute usage over the refresh interval.
type Collector struct {
	procDir         string
	osReleasePath   string
	mountsPath      string
	statfs          func(path string, buf *syscall.Statfs_t) error
	now             func() time.Time
	cpuSampleDelay  time.Duration
	previousCPU     cpuSample
	havePreviousCPU bool
}

// NewCollector returns a Collector bound to the host's /proc.
func NewCollector() *Collector {
	return &Collector{
		procDir:        "/proc",
		osReleasePath:  "/etc/os-release",
		mountsPath:     "/proc/mounts",
		statfs:         syscall.Statfs,
		now:            time.Now,
		cpuSampleDelay: 120 * time.Millisecond,
	}
}

// Collect gathers a full snapshot. showVirtual controls whether pseudo
// filesystems such as tmpfs appear in Filesystems.
func (c *Collector) Collect(showVirtual bool) (*Snapshot, error) {
	s := &Snapshot{
		Architecture: runtime.GOARCH,
		CPUCores:     runtime.NumCPU(),
		CollectedAt:  c.now(),
	}
	s.Hostname, _ = os.Hostname()
	s.OSName = c.osName()
	s.KernelVersion = c.kernelVersion()
	s.CPUModel = c.cpuModel()

	cpu, err := c.cpuPercent()
	if err != nil {
		return nil, fmt.Errorf("read CPU usage: %w", err)
	}
	s.CPUPercent = cpu

	mem, err := c.memory()
	if err != nil {
		return nil, fmt.Errorf("read memory usage: %w", err)
	}
	s.Memory = mem

	if l1, l5, l15, err := c.loadAverage(); err == nil {
		s.Load1, s.Load5, s.Load15 = l1, l5, l15
	}
	if up, err := c.uptime(); err != nil {
		return nil, fmt.Errorf("read uptime: %w", err)
	} else {
		s.Uptime = up
		s.BootTime = s.CollectedAt.Add(-up)
	}

	s.Filesystems = c.filesystems(showVirtual)
	for _, fs := range s.Filesystems {
		if fs.Mount == "/" {
			s.RootFilesystem = fs
			break
		}
	}
	return s, nil
}

func (c *Collector) osName() string {
	data, err := os.ReadFile(c.osReleasePath)
	if err != nil {
		return runtime.GOOS
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "PRETTY_NAME=") {
			value := strings.TrimPrefix(line, "PRETTY_NAME=")
			value = strings.Trim(value, `"'`)
			value = strings.ReplaceAll(value, `\"`, `"`)
			if value != "" {
				return value
			}
		}
	}
	return runtime.GOOS
}

func (c *Collector) kernelVersion() string {
	data, err := os.ReadFile(filepath.Join(c.procDir, "sys", "kernel", "osrelease"))
	if err != nil {
		return runtime.GOOS
	}
	v := strings.TrimSpace(string(data))
	if v == "" {
		return runtime.GOOS
	}
	return v
}

func (c *Collector) cpuModel() string {
	data, err := os.ReadFile(filepath.Join(c.procDir, "cpuinfo"))
	if err == nil {
		sc := bufio.NewScanner(strings.NewReader(string(data)))
		for sc.Scan() {
			line := sc.Text()
			key, value, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			k := strings.ToLower(strings.TrimSpace(key))
			if k == "model name" || k == "hardware" || k == "processor" && runtime.GOARCH != "amd64" {
				v := strings.TrimSpace(value)
				if v != "" && !(k == "processor" && isAllDigits(v)) {
					return v
				}
			}
		}
	}
	return runtime.GOARCH
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// parseCPUSample parses the aggregate "cpu" line from /proc/stat.
func parseCPUSample(line string) (cpuSample, error) {
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return cpuSample{}, fmt.Errorf("unexpected /proc/stat format")
	}
	var values []uint64
	for _, f := range fields[1:] {
		if len(values) >= 8 { // user, nice, system, idle, iowait, irq, softirq, steal
			break
		}
		v, err := strconv.ParseUint(f, 10, 64)
		if err != nil {
			return cpuSample{}, fmt.Errorf("invalid /proc/stat number %q", f)
		}
		values = append(values, v)
	}
	for len(values) < 8 {
		values = append(values, 0)
	}
	var total uint64
	for _, v := range values {
		total += v
	}
	idle := values[3] + values[4]
	if idle > total {
		idle = total
	}
	return cpuSample{total: total, idle: idle}, nil
}

func (c *Collector) readCPUSample() (cpuSample, error) {
	f, err := os.Open(filepath.Join(c.procDir, "stat"))
	if err != nil {
		return cpuSample{}, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		if err := sc.Err(); err != nil {
			return cpuSample{}, err
		}
		return cpuSample{}, fmt.Errorf("empty /proc/stat")
	}
	return parseCPUSample(sc.Text())
}

func cpuPercentBetween(prev, cur cpuSample) float64 {
	if cur.total <= prev.total {
		return 0
	}
	totalDelta := float64(cur.total - prev.total)
	idleDelta := float64(0)
	if cur.idle > prev.idle {
		idleDelta = float64(cur.idle - prev.idle)
	}
	if idleDelta > totalDelta {
		idleDelta = totalDelta
	}
	pct := (totalDelta - idleDelta) / totalDelta * 100
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return pct
}

func (c *Collector) cpuPercent() (float64, error) {
	cur, err := c.readCPUSample()
	if err != nil {
		return 0, err
	}
	if c.havePreviousCPU {
		pct := cpuPercentBetween(c.previousCPU, cur)
		c.previousCPU = cur
		return pct, nil
	}
	// First sample: take a short second reading so the first dashboard value
	// is a real measurement rather than zero.
	if c.cpuSampleDelay > 0 {
		time.Sleep(c.cpuSampleDelay)
	}
	next, err := c.readCPUSample()
	if err != nil {
		return 0, err
	}
	c.previousCPU = next
	c.havePreviousCPU = true
	return cpuPercentBetween(cur, next), nil
}

func (c *Collector) memory() (MemoryStats, error) {
	data, err := os.ReadFile(filepath.Join(c.procDir, "meminfo"))
	if err != nil {
		return MemoryStats{}, err
	}
	values := map[string]uint64{}
	for _, line := range strings.Split(string(data), "\n") {
		key, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		n, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			continue
		}
		if len(fields) > 1 && strings.EqualFold(fields[1], "kB") {
			n *= 1024
		}
		values[strings.TrimSpace(key)] = n
	}
	total, ok := values["MemTotal"]
	if !ok || total == 0 {
		return MemoryStats{}, fmt.Errorf("MemTotal missing in /proc/meminfo")
	}
	available, ok := values["MemAvailable"]
	if !ok {
		available = values["MemFree"] + values["Buffers"] + values["Cached"]
	}
	if available > total {
		available = total
	}
	used := total - available
	m := MemoryStats{
		TotalBytes:     total,
		AvailableBytes: available,
		UsedBytes:      used,
		SwapTotalBytes: values["SwapTotal"],
	}
	if m.SwapTotalBytes > 0 {
		if m.SwapTotalBytes > values["SwapFree"] {
			m.SwapUsedBytes = m.SwapTotalBytes - values["SwapFree"]
		}
	}
	m.UsedPercent = float64(used) / float64(total) * 100
	return m, nil
}

func (c *Collector) loadAverage() (float64, float64, float64, error) {
	data, err := os.ReadFile(filepath.Join(c.procDir, "loadavg"))
	if err != nil {
		return 0, 0, 0, err
	}
	fields := strings.Fields(string(data))
	if len(fields) < 3 {
		return 0, 0, 0, fmt.Errorf("unexpected /proc/loadavg format")
	}
	l1, e1 := strconv.ParseFloat(fields[0], 64)
	l5, e2 := strconv.ParseFloat(fields[1], 64)
	l15, e3 := strconv.ParseFloat(fields[2], 64)
	if e1 != nil || e2 != nil || e3 != nil {
		return 0, 0, 0, fmt.Errorf("invalid /proc/loadavg values")
	}
	return l1, l5, l15, nil
}

func (c *Collector) uptime() (time.Duration, error) {
	data, err := os.ReadFile(filepath.Join(c.procDir, "uptime"))
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0, fmt.Errorf("unexpected /proc/uptime format")
	}
	seconds, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || seconds < 0 {
		return 0, fmt.Errorf("invalid /proc/uptime value")
	}
	return time.Duration(seconds * float64(time.Second)), nil
}

var virtualFilesystemTypes = map[string]bool{
	"proc": true, "sysfs": true, "devtmpfs": true, "devpts": true, "tmpfs": true,
	"cgroup": true, "cgroup2": true, "pstore": true, "securityfs": true,
	"debugfs": true, "tracefs": true, "configfs": true, "fusectl": true,
	"mqueue": true, "hugetlbfs": true, "binfmt_misc": true, "autofs": true,
	"rpc_pipefs": true, "nsfs": true, "efivarfs": true, "bpf": true,
	"ramfs": true, "selinuxfs": true, "fuse.portal": true, "fuse.gvfsd-fuse": true,
	"sunrpc": true,
}

func unescapeMountField(s string) string {
	replacer := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	return replacer.Replace(s)
}

func (c *Collector) filesystems(showVirtual bool) []Filesystem {
	data, err := os.ReadFile(c.mountsPath)
	if err != nil {
		return nil
	}
	return parseFilesystems(data, showVirtual, c.statfs)
}

func parseFilesystems(data []byte, showVirtual bool, statfs func(string, *syscall.Statfs_t) error) []Filesystem {
	byMount := map[string]Filesystem{}
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 4 {
			continue
		}
		device := unescapeMountField(fields[0])
		mount := unescapeMountField(fields[1])
		fsType := fields[2]
		options := fields[3]
		virtual := virtualFilesystemTypes[fsType]
		if virtual && !showVirtual && mount != "/" {
			continue
		}
		var st syscall.Statfs_t
		if err := statfs(mount, &st); err != nil {
			continue
		}
		blockSize := uint64(st.Bsize)
		if blockSize == 0 {
			continue
		}
		total := st.Blocks * blockSize
		if total == 0 {
			continue
		}
		free := st.Bfree * blockSize
		avail := st.Bavail * blockSize
		if free > total {
			free = total
		}
		if avail > total {
			avail = total
		}
		used := total - free
		denom := used + avail
		pct := 0.0
		if denom > 0 {
			pct = float64(used) / float64(denom) * 100
		}
		if pct > 100 {
			pct = 100
		}
		byMount[mount] = Filesystem{
			Device:      device,
			Mount:       mount,
			Type:        fsType,
			Options:     options,
			TotalBytes:  total,
			UsedBytes:   used,
			FreeBytes:   free,
			UsedPercent: pct,
			Virtual:     virtual,
			ReadOnly:    hasMountOption(options, "ro"),
		}
	}
	out := make([]Filesystem, 0, len(byMount))
	for _, fs := range byMount {
		out = append(out, fs)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Mount == "/" {
			return true
		}
		if out[j].Mount == "/" {
			return false
		}
		return out[i].Mount < out[j].Mount
	})
	return out
}

func hasMountOption(options, option string) bool {
	for _, o := range strings.Split(options, ",") {
		if o == option {
			return true
		}
	}
	return false
}
