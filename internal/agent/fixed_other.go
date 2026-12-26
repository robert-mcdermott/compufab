//go:build !unix

package agent

import "os"

func fixed(_, _ os.FileInfo) bool { return false } // It cannot tell.
