package main

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

var tools = []string{"chat", "system", "benchmark", "document", "analyze", "hash", "report", "selftest", "publish", "verify"}

func commandText(path string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
func (a *agent) metrics(hello bool) Object {
	a.hwMu.Lock()
	defer a.hwMu.Unlock()
	if time.Since(a.hw.last) > 10*time.Second {
		a.hw.load = cpuLoad(&a.hw)
		a.hw.free = freeGB(a.root)
		a.hw.last = time.Now()
	}
	d := Object{"cores": runtime.NumCPU(), "load": a.hw.load, "free_gb": a.hw.free,
		"ram_mb": a.hw.ram, "gpu": a.hw.gpu}
	if hello {
		d["protocol"] = 1
		d["workflow"] = 1
		d["version"] = version
		d["os"] = runtime.GOOS
		d["tools"] = tools
		d["host"], _ = os.Hostname()
	}
	return d
}

type hardware struct {
	load                float64
	free, ram           uint64
	gpu                 string
	last                time.Time
	prevTotal, prevIdle uint64
}

func (h *hardware) calculate(idle, total uint64) float64 {
	oldI, oldT := h.prevIdle, h.prevTotal
	h.prevIdle = idle
	h.prevTotal = total
	if oldT == 0 || total <= oldT || idle < oldI || idle-oldI > total-oldT {
		return 0
	}
	return 100 * (1 - float64(idle-oldI)/float64(total-oldT))
}
func (a *agent) initHardware() {
	a.hw.ram = ramMB()
	a.hw.gpu = gpuName()
	_ = cpuLoad(&a.hw)
}
