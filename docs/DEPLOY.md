# 安装与维护

适用于同一个人控制的三台电脑和一个 Ubuntu 协调服务。所有已登记设备都可查看会话、下载产物、修改记忆和取消任务。请勿将不互信的用户放进同一部署。

## 1. 构建

开发机准备 Python 3.11+、Go 1.23+、Make、Git。运行时，服务端使用 Python 标准库与 SQLite，电脑端只需要系统 OpenSSH 和一个编译好的程序。Windows 应安装 OpenSSH 客户端。

```sh
make test
make race
make integration
make autonomy
make build
```

可选的 `make web-test` 使用 Node.js 24 和 npm，在 `tests/web/` 中安装测试依赖。应用运行时不需要这些依赖。

`make race` 在支持 Go 竞态检测且有 C 编译器的开发机上执行。默认产物位于 `build/`。Mac 为 Apple Silicon，Linux 和 Windows 为 x86-64。其他架构可在对应电脑上运行 `go build -trimpath -o superagent ./node`。网页资源已内嵌。

## 2. 准备设备密钥

以下步骤在每台电脑单独做一次。每台设备生成不同的 Ed25519 密钥。已有配置的设备升级时跳过这一步。

**macOS 或 Linux**

```sh
umask 077
mkdir -p "$HOME/.superagent/outputs"
cd "$HOME/.superagent"
ssh-keygen -t ed25519 -f device -N '' -C superagent-node
```

**Windows**

在 PowerShell 中执行。

```powershell
$base = Join-Path $env:USERPROFILE '.superagent'
New-Item -ItemType Directory -Force -Path (Join-Path $base 'outputs') | Out-Null
Set-Location $base
ssh-keygen.exe -t ed25519 -f device -C superagent-node
```

Windows 下两次按回车保留空密钥口令，供后台服务登录。用文件权限保护密钥，保留当前用户、系统和管理员的必要访问权限。不要让其他普通账号读取。

把三份 `device.pub` 复制到服务器上的私有临时目录，如 `/root/superagent-enroll`，分别命名为 `mac.pub`、`windows.pub`、`linux.pub`。只复制公钥。不要把 `device` 私钥放到服务器或仓库。

## 3. 准备服务器

使用启用 systemd、OpenSSH Server 和 Python 3.11+ 的 Ubuntu。三台电脑都要能通过 SSH 到达它。可以使用 Tailscale 地址，也可以使用能直接到达的 SSH 主机。终端不要求彼此可达。默认只使用已有的 SSH 端口 22，系统不会给云端开 HTTP 端口。

在服务器可信控制台核验主机公钥。

```sh
sudo ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub
sudo cat /etc/ssh/ssh_host_ed25519_key.pub
```

在仓库根目录准备服务端配置。

```sh
sudo install -d -m 700 -o root -g root /etc/superagent
sudo install -m 600 deploy/hub.env.example /etc/superagent/hub.env
sudoedit /etc/superagent/hub.env
sudoedit /etc/superagent/model.key
sudo chmod 600 /etc/superagent/model.key
```

- `SA_API` 填 OpenAI 兼容网关的 HTTPS 基址，例如 `https://gateway.example.com/v1`。服务会追加 `/chat/completions`。
- `SA_MODEL` 填该网关实际提供的 DeepSeek 模型 ID。需支持非流式对话，路由优先使用 JSON 对象输出。模型客户端默认传入 `thinking.type=disabled`。
- `SA_LABEL_MAC`、`SA_LABEL_WINDOWS`、`SA_LABEL_LINUX` 是可在消息里引用的设备别名。请使用彼此不同的名字。
- `model.key` 只放一行 API 密钥。不要写 `Bearer`，不要将密钥放在命令参数、代码或提交记录里。

```sh
sudo sh deploy/install-hub.sh --install /root/superagent-enroll
sudo systemctl status superagent-hub.service --no-pager
```

安装脚本建立两个用途分离的系统用户。`sa-hub` 运行服务并拥有数据库。`sa-link` 的每个公钥都绑定一个固定设备，由 `restrict,command=...` 限制为转发应用数据。中继拒绝远程命令。SSH 的系统配置需要允许该账号使用指定公钥登录。限制性策略如 `AllowUsers` 可能需要管理员在现有规则中允许 `sa-link`。

## 4. 固定主机身份

在每台电脑的 `~/.superagent` 目录创建两个文件。请将下列域名换成**同一个**实际主机名或地址。

`config.json`

```json
{"hub":"hub.example.com","port":17735}
```

`known_hosts` 是一行文本，格式如下。第二、三个字段来自步骤 3 核验过的公钥，主机名不带端口。客户端启用了严格校验。

```text
hub.example.com ssh-ed25519 REPLACE_WITH_VERIFIED_BASE64_PUBLIC_KEY
```

文件使用 UTF-8 无 BOM 或 ASCII。配置里的 `port` 是本机网页的端口，不是 SSH 端口。

## 5. 运行终端

先在前台运行 `superagent serve`，或直接使用下列登录启动脚本。两种运行方式共用一个本机端口。安装更新时把新版本放在安装目录外。

```sh
# 在 Mac 上
sh deploy/install-node.sh build/superagent-darwin-arm64
# 在 Linux 上
sh deploy/install-node.sh build/superagent-linux-amd64
```

Windows 在交互登录的目标用户会话内使用 PowerShell。脚本会注册一个按用户登录启动的任务，无需在设备上保存管理员密码。

```powershell
.\deploy\install-node.ps1 -Binary .\build\superagent-windows-amd64.exe
& "$env:USERPROFILE\.superagent\superagent.exe" status
```

安装完成后使用浏览器打开 [本地工作台](http://127.0.0.1:17735/)。每台电脑都使用同一个本地地址。浏览器里的 `127.0.0.1` 总是指当前电脑。本地服务不向局域网其他用户提供网页。Mac/Linux 的命令行入口是 `~/.local/bin/superagent`，Windows 是 `%USERPROFILE%\.superagent\superagent.exe`。

## 启用主动感知（可选）

协调服务默认读取 `/etc/superagent/watch.json`。初次安装若文件不存在，会创建空目标配置。参照[感知源接入指南](AUTONOMY.md)登记允许访问的本地接口、服务、文件和收件目录。配置维护在服务器上，切勿把真实配置提交到公开仓库。启用日志计数还需显式启动用于指定服务的独立采集进程。

## 6. 验收

1. 在三台设备分别运行 `superagent status`，确认三台均在线且当前身份不同。
2. 在第一台输入 `记住：演示报告使用简体中文`，在其余两台确认共享记忆可见。
3. 在第二台输入 `检查有独立显卡的电脑，告诉我显存大小`，查看领取记录。若没有支持的 GPU，任务会等待，可随时取消。
4. 在第三台输入 `/report`，确认三个采样作业与一个汇总作业，下载校验过的文档。
5. 在另一端选择同一条会话并继续提问。发送 `/memory` 可查看长期记忆。

6. 打开[多步协作说明](WORKFLOWS.md)，验证并行统计、汇总、复核和 /selftest。查看三台设备的版本与功能可使用 `superagent status --json`。

7. 如果已经登记监测源，运行 `superagent watch`。对每个预期来源核对采样时间与状态，确认没有误把离线当成恢复。用合成数据进行收件测试。

## 7. 升级与密钥轮换

- 建议先按第 8 节做一次快照。先更新协调服务，再更新三台终端，最后刷新已打开的网页。多步任务只分配给声明支持新协议的设备，旧终端可能导致相应步骤等待。
- 更新云端代码后，运行 `sudo sh deploy/install-hub.sh --update`。会短暂重连，数据库保留。
- 更新终端时，重新运行步骤 5 的对应安装脚本。请不要把新程序直接覆盖到正在使用的可执行文件上。
- 更换模型密钥后，用 `sudoedit /etc/superagent/model.key` 保存，再执行 `sudo systemctl restart superagent-hub`。若另有使用该密钥的应用，先确认迁移顺序。
- 更换终端密钥时，保留其他两份公钥，更新对应的公钥文件，再执行 `sudo sh deploy/install-hub.sh --keys /root/superagent-enroll`。要让已建立的连接立即重新验证，再重启协调服务。旧凭据请在对应平台撤销。
- 换 SSH 主机密钥时，从可信控制台核验新公钥，逐个更新 `known_hosts`。不要关闭主机校验。

## 8. 备份和恢复

数据库含对话、记忆、任务详情、附件和交付正文。请保护备份文件。以下命令通过 SQLite 的在线备份接口生成一份私有快照。

```sh
sudo python3 - <<'PY'
import os, sqlite3, time
from pathlib import Path
os.umask(0o077)
folder = Path("/var/backups/superagent")
folder.mkdir(mode=0o700, parents=True, exist_ok=True)
path = folder / time.strftime("shared-%Y%m%d-%H%M%S.sqlite3")
src = sqlite3.connect("file:/var/lib/superagent/shared.sqlite3?mode=ro", uri=True)
dst = sqlite3.connect(path)
src.backup(dst)
assert dst.execute("PRAGMA integrity_check").fetchone() == ("ok",)
dst.close()
src.close()
print(path)
PY
```

恢复时先停止 `superagent-hub`。将原数据库及其同名前缀的 `-wal`、`-shm` 文件一起移入备份目录留存，避免新旧文件混用。通过 `install -m 600 -o sa-hub -g sa-hub` 把验证过的快照复制到 `/var/lib/superagent/shared.sqlite3`，再重启服务。恢复较早的快照时注意旧任务可能重新排队。终端不会覆盖已存在的同名文件。

## 9. 停用与排错

| 位置 | 临时停止 | 查看状态或日志 |
| --- | --- | --- |
| 云端 | `sudo systemctl stop superagent-hub` | `sudo journalctl -u superagent-hub -n 60` |
| Mac | `launchctl bootout gui/$(id -u)/dev.superagent.demo` | `tail -n 50 ~/.superagent/node.log` |
| Linux | `systemctl --user stop superagent-node` | `journalctl --user -u superagent-node -n 50` |
| Windows PowerShell | `Stop-ScheduledTask -TaskName SuperAgentDemoNode` | `Get-Content "$env:USERPROFILE\.superagent\node.log" -Tail 50` |

如需禁用自动启动，云端或 Linux 使用对应范围的 `systemctl disable --now`，Windows 使用 `Disable-ScheduledTask -TaskName SuperAgentDemoNode`，Mac 停用后把 `~/Library/LaunchAgents/dev.superagent.demo.plist` 移出 LaunchAgents 目录。停用不会删除历史或产物。

常见问题包括用户尚未登录、终端休眠、SSH 访问受限、主机指纹不一致、模型额度不足，以及网页被其他程序占用。SSH、数据库和模型服务是三条独立检查路径。先看 `status` 和节点日志，再检查服务端日志。
