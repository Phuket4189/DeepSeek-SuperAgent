package main

import (
	"runtime"
	"strconv"
	"strings"
)

func ramMB() uint64 {
	value, _ := strconv.ParseUint(commandText("/usr/sbin/sysctl", "-n", "hw.memsize"), 10, 64)
	return value / (1 << 20)
}
func cpuLoad(h *hardware) float64 {
	nums := strings.Fields(commandText("/bin/ps", "-A", "-o", "%cpu="))
	var sum float64
	for _, s := range nums {
		n, _ := strconv.ParseFloat(s, 64)
		sum += n
	}
	return min(100, sum/float64(runtime.NumCPU()))
}
func osVersion() string        { return "macOS " + commandText("/usr/bin/sw_vers", "-productVersion") }
func gpuName() string          { return "" }
func openURL(url string) error { return startOpen("/usr/bin/open", url) }
