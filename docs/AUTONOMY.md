# 主动工作与审查

打开 [主动工作](http://127.0.0.1:17735/#watch) 查看待审事项，在 [感知源](http://127.0.0.1:17735/#sources) 检查上次采样结果、调整每个来源的模式。三台电脑共用一份状态。主动采集由部署的服务持续运行，不要求浏览器开着，也不需要用户先发一条消息。

### 处理过程

```mermaid
flowchart TD
  A[登记的服务、接口、部署文件与终端] --> B[本地提取状态、结构或统计]
  B --> C{来源启用且达到阈值}
  C -->|否| D[更新健康状态]
  C -->|是| E{已有相同事件}
  E -->|是| F[合并计数和恢复记录]
  E -->|否| G{处理策略}
  G -->|仅观察| H[等用户决定是否开始]
  G -->|自动准备| I[独立复查与只读工具]
  H -->|开始| I
  I --> J[草稿和证据]
  J --> K{用户审查}
  K -->|采纳| L[内部成果库]
  K -->|忽略| M[关闭事项]
```

- **观察者**处理已授权的数据源。已登记的本机 HTTP 检查、磁盘、服务状态、错误计数和代码指纹，均由服务器进程直接检查。电脑离线时这些检查仍然运行。
- **执行者**按固定权限准备证据。异常最多使用两次模型请求，第一次可以选择重复采样、核对关联服务或检查资源，第二次准备诊断与回归建议。模型不能选择地址、构造命令、开通权限或直接修改文件。预算不足时使用本地规则。
- **使用者**从任何一台受信设备查看证据和时间线。采纳只在内部成果库中保存快照。找回正常状态不会自动删除待审记录。默认的新消息不会发送到待审线程中。

### 先试本机收件

在已经启用收件来源的电脑上运行 `superagent inbox` 查看专用目录。只监听当前用户 `~/.superagent/inbox/` 的第一层，不读取桌面上的其他文件。用户名或工作路径中含空格时请保留命令中的引号。

```sh
cp examples/sales.csv "$HOME/.superagent/inbox/sample.csv"
printf '%s\n' '请帮我做三端工具自测并准备报告。' > "$HOME/.superagent/inbox/fleet.task.txt"
superagent watch
```

在 Windows PowerShell 中同样可以写入专用目录。示例使用一个新文件名。

```powershell
$inbox = Join-Path $env:USERPROFILE '.superagent\inbox'
'服务器状态' | Set-Content -Encoding UTF8 -LiteralPath (Join-Path $inbox 'status.task.txt')
& "$env:USERPROFILE\.superagent\superagent.exe" watch
```

| 收到的文件 | 先完成的工作 | 传给协调端 |
| --- | --- | --- |
| `.csv`、`.tsv` | 统计行列、合计、均值、极值 | 文件名、大小、摘要、行列数、常用数值列汇总 |
| `.md`、`.txt`、`.json`、`.log` | 文本计数、摘要校验 | 文件名、大小、摘要、行数、字符数 |
| `.task.txt`，单独一行“三端工具自测” | 给在线终端分派固定的合成测试，校验真实返回值，合并结果 | 文件名、大小、摘要、任务类型和执行证据 |
| `.task.txt`，单独一行“服务器状态” | 复查已启用服务、接口、资源与日志计数 | 同上 |
| `.task.txt`，单独一行“三端资源” | 从最新心跳对比三端负载和余量 | 同上 |
| 无法匹配的请求 | 留给用户处理 | 不将原文当作命令，也不转给模型 |

收件只允许 UTF-8、最大 192 KiB、普通文件。文件名使用中文、字母、数字、下划线、空格、括号、点号或连字符。隐藏文件、符号链接、硬链接、目录和超限文件会跳过。应用每六秒采样一次，需要两次文件大小和修改时间相同。相同来源、文件名与内容摘要只建一次单。文件不变时原地保留即可。更换内容或文件名会产生新事件。关闭来源后不再接收新事件；重新开启时仍留在目录里的未处理文件可能被处理。

自动统计只上传白名单列，如数量、金额、收入、成本、单价、amount、price、qty 等，最多 24 列。这个目录属于可信工作区，**文件名和数字汇总也可能敏感**。勿放入口令、客户隐私或财务明细。凭据检测只能拦截部分明显模式。收件路径与手动上传分开，手动上传仍按原来的规则传递附件正文。

### 服务器接入

先按[部署说明](DEPLOY.md)安装协调器和设备。新安装不指定来源时，感知配置为空。由服务器管理员在 `/etc/superagent/watch.json` 中登记允许的目标，权限为 root 所有、0600。服务通过 systemd 的 LoadCredential 获取只读副本。浏览器不能新增网络地址、日志单位、代码路径或命令。

[完整示例](../deploy/watch.example.json)需要按自己项目修改。只启用已核实无副作用的接口。以下给出一个最小配置。

```json
{
  "model_advice": false,
  "daily_model_limit": 6,
  "targets": [
    {"id":"web","kind":"service","unit":"example.service","label":"业务进程","group":"web"},
    {"id":"check","kind":"http","label":"订单接口","port":8080,"path":"/smoke","field":"summary.total","expected":46,"track_shape":true,"group":"web"},
    {"id":"entry","kind":"python","label":"入口文件","path":"/opt/example/main.py","group":"web"},
    {"id":"disk","kind":"disk","label":"服务器磁盘","free_min":5,"interval":60},
    {"id":"mac-load","kind":"terminal","label":"Mac 资源","node":"mac","cpu_max":95,"free_min":3,"failures":5},
    {"id":"inbox-mac","kind":"folder","label":"Mac 收件","node":"mac"}
  ]
}
```

```sh
sudoedit /etc/superagent/watch.json
sudo chmod 600 /etc/superagent/watch.json
sudo systemctl restart superagent-hub
superagent watch --json
```

上面的最后一条命令在电脑端执行。每个来源要使用唯一、稳定的 ID。收件目录 ID 必须为 `inbox-mac`、`inbox-linux` 或 `inbox-windows`。常规来源默认每 30 秒检查，连续两次异常触发、连续两次正常标记恢复。资源和接口的间隔可在 10 至 3600 秒之间设置。不要把未恢复的旧来源 ID 用于另一个项目。

**HTTP 校验**仅向 `127.0.0.1` 的指定端口和路径发 GET 请求，不跟随重定向，不接受带查询参数的地址。响应读取上限 64 KiB。支持简单 JSON 点路径、数值、布尔值及限定的状态枚举。真实业务校验应优先选择固定数据的只读样例。静态健康页只能说明该页满足约定。

**结构学习**在设置 `track_shape: true` 后启用。以三次合格响应的稳定字段为参照，保留字段路径摘要及类型，不保存响应正文。新增字段可通过，稳定字段缺失或类型变化会触发复查。只处理至多四层和 128 个字段，不遍历数组元素。首次学习期间应使用已知正常版本。预期的破坏性变更通过人工确认后，管理员可递增 `shape_epoch` 重新学习。模型看不到字段路径摘要、源码和原始 JSON。

**发布复查**覆盖显式登记的单个 Python 入口文件与 systemd 服务实例。只检查 `/opt` 或 `/srv` 下 512 KiB 以内的指定常规 Python 文件，解析语法并记录指纹，不导入模块。入口指纹或服务实例变化时，复查同组最多五个其他来源。服务五分钟内至少三次启动变化也会进入连续异常判断。实例变化不代表一定发布了新代码。

**可选日志统计**在需要的服务器上单独启用。给 `example.service` 配置 `{"id":"logs","kind":"journal","label":"应用错误","unit":"example.service","group":"web","min_errors":1}`，再执行以下步骤。

```sh
sudo systemctl enable --now superagent-signals@example.service
sudo systemctl restart superagent-hub
sudo systemctl status superagent-signals@example.service --no-pager
```

日志采集进程通过临时系统用户的 journal 组读取权限，使用固定的 `_SYSTEMD_UNIT` 过滤指定服务。它运行在独立网络命名空间里，只写近两分钟的 5xx、异常栈、内存错误、未捕获异常与超时行数。计数反映匹配行数，同一业务故障可能产生多条日志。采集进程启动前的历史不回填。协调服务只读计数快照，不拥有 journal 组权限。禁用时可用 `sudo systemctl disable --now superagent-signals@example.service`。

### 限制、权限与复查

- 正常采样、等待、收件和固定自测不产生模型请求。`model_advice` 开启时，外部模型仅接收异常类别和白名单状态、数值。服务启动时读取预算。`daily_model_limit` 表示环境研判在滚动 24 小时内最多预留的请求次数，普通聊天另行计算。已发起但未返回的请求仍占用名额。
- “仅观察”只建卡，等人点击开始核查。“暂停”停止该来源的后续采样与准备，已经发出的模型请求无法撤销。重新启用不会自动取消旧审查。收件来源只有自动和暂停两种模式。保存的模式跨重启保留。
- 终端自测仅接受固定测试作业，最多等待 45 秒，五分钟内不重复自动派工。服务器复查只对已经登记的目标进行。普通聊天、模型输出、日志和文件内容不能取得生产写权限。
- 待审事项可以被所有受信终端访问。采纳生成内部 Markdown，**不会把建议应用到生产、执行补丁或对外发信**。忽略保留审查轨迹。审查采用版本检查，旧页面不能覆盖另一端的决定。
- 当前没有通用的业务错误证明器。未登记的项目、缺少业务断言的逻辑错误、采样间隔内消失的问题，以及监控主机本身完全中断的情况，未必能被本机观察者发现。

```sh
superagent watch
superagent watch --history
superagent task 25
superagent sense check observe
superagent sense check auto
superagent sense inbox-mac off
superagent review 25 prepare
superagent review 25 accept
```

根据实际编号选择操作，`accept` 和 `dismiss` 为互斥的最终决定。重新核查只适用于仍已登记的服务来源。命令行从服务读取当前版本再提交决定。

### 可重复演练

`make autonomy` 会以临时数据库和本机 HTTP 测试服务，从正常切换到 HTTP 200 但合计错误的状态，验证自主发现、去重、恢复与待审。不读取真实项目或模型密钥。示例中的候选修复局限于固定合计函数，使用五组独立算例，不执行任意模型文本。`make integration` 另测合成文件请求、真实 Go 工具和显式审查。

设计参考 [Google SRE 的黑盒和白盒监测](https://sre.google/sre-book/monitoring-distributed-systems/)、[Prometheus 的持续判定](https://prometheus.io/docs/prometheus/latest/configuration/alerting_rules/)、[Alertmanager 的告警去重](https://prometheus.io/docs/alerting/latest/alertmanager/)、[systemd 的运行实例标识](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html)及 [DeepSeek 原型中的授权边界](https://github.com/deepseek-ai/dsh-superagent-prototype/blob/main/docs/002-authorization.md)。
