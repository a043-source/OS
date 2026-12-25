//go:build !linux

package localfiles

// mountedAt reports whether dir is a mount point. The proc filesystem is only
// available on Linux; on other systems the browser calls mount only once per
// scan anyway.
func mountedAt(string) bool { return false }
