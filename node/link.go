package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"
)

const maxFrame = 8 << 20

type Object map[string]any
type envelope struct {
	ID    uint64          `json:"id"`
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data,omitempty"`
	Error string          `json:"error,omitempty"`
}

type rpcError struct{ text string }

func (e rpcError) Error() string { return e.text }

var offline = errors.New("正在连接同步中心，请稍后再试")

type connection struct {
	pending sync.Map
	send    chan []byte
	done    chan struct{}
	cancel  context.CancelFunc
	once    sync.Once
	seq     atomic.Uint64
}

func (c *connection) stop() {
	c.once.Do(func() { close(c.done); c.cancel() })
}
func (c *connection) call(ctx context.Context, op string, data any, result any) error {
	id := c.seq.Add(1)
	line, err := json.Marshal(Object{"id": id, "op": op, "data": data})
	if err != nil || len(line) > maxFrame-1 {
		return errors.New("请求过大或格式不正确")
	}
	ch := make(chan envelope, 1)
	c.pending.Store(id, ch)
	defer c.pending.Delete(id)
	select {
	case c.send <- append(line, '\n'):
	case <-c.done:
		return offline
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case resp := <-ch:
		if !resp.OK {
			return rpcError{resp.Error}
		}
		if result != nil {
			return json.Unmarshal(resp.Data, result)
		}
		return nil
	case <-c.done:
		return offline
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (c *connection) read(out io.Reader) {
	defer c.stop()
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 65536), maxFrame)
	for sc.Scan() {
		var response envelope
		if json.Unmarshal(sc.Bytes(), &response) != nil || response.ID == 0 {
			return
		}
		if q, ok := c.pending.Load(response.ID); ok {
			select {
			case q.(chan envelope) <- response:
			default:
			}
		}
	}
}
func (c *connection) write(in io.WriteCloser) {
	defer c.stop()
	defer in.Close()
	for {
		select {
		case <-c.done:
			return
		case data := <-c.send:
			if _, err := in.Write(data); err != nil {
				return
			}
		}
	}
}

func (a *agent) dial(parent context.Context) (*connection, error) {
	ctx, cancel := context.WithCancel(parent)
	cmd := exec.CommandContext(ctx, sshPath(), "-F", "none", "-T",
		"-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile=known_hosts", "-o", "HostKeyAlgorithms=ssh-ed25519",
		"-o", "ConnectTimeout=18", "-o", "ServerAliveInterval=12", "-o", "ServerAliveCountMax=2",
		"-o", "ClearAllForwardings=yes", "-o", "ForwardAgent=no", "-o", "PermitLocalCommand=no",
		"-i", "device", "sa-link@"+a.config.Hub)
	cmd.Dir = a.root
	hideWindow(cmd)
	var errbuf bytes.Buffer
	cmd.Stderr = &errbuf
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	c := &connection{send: make(chan []byte, 32), done: make(chan struct{}), cancel: cancel}
	go c.write(in)
	go func() {
		c.read(out)
		_ = cmd.Wait()
		if errbuf.Len() > 0 && parent.Err() == nil {
			msg := errbuf.String()
			if len(msg) > 350 {
				msg = msg[:350]
			}
			log.Printf("SSH: %s", msg)
		}
	}()
	timeout, stop := context.WithTimeout(parent, 35*time.Second)
	defer stop()
	var reply struct{ Device string }
	if err = c.call(timeout, "hello", a.metrics(true), &reply); err != nil {
		c.stop()
		return nil, err
	}
	if reply.Device == "" {
		c.stop()
		return nil, errors.New("未识别的设备身份")
	}
	a.mu.Lock()
	a.name = reply.Device
	a.link = c
	a.mu.Unlock()
	return c, nil
}

func (a *agent) transport(ctx context.Context) {
	delay := time.Second
	for ctx.Err() == nil {
		c, err := a.dial(ctx)
		if err == nil {
			delay = time.Second
			log.Printf("connected as %s", a.identity())
			select {
			case <-ctx.Done():
				c.stop()
			case <-c.done:
			}
			a.mu.Lock()
			if a.link == c {
				a.link = nil
			}
			a.mu.Unlock()
		} else if ctx.Err() == nil {
			log.Printf("connection: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		if delay < 12*time.Second {
			delay *= 2
		}
	}
}
func (a *agent) identity() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.name
}
func (a *agent) current() *connection {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.link
}
func (a *agent) call(ctx context.Context, op string, data any, result any) error {
	c := a.current()
	if c == nil {
		return offline
	}
	return c.call(ctx, op, data, result)
}
