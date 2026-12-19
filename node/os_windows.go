package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

func sysPath(parts ...string) string {
	return filepath.Join(append([]string{os.Getenv("SystemRoot"), "System32"}, parts...)...)
}
func hideWindow(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }
func sshPath() string          { return sysPath("OpenSSH", "ssh.exe") }

var kernel = syscall.NewLazyDLL("kernel32.dll")

func ramMB() uint64 {
	var m struct {
		Length, Load                                                       uint32
		Total, Available, Page, PageAvail, Virtual, VirtualAvail, Reserved uint64
	}
	m.Length = uint32(unsafe.Sizeof(m))
	kernel.NewProc("GlobalMemoryStatusEx").Call(uintptr(unsafe.Pointer(&m)))
	return m.Total / (1 << 20)
}
func freeGB(path string) uint64 {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0
	}
	var free uint64
	kernel.NewProc("GetDiskFreeSpaceExW").Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&free)), 0, 0)
	return free / (1 << 30)
}
func cpuLoad(h *hardware) float64 {
	var idle, kernelTime, user uint64
	kernel.NewProc("GetSystemTimes").Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernelTime)), uintptr(unsafe.Pointer(&user)))
	return h.calculate(idle, kernelTime+user)
}
func gpuName() string {
	return commandText(sysPath("nvidia-smi.exe"), "--query-gpu=name,memory.total", "--format=csv,noheader")
}
func osVersion() string {
	var v struct {
		Size, Major, Minor, Build, Platform uint32
		Extra                               [128]uint16
	}
	v.Size = uint32(unsafe.Sizeof(v))
	syscall.NewLazyDLL("ntdll.dll").NewProc("RtlGetVersion").Call(uintptr(unsafe.Pointer(&v)))
	if v.Build >= 22000 {
		return "Windows 11"
	}
	return "Windows 10"
}
func openURL(url string) error {
	return startOpen(sysPath("rundll32.exe"), "url.dll,FileProtocolHandler", url)
}

func detachConsole() { kernel.NewProc("FreeConsole").Call() }

func singleLink(f *os.File, info os.FileInfo) bool {
	var meta syscall.ByHandleFileInformation
	return syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &meta) == nil && meta.NumberOfLinks == 1 && meta.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT == 0
}
