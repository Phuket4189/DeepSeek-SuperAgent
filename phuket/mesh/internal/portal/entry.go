package portal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/fleet"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/link"
)

var ticketPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func browser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = os.Unsetenv("PHUKET_API_KEY")
	if err := cmd.Start(); err != nil {
		return errors.New("无法打开浏览器，请使用 phuket-mesh url")
	}
	go cmd.Wait()
	return nil
}

func Run(ctx context.Context, s *fleet.Store, a *link.Actor, port int, open bool, stop func()) error {
	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return errors.New("工作台端口不可用，请选择 --port 0")
	}
	defer ln.Close()
	site := newPortal(s, a, ln.Addr().String(), stop)
	dir, err := os.OpenRoot(s.Identity.Home)
	if err != nil {
		return err
	}
	defer dir.Close()
	data, err := json.Marshal(site.ep)
	if err != nil {
		return err
	}
	temp := ".session-" + task.ID()
	if err = dir.WriteFile(temp, data, 0600); err != nil {
		return err
	}
	defer dir.Remove(temp)
	if err = dir.Rename(temp, "endpoint.json"); err != nil {
		return err
	}
	defer dir.Remove("endpoint.json")
	httpd := &http.Server{Handler: site, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 20 * time.Second, IdleTimeout: 45 * time.Second, MaxHeaderBytes: 16 << 10}
	done := make(chan error, 1)
	go func() { done <- httpd.Serve(ln) }()
	fmt.Printf("Phuket Agent %s · 本机工作台 %s · 运行 phuket-mesh open 进入\n", fleet.Version, site.ep.Address)
	if open {
		if err := browser("http://" + site.ep.Address + "/#ticket=" + site.mint()); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	select {
	case <-ctx.Done():
		until, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if err = httpd.Shutdown(until); err != nil {
			_ = httpd.Close()
		}
		if e := <-done; e != nil && !errors.Is(e, http.ErrServerClosed) {
			return e
		}
		return err
	case err = <-done:
		_ = httpd.Close()
		return err
	}
}
func Owner(home, action string) error {
	file := filepath.Join(home, "endpoint.json")
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1024 ||
		runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return errors.New("请先启动本机 phuket-mesh serve")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var ep address
	if json.Unmarshal(b, &ep) != nil {
		return fleet.ErrInvalid
	}
	addr, err := netip.ParseAddrPort(ep.Address)
	if err != nil || addr.Addr() != netip.MustParseAddr("127.0.0.1") || len(ep.Owner) != 64 {
		return fleet.ErrInvalid
	}
	route := "/ticket"
	if action == "stop" {
		route = "/stop"
	} else if action != "open" && action != "url" {
		return fleet.ErrInvalid
	}
	req, err := http.NewRequest("POST", "http://"+ep.Address+route, strings.NewReader("{}"))
	if err != nil {
		return err
	}
	req.Header.Set("X-Phuket-Local", ep.Owner)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Timeout: 8 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("本机设备服务不可用")
	}
	defer resp.Body.Close()
	var reply struct {
		Ticket   string
		Stopping bool
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&reply) != nil {
		return errors.New("暂时不能打开本机入口")
	}
	if action == "stop" {
		if !reply.Stopping {
			return fleet.ErrInvalid
		}
		fmt.Println("正在停止本机设备服务")
		return nil
	}
	if !ticketPattern.MatchString(reply.Ticket) {
		return fleet.ErrInvalid
	}
	url := "http://" + ep.Address + "/#ticket=" + reply.Ticket
	if action == "url" {
		fmt.Println(url)
		return nil
	}
	return browser(url)
}
