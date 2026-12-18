package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"time"
)

type sample struct {
	Label, System, GPU string
	Cores, Load        int
	RamMB, FreeGB      uint64
	Micros, Primes     int64
}

func (a *agent) inspect() (string, error) {
	d := a.metrics(false)
	var timings []int64
	for i := 0; i < 3; i++ {
		t := time.Now()
		count := sieve(5000000)
		timings = append(timings, time.Since(t).Microseconds())
		if count != 348513 {
			return "", errors.New("基准测试未通过计数校验")
		}
	}
	slices.Sort(timings)
	gpu := strings.Join(strings.Fields(d["gpu"].(string)), " ")
	result := sample{
		System: osVersion() + " / " + runtime.GOARCH, GPU: gpu, Cores: runtime.NumCPU(),
		RamMB: d["ram_mb"].(uint64), FreeGB: d["free_gb"].(uint64), Load: int(math.Round(d["load"].(float64))),
		Micros: timings[1], Primes: 348513,
	}
	data, err := json.Marshal(result)
	return string(data), err
}
func renderReport(samples []sample, when time.Time) (string, error) {
	if len(samples) == 0 || len(samples) > 3 {
		return "", errors.New("缺少设备巡检数据")
	}
	fastest, space := samples[0], samples[0]
	var b strings.Builder
	fmt.Fprintf(&b, "# 设备巡检报告\n\n共 %d 台设备 · %s\n\n", len(samples), when.Format("2006-01-02 15:04:05 -07:00"))
	b.WriteString("| 设备 | 系统 | 逻辑核心 | 内存 | 可用空间 | CPU 负载 | 基准耗时 |\n| --- | --- | --- | --- | --- | --- | --- |\n")
	var gpus []string
	for _, s := range samples {
		if s.Primes != 348513 || s.Micros < 1 || s.Cores < 1 || s.Load < 0 || s.Load > 100 || s.Label == "" {
			return "", errors.New("无效的巡检数据")
		}
		if s.Micros < fastest.Micros {
			fastest = s
		}
		if s.FreeGB > space.FreeGB {
			space = s
		}
		if s.GPU != "" {
			gpus = append(gpus, s.Label+"（"+s.GPU+"）")
		}
		fmt.Fprintf(&b, "| %s | %s | %d | %.1f GiB | %d GiB | %d%% | %.2f ms |\n", s.Label, s.System, s.Cores,
			float64(s.RamMB)/1024, s.FreeGB, s.Load, float64(s.Micros)/1000)
	}
	if len(samples) > 1 {
		fmt.Fprintf(&b, "\n## 本次对比\n\n- 本次单线程测试耗时最短的是 **%s**，中位数为 %.2f ms。\n- 工作目录所在磁盘可用空间最多的是 **%s**，可用 %d GiB。\n", fastest.Label, float64(fastest.Micros)/1000, space.Label, space.FreeGB)
	}
	if len(gpus) > 0 {
		fmt.Fprintf(&b, "- 检测到 NVIDIA 独立显卡的设备为 %s。\n", strings.Join(gpus, "、"))
	} else {
		b.WriteString("\n本次未检测到可由 nvidia-smi 识别的显卡。\n")
	}
	b.WriteString("\n## 测试方法\n\n各终端各执行三次单线程素数筛，取耗时中位数。每次均验证 5,000,000 以内共有 348,513 个素数。当前负载会影响耗时，结果仅用于本次任务对比。")
	return b.String(), nil
}
