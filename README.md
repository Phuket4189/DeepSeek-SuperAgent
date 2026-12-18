# DeepSeek SuperAgent

一个能在 macOS、Windows 和 Linux 之间分配任务的个人助理 Demo。你可以在 Mac 上发起工作，让 Windows 检查显卡，再从 Linux 打开同一段对话，继续问刚才的结果。

**[部署与维护](docs/DEPLOY.md)** · **[本地工作台](http://127.0.0.1:17735/)** · **[调度规则](hub/routing.py)** · **[测试](tests/test_hub.py)**

![SuperAgent 工作台。左侧是会话，中间是任务输入区，右侧显示设备和共享记忆。](docs/workspace.png)

*截图使用虚构的设备名称、负载和记忆，仅展示交互界面。此项目为独立实验，与 DeepSeek 官方无隶属关系。*

## 试一次跨端协作

完成[三端安装](docs/DEPLOY.md)后，从任意一台设备打开 `http://127.0.0.1:17735/`。保持“自动分配”，输入以下任意一条任务。

| 输入 | 系统会做什么 |
| --- | --- |
| 给三台电脑做一次硬件和性能巡检，汇总生成一份 Markdown 报告 | 三端各自采集信息、运行测试，收到三份有效结果后再选一台汇总。也可以直接输入 `/report`。 |
| 检查有独立显卡的电脑，告诉我显卡型号和显存 | 从检测到 NVIDIA 独立显卡的设备中选择执行端。 |
| 在另一台电脑上运行 CPU 基准测试 | 排除发起端，在满足条件的远端中选择。 |
| 上传 CSV 后输入“分析这个表格” | 终端统计空值、合计、均值和极值，网页显示表格。 |
| 记住：写项目周报时先列出结论和风险 | 写入共享记忆，在其他电脑和新会话里继续生效。 |
| 结合刚才的对话生成一份周报，保存为 Markdown | 执行端通过云端代理调用 DeepSeek，写文件并回读校验。其他端可直接下载。 |

点开回复上方的设备名称，查看规划、派工理由、领取、重试、校验和交付记录。可以手动选定设备，也可以取消待办任务。

## 运行方式

```mermaid
flowchart TB
    M["macOS · 网页 / CLI / 执行器"] <-->|SSH| H
    W["Windows · 网页 / CLI / 执行器"] <-->|SSH| H
    L["Linux · 网页 / CLI / 执行器"] <-->|SSH| H
    H["Ubuntu 协调服务 · 受限 SSH 中继 + 本机 Unix 套接字"]
    H <--> D[("SQLite · 任务 / 会话 / 共享记忆")]
    H <-->|HTTPS| AI["配置的 DeepSeek 兼容模型"]
```

- **路由**。明确的设备检查、附件、记忆和巡检需求走本地规则。其他请求由模型给出任务类别和设备偏好。调度器检查在线状态、工具、设备限制和占用情况，再结合 CPU 负载、逻辑核心数、上次会话、近期工作和模型建议打分。
- **执行**。终端主动连接云端，普通用户权限运行，每台一次处理一个作业。系统只支持代码内列出的工具。没有任意命令执行、远程桌面、自动安装软件或扫描个人文件的能力。
- **故障处理**。设备心跳间隔约 1.5 秒，超过 14 秒未收到心跳视为离线。领取与执行使用 22 秒租约，运行期间续期，单次最长 155 秒，最多 3 次分配。过期结果被拒绝，重复回传按租约去重。指定设备不可用时任务等待，不自动放宽限制。
- **记忆**。所有电脑访问同一个持久化数据库。每条会话内部按序处理，独立会话可同时运行。模型使用显式记忆和当前对话最近最多 12 轮、总计约 14,000 字符的历史。设备重连后重新读取云端状态。编辑共享记忆时会检查版本冲突。
- **文件**。支持不超过 192 KiB 的 UTF-8 TXT、Markdown、CSV、TSV、JSON、LOG。纯文本工具统计行数、字符数和散列值。Markdown 仅写到执行端 `~/.superagent/outputs/`，不会覆盖同名原件。下载时重新校验 SHA-256。

## 命令行

以下示例假设命令已在 PATH 中。macOS 和 Linux 的默认位置是 `~/.local/bin/superagent`，Windows 可直接在 PowerShell 使用 `& "$env:USERPROFILE\.superagent\superagent.exe" status`。

```sh
superagent status
superagent ask --thread new '给三台电脑做巡检并生成报告'
superagent ask --target remote '运行 CPU 基准测试'
superagent ask --file ./sales.csv '统计销售金额'
superagent send --target linux '检查工作盘可用空间'
superagent threads
superagent history --thread THREAD_ID
superagent task --json 12
superagent cancel 12
superagent memory
superagent remember '周报使用简短的中文小标题'
superagent forget 2
superagent download 15
```

`ask` 等待任务结束，`send` 立即返回任务编号。省略 `--thread` 时续接最近会话。`--target` 支持 `auto`、`remote`、`all`、`gpu`、`mac`、`windows`、`linux`。`task` 和 `cancel` 使用任务编号，`download` 使用带有 `artifact` 的作业编号，可从 `task --json` 返回值的 `jobs` 中取得。

## 开发

```sh
make test
make race
make build
```

- `hub/` 包含 Python 协调器、SQLite、模型接口、调度规则和 SSH 中继。
- `node/` 是 Go 终端、内嵌网页与本地工具。
- `deploy/` 包含部署脚本、systemd 单元和不含密钥的配置示例。
- `tests/` 和 `node/*_test.go` 覆盖队列、租约、重连、记忆、文件安全、前端接口权限和并发响应。

## 使用边界

这是单用户、互信设备的演示。所有登记的电脑都可以查看共享会话、修改记忆、取消任务和下载产物。本机浏览器和同一操作系统上的本地程序也在信任范围内。请勿将网页反向代理到公网或在多用户服务器上直接共享终端。

服务器保存对话、附件和任务结果。使用模型时，配置的第三方服务会收到相关提示词、部分历史和共享记忆。上传的附件正文不进入模型请求。不要输入密钥、密码或敏感资料，内置凭据检测只能拦截部分常见模式。归档不会删除历史，移除记忆也不会擦除旧对话。协调服务离线时无法提交新任务，恢复后终端自动重连。

[安装、更新、停用、备份与密钥轮换指南](docs/DEPLOY.md)
