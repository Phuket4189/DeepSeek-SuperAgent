//go:build darwin || linux

package main

import (
	"os/exec"
	"syscall"
)

func hideWindow(cmd *exec.Cmd) {}
func sshPath() string          { return "/usr/bin/ssh" }
func freeGB(path string) uint64 {
	var stat syscall.Statfs_t
	if syscall.Statfs(path, &stat) != nil {
		return 0
	}
	return uint64(stat.Bavail) * uint64(stat.Bsize) / (1 << 30)
}
func detachConsole() {}
