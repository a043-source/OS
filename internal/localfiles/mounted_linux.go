//go:build linux

package localfiles

import (
	"os"
	"path/filepath"
	"strings"
)

// mountedAt reports whether dir is a mount point of the running system.
func mountedAt(dir string) bool {
	data, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		return false
	}
	want := filepath.Clean(dir)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if filepath.Clean(unescapeMount(fields[1])) == want {
			return true
		}
	}
	return false
}

// unescapeMount decodes the octal escapes the kernel uses in /proc/mounts
// (for example "\040" for a space).
func unescapeMount(s string) string {
	if !strings.Contains(s, "\\") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			d := func(c byte) (int, bool) {
				switch {
				case c >= '0' && c <= '7':
					return int(c - '0'), true
				default:
					return 0, false
				}
			}
			a, ok1 := d(s[i+1])
			c, ok2 := d(s[i+2])
			e, ok3 := d(s[i+3])
			if ok1 && ok2 && ok3 {
				b.WriteByte(byte(a<<6 | c<<3 | e))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
