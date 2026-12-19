package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const version = "2.1.0"

type config struct {
	Hub  string
	Port int
}
type agent struct {
	inboxUntil        atomic.Int64
	inboxReady        atomic.Bool
	config            config
	root, addr, token string
	mu                sync.RWMutex
	link              *connection
	name              string
	hwMu              sync.Mutex
	hw                hardware
}

func randomID() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
func loadAgent() (*agent, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(home, ".superagent")
	data, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		return nil, errors.New("请先配置 ~/.superagent/config.json")
	}
	var cfg config
	if json.Unmarshal(data, &cfg) != nil || !regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9.-]{0,250}$").MatchString(cfg.Hub) || cfg.Port < 1024 || cfg.Port > 65535 {
		return nil, errors.New("终端配置错误")
	}
	return &agent{root: dir, config: cfg, addr: fmt.Sprintf("127.0.0.1:%d", cfg.Port)}, nil
}
func (a *agent) serve() error {
	listener, err := net.Listen("tcp4", a.addr)
	if err != nil {
		return fmt.Errorf("无法启动，端口可能已被使用：%w", err)
	}
	defer listener.Close()
	a.token = randomID()
	if err = os.WriteFile(filepath.Join(a.root, "session"), []byte(a.token), 0600); err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Join(a.root, "outputs"), 0700); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Handler: a, ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 12 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 45 * time.Second, MaxHeaderBytes: 16384}
	go func() {
		a.initHardware()
		go a.transport(ctx)
		go a.watchInbox(ctx)
		a.poll(ctx)
	}()
	go func() {
		<-ctx.Done()
		timeout, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_ = srv.Shutdown(timeout)
	}()
	log.Printf("SuperAgent %s http://%s/", version, a.addr)
	if err = srv.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
func startOpen(path string, argv ...string) error {
	c := exec.Command(path, argv...)
	hideWindow(c)
	return c.Start()
}
func run() error {
	args := os.Args[1:]
	if len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		fmt.Println(usage)
		return nil
	}
	if len(args) > 0 && args[0] == "version" {
		fmt.Println(version)
		return nil
	}
	a, err := loadAgent()
	if err != nil {
		return err
	}
	if len(args) == 0 || args[0] == "open" {
		return openURL("http://" + a.addr + "/")
	}
	if args[0] == "serve" {
		if len(args) == 2 && args[1] == "--background" {
			path := filepath.Join(a.root, "node.log")
			if info, err := os.Stat(path); err == nil && info.Size() > 2<<20 {
				_ = os.Rename(path, path+".old")
			}
			dst, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			defer dst.Close()
			log.SetOutput(dst)
			detachConsole()
			if err = a.serve(); err != nil {
				log.Print(err)
				return err
			}
			return nil
		}
		return a.serve()
	}
	return a.cli(args)
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
