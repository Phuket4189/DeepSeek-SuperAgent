//go:build darwin || linux

package snapshot

import (
	"os"
	"syscall"
)

func compatible(root, child os.FileInfo) bool {
	a, ok := root.Sys().(*syscall.Stat_t)
	b, ok2 := child.Sys().(*syscall.Stat_t)
	return ok && ok2 && a.Dev == b.Dev && (child.IsDir() || b.Nlink == 1)
}
