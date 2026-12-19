// Phuket M1 is deliberately independent of the 2.1 hub, homes and ports.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/engine"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/httpapi"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/local"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/model"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/workbench"
)

const help = `Phuket Agent · M1 单机核心
  phuket serve [--port 17736] [--open] [--key-stdin]   启动本机服务，可同时打开浏览器
  phuket open                              在浏览器打开现有服务
  phuket url                               输出一分钟内有效的一次性本机入口
  phuket status                            列出本机设备和最近的任务
  phuket submit --file FILE [--goal TEXT] [--mode analyze|hash] [--pause] [--model]
  phuket submit --mode compose --goal TEXT --model
  phuket show ID                           查看任务和草稿摘要
  phuket events ID                         查看已保存的事件
  phuket act ID REVISION ACTION [SHA256]    approve/reject 需附审阅的草稿摘要
  phuket stop                              停止当前工作目录的服务

其他操作包括 pause、resume、cancel、revoke、confirm_retry。
PHUKET_HOME 指定独立目录。默认离线，选用模型时在服务端设置
PHUKET_BASE_URL、PHUKET_MODEL，使用 --key-stdin 从管道读取凭据，
或提供 PHUKET_API_KEY。文件原件不会被修改。`

func homeDir() (string, error) {
	if p := os.Getenv("PHUKET_HOME"); p != "" {
		return filepath.Abs(p)
	}
	root, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, ".phuket-agent"), nil
}

func connector(keyStream io.Reader) (engine.Model, error) {
	base, name, key := os.Getenv("PHUKET_BASE_URL"), os.Getenv("PHUKET_MODEL"), os.Getenv("PHUKET_API_KEY")
	// Never forward the credential to the browser launcher.
	_ = os.Unsetenv("PHUKET_API_KEY")
	if keyStream != nil {
		if key != "" {
			return nil, errors.New("不能同时使用凭据管道和环境变量")
		}
		b, err := io.ReadAll(io.LimitReader(keyStream, 8193))
		defer clear(b)
		if err != nil || len(b) > 8192 || len(bytes.TrimSpace(b)) == 0 {
			return nil, errors.New("无法读取模型凭据")
		}
		key = string(bytes.TrimSpace(b))
	}
	if base == "" && name == "" && key == "" {
		return nil, nil
	}
	if base == "" || name == "" || key == "" {
		return nil, errors.New("请同时配置模型地址、名称和凭据，或全部留空以离线运行")
	}
	client, err := model.New(base, name, key)
	if err != nil {
		return nil, err
	}
	return client, nil
}

func browser(link string) error {
	_ = os.Unsetenv("PHUKET_API_KEY")
	var command *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		command = exec.Command("open", link)
	case "windows":
		command = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", link)
	default:
		command = exec.Command("xdg-open", link)
	}
	if err := command.Start(); err != nil {
		return errors.New("无法打开浏览器，请运行 phuket url")
	}
	go command.Wait()
	return nil
}

func serve(home string, args []string) error {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	port := flags.Int("port", 17736, "本机端口，0 表示随机")
	open := flags.Bool("open", false, "启动后打开本机界面")
	keyStdin := flags.Bool("key-stdin", false, "从管道读取模型凭据，最多 8 KiB，读至 EOF")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *port < 0 || *port > 65535 {
		return errors.New("无效的启动参数")
	}
	var stream io.Reader
	if *keyStdin {
		info, err := os.Stdin.Stat()
		if err != nil || info.Mode()&os.ModeCharDevice != 0 {
			return errors.New("--key-stdin 只接受管道或重定向输入，请勿在终端明文输入密钥")
		}
		stream = os.Stdin
	}
	m, err := connector(stream)
	if err != nil {
		return err
	}
	s, err := local.Open(home)
	if err != nil {
		return err
	}
	defer s.Close()
	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		return fmt.Errorf("无法绑定本机端口，请使用 --port 0。%w", err)
	}
	defer ln.Close()
	e, err := engine.New(s, m)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ep := httpapi.Endpoint{Address: ln.Addr().String(), Token: task.ID() + task.ID()}
	ui := httpapi.New(s, e, ep, http.HandlerFunc(workbench.Handler), cancel)
	root, err := os.OpenRoot(home)
	if err != nil {
		return err
	}
	defer root.Close()
	b, err := json.Marshal(ep)
	if err != nil {
		return err
	}
	temp := ".session-" + task.ID()
	if err = root.WriteFile(temp, b, 0600); err != nil {
		return err
	}
	defer root.Remove(temp)
	if err = root.Rename(temp, "endpoint.json"); err != nil {
		return err
	}
	defer root.Remove("endpoint.json")
	srv := &http.Server{Handler: ui, ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 35 * time.Second, MaxHeaderBytes: 16384,
		BaseContext: func(net.Listener) context.Context { return ctx }}
	worker := make(chan error, 1)
	server := make(chan error, 1)
	go func() { worker <- e.Run(ctx); cancel() }()
	go func() { server <- srv.Serve(ln); cancel() }()
	fmt.Println("Phuket Agent", httpapi.Version, "·", ep.Address)
	fmt.Println("在同一工作目录运行 phuket open 即可打开工作台。")
	if *open {
		if err := browser("http://" + ep.Address + "/#ticket=" + ui.Ticket()); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	<-ctx.Done()
	cleanup, release := context.WithTimeout(context.Background(), 5*time.Second)
	defer release()
	if err := srv.Shutdown(cleanup); err != nil {
		_ = srv.Close()
	}
	if err := <-worker; err != nil {
		return err
	}
	if err := <-server; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func call(home string, request httpapi.Request) ([]byte, error) {
	epPath := filepath.Join(home, "endpoint.json")
	info, err := os.Lstat(epPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1000 {
		return nil, errors.New("本机核心未运行，请先启动 phuket serve")
	}
	data, err := os.ReadFile(epPath)
	if err != nil {
		return nil, err
	}
	var ep httpapi.Endpoint
	if err = json.Unmarshal(data, &ep); err != nil {
		return nil, errors.New("无效的本机连接配置")
	}
	addr, err := netip.ParseAddrPort(ep.Address)
	if err != nil || addr.Addr() != netip.MustParseAddr("127.0.0.1") || len(ep.Token) != 64 {
		return nil, errors.New("只连接已验证的本机入口")
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest("POST", "http://"+ep.Address+"/v1", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Phuket-Session", ep.Token)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 25 * time.Second, Transport: &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("本机核心暂时不可用")
	}
	defer resp.Body.Close()
	reply, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		var failure struct{ Error string }
		if json.Unmarshal(reply, &failure) == nil && failure.Error != "" {
			return nil, errors.New(failure.Error)
		}
		return nil, errors.New("本机请求失败")
	}
	if request.Op == "ticket" {
		var answer struct{ Ticket string }
		if json.Unmarshal(reply, &answer) != nil || len(answer.Ticket) != 32 || strings.ContainsAny(answer.Ticket, " /?#&") {
			return nil, errors.New("无效的浏览器入口")
		}
		return []byte("http://" + ep.Address + "/#ticket=" + answer.Ticket), nil
	}
	return reply, nil
}

func submission(args []string) (task.Request, error) {
	var r task.Request
	f := flag.NewFlagSet("submit", flag.ContinueOnError)
	file := f.String("file", "", "选择一个文本或表格文件")
	f.StringVar(&r.Goal, "goal", "", "任务目标")
	f.StringVar(&r.Mode, "mode", "analyze", "analyze、hash 或 compose")
	f.BoolVar(&r.Paused, "pause", false, "先暂停")
	f.BoolVar(&r.Model, "model", false, "允许发送目标及统计摘要到指定模型")
	f.StringVar(&r.Nonce, "nonce", task.ID(), "重试时可重用请求编号")
	if err := f.Parse(args); err != nil {
		return r, err
	}
	if f.NArg() > 0 {
		return r, errors.New("请检查提交参数")
	}
	if *file != "" {
		r.Name = filepath.Base(*file)
		if !task.ValidFile(r.Name) {
			return r, errors.New("不支持该文件名或文件类型")
		}
		info, err := os.Lstat(*file)
		if err != nil || !info.Mode().IsRegular() || info.Size() > task.MaxText {
			return r, errors.New("请指定不超过 192 KiB 的普通文本文件")
		}
		input, err := os.Open(*file)
		if err != nil {
			return r, err
		}
		defer input.Close()
		actual, err := input.Stat()
		if err != nil || !os.SameFile(actual, info) {
			return r, errors.New("源文件已更改")
		}
		data, err := io.ReadAll(io.LimitReader(input, task.MaxText+1))
		if err != nil {
			return r, err
		}
		r.Body = string(data)
		if r.Goal == "" {
			r.Goal = "文件报告 · " + r.Name
		}
	}
	return r, r.Validate()
}

func run(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Println(help)
		return nil
	}
	switch args[0] {
	case "status", "stop", "url", "open", "version":
		if len(args) != 1 {
			return errors.New("此命令不接受额外参数")
		}
	}
	if args[0] == "version" {
		fmt.Println(httpapi.Version)
		return nil
	}
	home, err := homeDir()
	if err != nil {
		return err
	}
	req := httpapi.Request{}
	switch args[0] {
	case "serve":
		return serve(home, args[1:])
	case "status":
		req.Op = "state"
	case "url", "open":
		req.Op = "ticket"
	case "stop":
		req.Op = "stop"
	case "submit":
		s, err := submission(args[1:])
		if err != nil {
			return err
		}
		req.Op, req.Submit = "submit", &s
	case "show", "events":
		if len(args) != 2 {
			return errors.New("请提供任务 ID")
		}
		req.ID = args[1]
		req.Op = "task"
		if args[0] == "events" {
			req.Op = "history"
		}
	case "act":
		if len(args) < 4 || len(args) > 5 {
			return errors.New("需要 ID、版本号、操作和可选草稿摘要")
		}
		rev, err := strconv.ParseInt(args[2], 10, 64)
		if err != nil || rev <= 0 {
			return errors.New("无效的版本号")
		}
		req.Op = "control"
		req.Control = &engine.Control{ID: args[1], Revision: rev, Action: args[3]}
		if len(args) == 5 {
			req.Control.Digest = args[4]
		}
	default:
		return errors.New("未知命令，请查看 phuket help")
	}
	reply, err := call(home, req)
	if err != nil {
		return err
	}
	if args[0] == "open" {
		return browser(string(reply))
	}
	fmt.Println(strings.TrimSpace(string(reply)))
	return nil
}
func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
