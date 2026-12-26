//go:build unix

package install

import (
	"os"
	"path/filepath"
	"syscall"
)

// othersMayRead lets others enter the directories that this program makes from
// now on, also where new ones are private unless told otherwise.
func othersMayRead() { syscall.Umask(0o022) }

// ofSomeoneElse tells whether dir, or the nearest directory above it that is
// there, belongs to an ordinary user.
func ofSomeoneElse(dir string) bool {
	for {
		if st, err := os.Stat(dir); err == nil {
			s, ok := st.Sys().(*syscall.Stat_t)
			return ok && s.Uid != 0
		}
		up := filepath.Dir(dir)
		if up == dir {
			return false
		}
		dir = up
	}
}
