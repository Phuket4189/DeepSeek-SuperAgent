package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"runtime"
	"strings"
	"time"
)

type job struct {
	Step                                            int
	InputDigest                                     string `json:"input_digest"`
	Samples                                         []sample
	ID, Task                                        int64
	Text, Filename, Filetext, Lease, Action, Source string
}

func (j job) proof() Object { return Object{"active": true, "id": j.ID, "lease": j.Lease} }

func (a *agent) poll(ctx context.Context) {
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()
	completed := make(chan int64, 2)
	var current *job
	var cancel context.CancelFunc
	defer func() {
		if cancel != nil {
			cancel()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-completed:
			if current != nil && current.ID == id {
				cancel()
				current = nil
				cancel = nil
			}
		case <-ticker.C:
		}
		c := a.current()
		if c == nil {
			continue
		}
		data := a.metrics(false)
		data["inbox_ready"] = a.inboxReady.Load()
		if current != nil {
			for k, v := range current.proof() {
				data[k] = v
			}
		}
		timeout, stop := context.WithTimeout(ctx, 10*time.Second)
		var response struct {
			WatchInbox bool `json:"watch_inbox"`
			Job        *job
			Cancel     bool
		}
		err := c.call(timeout, "poll", data, &response)
		stop()
		if err != nil {
			c.stop()
			continue
		}
		if response.WatchInbox {
			a.inboxUntil.Store(time.Now().Unix() + 10)
		} else {
			a.inboxUntil.Store(0)
		}
		if response.Cancel && cancel != nil {
			cancel()
		}
		if response.Job != nil && current == nil {
			current = response.Job
			workctx, release := context.WithTimeout(ctx, 150*time.Second)
			cancel = release
			go func(ctx context.Context, j job) {
				defer release()
				a.work(ctx, j)
				completed <- j.ID
			}(workctx, *current)
		}
	}
}

func (a *agent) work(ctx context.Context, j job) {
	log.Printf("task=%d tool=%s started", j.Task, j.Action)
	data := j.proof()
	if j.InputDigest != "" {
		data["input_digest"] = sha(j.Filetext)
	}
	result, digest, err := a.execute(ctx, j)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		data["error"] = err.Error()
	} else {
		data["result"] = result
		data["digest"] = digest
	}
	// A reconnect may race with a successful finish. The hub deduplicates by lease.
	for ctx.Err() == nil {
		attempt, done := context.WithTimeout(ctx, 9*time.Second)
		err = a.call(attempt, "finish", data, nil)
		done()
		if err == nil {
			log.Printf("task=%d result accepted", j.Task)
			return
		}
		var invalid rpcError
		if errors.As(err, &invalid) {
			log.Printf("task=%d lease or result rejected", j.Task)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}
func (a *agent) execute(ctx context.Context, j job) (string, string, error) {
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}
	if j.InputDigest != "" && sha(j.Filetext) != j.InputDigest {
		return "", "", errors.New("输入摘要不匹配，未执行")
	}
	switch j.Action {
	case "selftest":
		return a.selftest(j)
	case "publish":
		return a.publish(j)
	case "verify":
		if j.InputDigest == "" {
			return "", "", errors.New("没有可复核的输入")
		}
		return sha(j.Filetext), "", nil
	case "report":
		if j.Samples == nil {
			out, err := a.inspect()
			return out, "", err
		}
		text, err := renderReport(j.Samples, time.Now())
		if err != nil {
			return "", "", err
		}
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		file := fmt.Sprintf("task-%d-%s.md", j.Task, a.identity())
		digest, err := writeDocument(a.root, file, text)
		return text, digest, err
	case "system":
		d := a.metrics(false)
		host, _ := os.Hostname()
		gpu, _ := d["gpu"].(string)
		if gpu == "" {
			gpu = "未检测到 NVIDIA 独立显卡"
		}
		return fmt.Sprintf("**%s** · %s / %s\n\n- CPU：%d 个逻辑核心，当前负载 %.1f%%\n- 内存：%.1f GiB\n- 工作盘可用空间：%d GiB\n- GPU：%s",
			host, osVersion(), runtime.GOARCH, runtime.NumCPU(), d["load"].(float64),
			float64(d["ram_mb"].(uint64))/1024, d["free_gb"].(uint64), gpu), "", nil
	case "benchmark":
		start := time.Now()
		count := sieve(5000000)
		elapsed := time.Since(start)
		if count != 348513 {
			return "", "", errors.New("素数计数未通过校验")
		}
		return fmt.Sprintf("**%.2f ms** · 单线程素数筛\n\n在 1 到 5,000,000 之间找到 348,513 个素数，计数校验通过。环境为 %s / %s，%d 个逻辑核心。", float64(elapsed.Microseconds())/1000, runtime.GOOS, runtime.GOARCH, runtime.NumCPU()), "", nil
	case "hash":
		return "SHA-256 · " + j.Filename + fmt.Sprintf("（%d 字节）\n\n", len(j.Filetext)) + "~~~\n" + sha(j.Filetext) + "\n~~~", "", nil
	case "analyze":
		report, err := analyze(j.Filename, j.Filetext)
		return report, "", err
	case "chat", "document":
		var out struct{ Text string }
		for ctx.Err() == nil {
			req, stop := context.WithTimeout(ctx, 115*time.Second)
			err := a.call(req, "infer", j.proof(), &out)
			stop()
			if err == nil {
				break
			}
			var problem rpcError
			if errors.As(err, &problem) {
				return "", "", problem
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return "", "", errors.New("等待模型超时")
			}
			select {
			case <-time.After(time.Second):
			case <-ctx.Done():
			}
		}
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		if strings.TrimSpace(out.Text) == "" {
			return "", "", errors.New("模型未返回有效文本")
		}
		if j.Action == "document" {
			file := fmt.Sprintf("task-%d-%s.md", j.Task, a.identity())
			digest, err := writeDocument(a.root, file, out.Text)
			return out.Text, digest, err
		}
		return out.Text, "", nil
	default:
		return "", "", errors.New("此终端不支持该工具")
	}
}

func sieve(maximum int) int {
	composite := make([]bool, maximum+1)
	for p := 2; p*p <= maximum; p++ {
		if !composite[p] {
			for n := p * p; n <= maximum; n += p {
				composite[n] = true
			}
		}
	}
	count := 0
	for i := 2; i <= maximum; i++ {
		if !composite[i] {
			count++
		}
	}
	return count
}
