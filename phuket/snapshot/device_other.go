//go:build !darwin && !linux && !windows

package snapshot

import "os"

func compatible(_, _ os.FileInfo) bool { return false }
