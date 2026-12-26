// Package disk looks at the space on disks.
package disk

import (
	"cmp"
	"syscall"
)

// Free is how many bytes can still be written where path is.
func Free(path string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	// Blocks are counted in fragments. Bsize is often the same, but on some
	// filesystems it is only the best size for a transfer.
	return int64(st.Bavail) * cmp.Or(int64(st.Frsize), int64(st.Bsize)), nil
}
