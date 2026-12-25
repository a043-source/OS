//go:build !linux

package vmm

// makeRaw is only available on Linux. On other systems the console runs in
// the normal cooked terminal mode.
func makeRaw(int) (func(), error) {
	return func() {}, nil
}
