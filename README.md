# DeepSeek SuperAgent

## Phuket Agent · 个人设备试用版

**先从 [M2 设备协作](phuket/mesh/README.md) 开始。** 用自己的电脑组成一个测试组，在任意一端交代任务。固定核心按授权、系统、CPU 和可用内存分配文件统计与校验工作。三端可以查看同一任务的执行进度、选择依据和报告。[三台实机验收](phuket/mesh/RESULTS.md)核对了 12 个任务、36 份设备视图。

如果只想先在一台电脑上试用，可以运行下面两条命令，打开 [M1 单机工作台](phuket/README.md)，选择「核对订单金额」。默认离线执行，模型解读按任务选择。

```sh
make m1-build
./build/phuket serve --open
```

| 想验证的能力 | 本机复现 | 得到的证据 |
| --- | --- | --- |
| [M0 调度权接管](lab/m0/README.md) | `make m0` | [12 个故障场景](lab/m0/RESULTS.md)及独立的[三台实机 30 次接管](lab/m0/FIELD.md) |
| [M1 单机运行](phuket/README.md) | `make m1` | [离线统计、模型规划、重启恢复与审阅保存](phuket/RESULTS.md) |
| [M2 设备协作](phuket/mesh/README.md) | `make m2` | 本机四进程演练。[实机记录](phuket/mesh/RESULTS.md)另外使用了三台电脑 |
| [M3 工程快照](phuket/snapshot/README.md) | `make m3` | [未提交修改、分块续传、定向检查、冲突和审批](phuket/snapshot/RESULTS.md) |

这些入口分别构建、使用独立目录。四个默认演练都在本机使用合成数据。M0 的接管试验与 M3 的工程写回还未接入 M2 工作台。试用期间没有对旧版数据库做升级或迁移。

## 既有 SuperAgent 2.1.0

**2.1.0** · 一个面向个人设备的主动工作助理。服务器发现异常后自行复查、整理证据，在你返回时提交一份待审草稿。Mac、Windows 与 Linux 能接力完成任务，并同步对话、记忆和成果。

**[主动工作与审查](docs/AUTONOMY.md)** · **[三端协作指南](docs/WORKFLOWS.md)** · **[设计研究与来源](docs/RESEARCH.md)** · **[验收样例](evals/README.md)**

**[部署与维护](docs/DEPLOY.md)** · **[本地工作台](http://127.0.0.1:17735/)** · **[调度规则](hub/routing.py)** · **[测试](tests/test_hub.py)**

![SuperAgent 工作台。左侧是会话，中间是任务输入区，右侧显示设备和共享记忆。](docs/workspace.png)

*早期界面示例，使用虚构的设备名称、负载和记忆。当前版本另有主动工作、成果库、常用流程、本对话约定和运行回顾。此项目为独立实验，与 DeepSeek 官方无隶属关系。*

## 不打开对话也能开始工作

完成[部署](docs/DEPLOY.md)后，在服务器登记明确的只读来源，并在[主动工作](http://127.0.0.1:17735/#watch)中查看结果。全新安装默认没有监测目标。配置范例见 [watch.example.json](deploy/watch.example.json)。

| 事件 | 系统主动完成的工作 | 交给你决定 |
| --- | --- | --- |
| 服务异常、HTTP 5xx、接口延迟、业务断言失败 | 复查同一接口和同组服务，合并持续异常，可选用 DeepSeek 选择只读检查并生成建议 | 采纳内部诊断或忽略 |
| 已登记入口文件变更、服务实例变化 | 重新检查关联目标，用稳定字段基线识别状态码正常时的结构退化 | 核查是否与预期发布一致 |
| 电脑或服务器空间不足、终端持续高负载 | 汇总指标及复测证据 | 判断是否需要人工处理 |
| 专用收件目录出现 CSV | 在文件所在的电脑统计常用数值列、计算摘要，原件保留 | 审阅汇总并存入成果库 |
| `fleet.task.txt` 内容为“三端工具自测” | 自动向在线终端派发合成测试并复核 | 审查结果，决定是否保留 |

普通采样、收件和自测无需模型。输入不能发起任意命令。监测仅覆盖登记的目标，采纳不会修改生产服务。接入边界、异常阈值和停用方法见[操作指南](docs/AUTONOMY.md)。

```sh
superagent watch
superagent inbox
make autonomy
```

`make autonomy` 在隔离环境启动测试服务，模拟 HTTP 200 但合计错误的情况。它验证异常发现、准备、重复信号合并、恢复和待审，不需要真实服务器或模型密钥。

## 一句话触发多步任务

上传 [sales.csv](examples/sales.csv)，输入“分析这份 CSV，校验 SHA-256，并把统计报告保存为 Markdown”。也可以明确指定每一步的设备。

```mermaid
flowchart LR
  I[合成 CSV] --> A[Linux 统计]
  I --> B[Windows 核验输入摘要]
  A --> M[Mac 合并并保存]
  B --> M
  M --> V[另一台终端复核文件]
  V --> R[原会话交付]
```

预期有三行数据、数量合计 10、金额合计 46。统计与校验的实际执行端由约束和负载决定。需要最后一步复核时，请在任务中说明“最后复核报告”。

- **先规划**可以在执行前查看有依赖关系的步骤。卡片支持确认、暂停、取消、只重试失败步骤和查看单步证据。
- **成果库**支持下载、引用已有文件和跨端保存副本。**常用流程**只保留工具与设备要求，复用时重新提供输入。
- **本对话约定**在同一条会话跨端生效。**共享记忆**跨会话生效。两种编辑都有并发冲突检查。
- **运行回顾**分开统计执行结果、用户反馈、模型请求和网关报告的 token。展开派工记录可比较候选设备得分。

## 试一次跨端协作

完成[三端安装](docs/DEPLOY.md)后，从任意一台设备打开 `http://127.0.0.1:17735/`。保持“自动分配”，输入以下任意一条任务。

| 输入 | 系统会做什么 |
| --- | --- |
| `/plan 检查 Windows 显卡，同时在 Linux 跑分，最后在 Mac 保存报告` | DeepSeek 建议执行计划，协调服务校验约束，等你确认后再分配。 |
| `/selftest` | 每台电脑各做四项固定检查。协调端核验数据后择一汇总。 |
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

- **路由**。明确的设备检查、附件、记忆和巡检需求走本地规则。明确的纯文本问答跳过额外分类。其他请求由模型建议任务类别和设备偏好。调度器检查在线状态、工具、设备限制和占用情况，再结合 CPU 负载、逻辑核心数、上次会话、近期工作、同工具的超时记录和模型建议打分。
- **执行**。终端主动连接云端，普通用户权限运行，每台一次处理一个作业。系统只支持代码内列出的工具。没有任意命令执行、远程桌面、自动安装软件或扫描个人文件的能力。
- **故障处理**。设备心跳间隔约 1.5 秒，超过 14 秒未收到心跳视为离线。领取与执行使用 22 秒租约，运行期间续期，单次最长 155 秒，最多 3 次分配。过期结果被拒绝，重复回传按租约去重。指定设备不可用时任务等待，不自动放宽限制。
- **记忆**。所有电脑访问同一个持久化数据库。每条会话内部按序处理，独立会话可同时运行。模型使用显式记忆、本对话约定和当前对话最近最多 12 轮、总计约 14,000 字符的历史。设备重连后重新读取云端状态。编辑共享记忆时会检查版本冲突。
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
superagent files
superagent recipes
superagent stats
```

`ask` 等待任务结束，`send` 立即返回任务编号。`ask` 和 `send` 省略 `--thread` 时续接最近会话。`--target` 支持 `auto`、`remote`、`all`、`gpu`、`mac`、`windows`、`linux`。`task` 和 `cancel` 使用任务编号，`download` 使用带有 `artifact` 的作业编号，可从 `task --json` 返回值的 `jobs` 中取得。

## 开发

```sh
make test
make race
make integration
make autonomy
make web-test
make build
```

`make test` 包含离线路由重放。单独执行 `make eval` 可比较固定用例。`make integration` 在临时数据库和文件夹里运行 Python 与 Go 的真实工具链，模拟三台终端的身份和传输。`make web-test` 需要 Node.js 24 和 npm，从锁文件安装测试依赖并运行独立的 DOM 测试。应用本身不需要 npm。

- `hub/` 包含 Python 协调器、SQLite、模型接口、调度规则和 SSH 中继。
- `node/` 是 Go 终端、内嵌网页与本地工具。
- `deploy/` 包含部署脚本、systemd 单元和不含密钥的配置示例。
- `tests/` 和 `node/*_test.go` 覆盖队列、租约、重连、记忆、文件安全、前端接口权限和并发响应。

## 使用边界

这是单用户、互信设备的演示。所有登记的电脑都可以查看共享会话、修改记忆、取消任务和下载产物。本机浏览器和同一操作系统上的本地程序也在信任范围内。请勿将网页反向代理到公网或在多用户服务器上直接共享终端。

所有受信终端均可审查事项和开关已登记来源。主动研判加载经过筛选的数值和状态，不转发原始日志、代码或收件文件正文。服务器保存对话、手动上传的附件、任务结果和审查记录。无附件的模型规划会发送任务说明。对话和文档生成可能向配置的第三方服务发送提示词、部分历史、当前约定和共享记忆。上传的附件正文不进入模型请求。不要输入密钥、密码或敏感资料，内置凭据检测只能拦截部分常见模式。归档不会删除历史，移除记忆也不会擦除旧对话。协调服务离线时无法提交新任务，恢复后终端自动重连。

[安装、更新、停用、备份与密钥轮换指南](docs/DEPLOY.md)
