//go:build windows

package snapshot

import (
	"os"
	"syscall"
)

func compatible(_, child os.FileInfo) bool {
	b, ok := child.Sys().(*syscall.Win32FileAttributeData)
	return ok && b.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT == 0
}
