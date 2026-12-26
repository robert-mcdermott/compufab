//go:build unix

package agent

import (
	"os"
	"syscall"
)

// fixed reports whether nobody but root, or whoever runs the agent, can put
// something else in the place of an entry of a directory.
func fixed(dir, entry os.FileInfo) bool {
	ours := func(st os.FileInfo) bool {
		x, ok := st.Sys().(*syscall.Stat_t)
		return ok && (x.Uid == 0 || int(x.Uid) == os.Geteuid())
	}
	return ours(dir) && (dir.Mode()&0o022 == 0 || dir.Mode()&os.ModeSticky != 0 && ours(entry))
}
