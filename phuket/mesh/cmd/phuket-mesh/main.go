// phuket-mesh is an explicitly enrolled, independent M2 trial endpoint.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/fleet"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/link"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/pair"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/portal"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/wire"
)

const help = `Phuket Agent · M2 设备协作
  phuket-mesh init --name NAME [--listen PRIVATE_IP:PORT] [--tools analyze,hash]
  phuket-mesh card
  phuket-mesh invite --card FILE --pin DEVICE_ID --out FILE [--tools analyze,hash]
  phuket-mesh join --invite FILE --core CORE_ID
  phuket-mesh revoke --device DEVICE_ID --grant GRANT_ID
  phuket-mesh serve [--duration 20m] [--port 17738] [--open]
  phuket-mesh open|url|stop
  phuket-mesh status
  phuket-mesh submit --file FILE [--goal TEXT] [--mode analyze|hash]
          [--platform auto|darwin|linux|windows] [--prefer-other] [--pause]
          [--peers ID,ID] [--id 32_HEX]
  phuket-mesh show TASK_ID
  phuket-mesh pause|resume|cancel TASK_ID REVISION

PHUKET_MESH_HOME 指定独立设备目录。只有核心指定 --listen。
默认设备不执行工具。--tools 要在执行端初始化和核心登记时分别批准。
只传递 public-card.json 和发给该设备的邀请，另行核对双方指纹。`

func home() (string, error) {
	if v := os.Getenv("PHUKET_MESH_HOME"); v != "" {
		return filepath.Abs(v)
	}
	u, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(u, ".phuket-mesh"), nil
}
func printJSON(v any) error { return json.NewEncoder(os.Stdout).Encode(v) }
func parseTools(raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	tools := strings.Split(raw, ",")
	if !pair.ValidTools(tools) {
		return nil, errors.New("工具范围必须为 analyze、hash 或空")
	}
	slices.Sort(tools)
	return tools, nil
}
func parse(f *flag.FlagSet, args []string) error {
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("多余参数")
	}
	return nil
}
func setup(dir string, args []string) error {
	f := flag.NewFlagSet("init", flag.ContinueOnError)
	label := f.String("name", "", "设备显示名")
	addr := f.String("listen", "", "仅核心绑定的私网 IPv4 和端口")
	tools := f.String("tools", "", "本机愿意承担的工具")
	if err := parse(f, args); err != nil {
		return err
	}
	caps, err := parseTools(*tools)
	if err != nil {
		return err
	}
	id, err := pair.Create(dir, *label, *addr, caps)
	if err != nil {
		return err
	}
	return printJSON(map[string]any{"id": id.Card.ID, "label": id.Card.Label, "card": filepath.Join(dir, pair.CardFile), "core": id.IsCore()})
}
func join(id *pair.Identity, args []string) error {
	f := flag.NewFlagSet("join", flag.ContinueOnError)
	file := f.String("invite", "", "仅属于此设备的邀请")
	pin := f.String("core", "", "另行确认的核心设备指纹")
	if err := parse(f, args); err != nil {
		return err
	}
	var v pair.Invitation
	if err := pair.ReadPublic(*file, &v); err != nil {
		return err
	}
	if err := id.Join(v, *pin); err != nil {
		return err
	}
	return printJSON(map[string]any{"id": id.Card.ID, "core": v.Core.ID, "grant": v.Grant, "claim_by_ms": v.ClaimBy})
}
func invite(s *fleet.Store, args []string) error {
	f := flag.NewFlagSet("invite", flag.ContinueOnError)
	path := f.String("card", "", "对方的公开名片")
	pin := f.String("pin", "", "另行确认的对方设备指纹")
	out := f.String("out", "", "保存邀请的新文件")
	tools := f.String("tools", "", "核心授予该设备的工具")
	if err := parse(f, args); err != nil {
		return err
	}
	if *out == "" {
		return errors.New("需要邀请输出路径")
	}
	if _, err := os.Lstat(*out); !errors.Is(err, os.ErrNotExist) {
		return errors.New("邀请文件已存在或不可访问")
	}
	caps, err := parseTools(*tools)
	if err != nil {
		return err
	}
	var card pair.Card
	if err := pair.ReadPublic(*path, &card); err != nil {
		return err
	}
	v, err := s.Enroll(card, *pin, caps)
	if err != nil {
		return err
	}
	if err = pair.WritePublic(*out, v); err != nil {
		return errors.Join(err, s.Revoke(v.Peer, v.Grant))
	}
	return printJSON(map[string]any{"device": v.Peer, "grant": v.Grant, "claim_by_ms": v.ClaimBy, "expires_ms": v.Until})
}
func revoke(s *fleet.Store, args []string) error {
	f := flag.NewFlagSet("revoke", flag.ContinueOnError)
	device := f.String("device", "", "要移除的设备指纹")
	grant := f.String("grant", "", "当前授权编号")
	if err := parse(f, args); err != nil {
		return err
	}
	if err := s.Revoke(*device, *grant); err != nil {
		return err
	}
	return printJSON(map[string]string{"revoked": *device})
}
func snapshot(path string) ([]byte, error) {
	if !task.ValidFile(filepath.Base(path)) {
		return nil, errors.New("请指定受支持的普通文件")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > wire.InputLimit {
		return nil, errors.New("限 96 KiB 以内的普通文本文件")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, errors.New("读取前文件已变化")
	}
	data, err := io.ReadAll(io.LimitReader(f, wire.InputLimit+1))
	if err != nil {
		return nil, err
	}
	end, err := f.Stat()
	if err != nil || int64(len(data)) != info.Size() || end.Size() != info.Size() || !end.ModTime().Equal(info.ModTime()) {
		return nil, errors.New("读取期间文件变化，请重新提交")
	}
	return data, nil
}
func recipients(s *fleet.Store, raw string) ([]*wire.Audience, error) {
	if raw == "" {
		return nil, nil
	}
	status, err := s.Status()
	if err != nil {
		return nil, err
	}
	set := map[string]bool{status.ID: true, status.Core: true}
	if raw != "none" {
		for _, id := range strings.Split(raw, ",") {
			set[id] = true
		}
	}
	var audience []*wire.Audience
	for _, m := range status.Members {
		if set[m.Audience.Device] {
			audience = append(audience, m.Audience)
		}
	}
	if len(audience) != len(set) {
		return nil, errors.New("接收范围必须使用已知设备的完整编号")
	}
	return audience, nil
}
func submit(s *fleet.Store, args []string) error {
	f := flag.NewFlagSet("submit", flag.ContinueOnError)
	file := f.String("file", "", "本机文件")
	goal := f.String("goal", "", "任务目标")
	tool := f.String("mode", "analyze", "analyze 或 hash")
	platform := f.String("platform", "auto", "auto、darwin、linux 或 windows")
	prefer := f.Bool("prefer-other", false, "优先其他可用设备")
	pause := f.Bool("pause", false, "核心受理后先暂停")
	id := f.String("id", "", "重试时复用的 32 位小写十六进制编号")
	peers := f.String("peers", "", "其他接收设备，none 仅发起端与核心，留空为最近同步的设备组")
	if err := parse(f, args); err != nil {
		return err
	}
	data, err := snapshot(*file)
	if err != nil {
		return err
	}
	if *platform == "auto" {
		*platform = ""
	}
	if *goal == "" {
		*goal = "复核 " + filepath.Base(*file)
	}
	a, err := recipients(s, *peers)
	if err != nil {
		return err
	}
	input := &wire.Input{Goal: *goal, Filename: filepath.Base(*file), Body: data, Sha256: task.SHA(string(data)), Tool: *tool, TargetOs: *platform, PreferOther: *prefer}
	job, err := s.Submit(*id, input, *pause, a)
	if err != nil {
		return err
	}
	return printJSON(map[string]any{"task": job, "local": true, "input_sha256": input.Sha256})
}
func serve(s *fleet.Store, args []string) error {
	f := flag.NewFlagSet("serve", flag.ContinueOnError)
	duration := f.Duration("duration", 0, "可限定演示运行时长")
	port := f.Int("port", 17738, "本机工作台端口，0 为随机")
	open := f.Bool("open", false, "打开本机工作台")
	if err := parse(f, args); err != nil {
		return err
	}
	if *duration < 0 || *port < 0 || *port > 65535 {
		return errors.New("时长或端口无效")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if *duration > 0 {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, *duration)
		defer stop()
	}
	a := link.New(s)
	return a.WithLocal(ctx, func(ctx context.Context) error { return portal.Run(ctx, s, a, *port, *open, cancel) })
}
func run(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Println(help)
		return nil
	}
	if args[0] == "version" {
		fmt.Println(fleet.Version)
		return nil
	}
	root, err := home()
	if err != nil {
		return err
	}
	if args[0] == "init" {
		return setup(root, args[1:])
	}
	if len(args) == 1 && slices.Contains([]string{"open", "url", "stop"}, args[0]) {
		return portal.Owner(root, args[0])
	}
	id, err := pair.Load(root)
	if err != nil {
		return err
	}
	if args[0] == "card" && len(args) == 1 {
		return printJSON(id.Card)
	}
	if args[0] == "join" {
		return join(id, args[1:])
	}
	if !id.Paired() {
		return errors.New("请先通过已核对的邀请加入设备组")
	}
	s, err := fleet.Open(id)
	if err != nil {
		return err
	}
	defer s.Close()
	switch args[0] {
	case "invite":
		return invite(s, args[1:])
	case "revoke":
		return revoke(s, args[1:])
	case "serve":
		return serve(s, args[1:])
	case "submit":
		return submit(s, args[1:])
	case "status":
		if len(args) == 1 {
			q, err := s.Status()
			if err != nil {
				return err
			}
			return printJSON(q)
		}
	case "show":
		if len(args) == 2 {
			v, err := s.View(args[1])
			if err != nil {
				return err
			}
			return printJSON(v)
		}
	case "pause", "resume", "cancel":
		if len(args) == 3 {
			rev, err := strconv.ParseUint(args[2], 10, 64)
			if err != nil {
				return errors.New("请输入有效版本号")
			}
			cmd, err := s.Control(args[1], rev, args[0])
			if err != nil {
				return err
			}
			return printJSON(map[string]any{"command": cmd, "task": args[1], "local": true})
		}
	}
	return errors.New("请检查参数，运行 phuket-mesh help 查看命令")
}
func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
