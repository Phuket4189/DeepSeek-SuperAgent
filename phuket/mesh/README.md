# Phuket Agent · M2 设备协作

**让自己的电脑之间交接一份真实工作。** 任一已配对设备选择一个小文件，在本机排队。用户指定的固定核心检查范围、平台、工具和负载，向其中一台设备派工。执行端返回报告。核心按原快照复算后，获准的各端可以打开同一份报告、查看当时的候选设备和任务进度。

[三台实机的验收记录](RESULTS.md) · [单机版](../README.md) · [早期接管试验](../../lab/m0/RESULTS.md)

**当前边界**　这是七天的隔离测试组，版本 `0.2.0-m2`。仅支持文件统计和文件摘要。没有远程终端命令、工程目录访问、原项目写回、模型转发或开机常驻。界面展示可核对的步骤、执行证据和选机理由。核心中断时可离线排队，需要原核心恢复。M0 的多数接管原型没有接入此版本。

## 先在一台电脑上验证

在仓库根目录运行，使用 Go 1.26+ 和 Python 3.9+。

```sh
make m2             # 单元测试、静态检查、编译、四进程演练
make m2-race        # 竞态检测
make m2-web         # 需要 Node 和 npm，使用 tests/web 的锁文件
make m2-platforms   # 编译 Mac arm64、Windows x64、Linux x64
```

`make m2` 使用真实的进程、SQLite 和双向 TLS，所有进程都在当前这台电脑。它覆盖核心离线、发起端重启、重复提交、原件持续编辑、设备迟到、撤销、取消和多端对账。不会读取已有的设备密钥或调用任何付费接口。

## 组建一个固定核心设备组

下面以 Mac 为核心，也可以更换成能被其他设备访问的电脑。各设备使用独立的本机目录。先将对应的可执行文件复制到各自新建的 `Phuket-Agent-M2` 目录，命名为 `phuket-mesh` 或 `phuket-mesh.exe`。从该目录运行以下命令。开发包已采用这个布局。请使用临时样例，不要导入工作项目或把真实账号凭据放到目录内。

**1. 每端设置本地目录。** 该环境变量只作用于当前终端，每次新开终端请指向同一位置。若留空，命令行使用用户主目录下的 `.phuket-mesh`。

```sh
# macOS / Linux
export PHUKET_MESH_HOME="$PWD/profile"
```

```powershell
# Windows PowerShell
$env:PHUKET_MESH_HOME = Join-Path $PWD 'profile'
```

**2. 在核心上初始化一次。** 将 `PRIVATE_IP` 改为这台电脑实际持有的 Tailscale 或局域网 IPv4 地址。端口 17737 仅为例子。只在本机试验时可以使用回环地址。程序拒绝公网地址和通配监听。

```sh
./phuket-mesh init --name Mac --listen PRIVATE_IP:17737 --tools analyze,hash
```

**3. 在每个协作端分别初始化。** 选定允许这台设备执行的工具。不指定 `--tools` 时，这台设备只能提交和查看获准的任务。Windows 可将命令中的程序名换为 `.\phuket-mesh.exe`。

```sh
./phuket-mesh init --name Linux --tools analyze,hash
./phuket-mesh card
```

仅将 `profile/public-card.json` 通过可信渠道交给核心，例如另存为 `linux-card.json`。在设备本机核对输出的完整 `id`。不要复制或共享 `device.key`、`endpoint.json`、数据库或整个工作目录。

**4. 在核心上逐台登记。** 把 `DEVICE_ID` 换为刚才核对的指纹。可授予的工具以协作端主动声明的范围为限。邀请文件使用不存在的新路径。

```sh
./phuket-mesh invite --card linux-card.json --pin DEVICE_ID --tools analyze,hash --out invitation-linux.json
./phuket-mesh serve --open
```

**5. 在协作端核对并加入。** 将专属邀请安全交给对应设备，并独立核对初始化核心时显示的完整 `CORE_ID`。邀请在 20 分钟内领取并完成第一次握手。试验组在核心初始化七天后到期，届时停止跨端工作，保留本地目录。新一轮试验请使用新目录。

```sh
./phuket-mesh join --invite invitation-linux.json --core CORE_ID
./phuket-mesh serve --open
```

`serve` 在前台运行。`--duration 30m` 可限制单次运行时间。已配对后可运行包内的 `Start.command`、`Start.cmd` 或 `sh Start.sh`。工作台仅在本机回环端口 17738 提供服务。发生端口冲突可加 `--port 0`。无图形桌面时去掉 `--open`，用命令行操作。`open` 可重新进入正在运行的工作台。`url` 只供本人使用，入口一分钟内有效且仅能使用一次。

## 发送和审阅

在工作台选择「使用订单样例」，确认工作目标、平台和可见设备。点击「交给核心分配」。选择「接收后暂停」可以先观察受理状态，再由原发起端恢复。示例应显示三条订单、数量合计 9、金额合计 46。点击「分配依据」查看各设备分数与排除原因。点击「成果报告」核对原文并按需下载副本。已同步数据不会被自动清除。

命令行示例使用包内的订单样例，`TASK_ID` 和 `REVISION` 从最新输出读取。

```sh
./phuket-mesh status
./phuket-mesh submit --file orders.csv --goal "核对订单" --prefer-other --pause
./phuket-mesh show TASK_ID
./phuket-mesh resume TASK_ID REVISION
./phuket-mesh show TASK_ID
./phuket-mesh stop
```

- 同一个请求可以复用 `--id` 指定的 32 位小写十六进制随机编号。内容或设备授权变化时要创建新任务。没有收到回执时自动沿用原编号。
- `--platform darwin|windows|linux` 是硬条件。留空或 `auto` 允许系统选择。`--prefer-other` 在符合条件的其他设备上加分。所有外部设备不合适时，本机仍可入选。
- `--peers ID,ID` 可以缩小本次接收范围，`--peers none` 只保留发起端和核心。省略时使用发起端最近成功同步的设备列表。每项任务记录具体设备与当时的授权版本。工作台打开后新加入的设备需更新列表并主动勾选。
- `pause`、`resume`、`cancel` 只接受原发起端对当前版本的决定。停机、断网或取消时，已发送的材料无法远程收回。恢复后只接受仍有效的执行尝试。
- 在核心上可使用 `revoke --device DEVICE_ID --grant GRANT_ID` 移出设备。登记输出和 `status` 中的 `members[].audience` 提供相应编号。再次配对时用全新的受控目录，旧授权不恢复。

## 调度与资料边界

1. 每端读取系统、CPU、可用内存以及固定名称的工具是否在 PATH 中。只探测是否可找到，不执行这些开发工具，不上报路径。M2 不构建 iOS、Android 或鸿蒙应用。
2. 固定核心只考虑本次范围内获准的设备。工具不匹配、系统不符合、心跳超过 12 秒、不可用读数、已有任务、可用内存不足 256 MiB 或 CPU 达 98% 的设备被排除。可用设备按空闲 CPU、核心数和可用内存加权，同分按设备编号排序。见[选择规则](internal/route/route.go)。
3. 每 2 秒左右同步心跳与状态。核心先发出不带正文的通知。接单落盘并获核心确认后再给执行端发送输入。45 秒内未确认完成时，只读步骤可以重新分配。过期尝试和非当前授权不能提交结果。核心从快照复算完整的确定性报告。
4. 输入限制为 96 KiB UTF-8 单文件，类型限 CSV、TSV、TXT、MD、JSON、LOG。选中的其他设备可以看到文件名、目标、执行依据、报告和摘要。表头、聚合值以及单行数据的统计结果也可能包含敏感信息。敏感词过滤不能替代人工核对。
5. 私钥、资料和进度都保存在各自本机目录。当前没有静态端到端加密、商业账号隔离、远程擦除或恢复码。数据库及 WAL 可能保留历史内容。工作台最近显示 80 个任务和每项最近 32 条事件。当前同步的是获准的任务与报告，尚未接通统一对话和长期记忆。

[设备协议](internal/wire/fleet.proto)采用 gRPC 与 Protobuf。配对使用双向证书验证和逐次授权检查。工程参考包括 [gRPC 认证](https://grpc.io/docs/guides/auth/)、[请求截止时间](https://grpc.io/docs/guides/deadlines/)、[Go TLS 连接验证](https://pkg.go.dev/crypto/tls#Config) 以及 [Protobuf 字段演进](https://protobuf.dev/programming-guides/proto3/)。本阶段同组设备使用一致的协议版本，拒绝未知指令。
