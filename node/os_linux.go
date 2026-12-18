package main

import (
	"os"
	"strconv"
	"strings"
)

func ramMB() uint64 {
	body, _ := os.ReadFile("/proc/meminfo")
	f := strings.Fields(string(body))
	if len(f) < 2 {
		return 0
	}
	v, _ := strconv.ParseUint(f[1], 10, 64)
	return v / 1024
}
func cpuLoad(h *hardware) float64 {
	body, _ := os.ReadFile("/proc/stat")
	f := strings.Fields(strings.SplitN(string(body), "\n", 2)[0])
	if len(f) < 9 {
		return 0
	}
	var total, idle uint64
	for i := 1; i < 9; i++ {
		n, _ := strconv.ParseUint(f[i], 10, 64)
		total += n
		if i == 4 || i == 5 {
			idle += n
		}
	}
	return h.calculate(idle, total)
}
func gpuName() string {
	return commandText("/usr/bin/nvidia-smi", "--query-gpu=name,memory.total", "--format=csv,noheader")
}
func osVersion() string {
	body, _ := os.ReadFile("/etc/os-release")
	for _, line := range strings.Split(string(body), "\n") {
		if strings.HasPrefix(line, "PRETTY_NAME=") {
			return strings.Trim(strings.TrimPrefix(line, "PRETTY_NAME="), "\"")
		}
	}
	return "Linux"
}
func openURL(url string) error { return startOpen("/usr/bin/xdg-open", url) }
