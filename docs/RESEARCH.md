# 三台电脑如何协作，怎样判断迭代有没有用

调研日期为 2026-12-19。设计对象是一位用户、三台异构终端和一个私有协调服务。以下把材料里的观察、我们自己的选择和可验证的验收条件分开。

## 从两条视频出发

抽查了两条视频多个时间点的画面与内嵌字幕，并核对作者简介及引用的文章。这里不收录视频素材或逐字稿。

| 播放位置 | 观察 | 对产品的影响 |
| --- | --- | --- |
| [MiniMax 07:55](https://www.bilibili.com/video/BV1zvCEzVE6F/?t=475) 和 [10:35](https://www.bilibili.com/video/BV1zvCEzVE6F/?t=635) | 程序工具能消化大量中间信息，历史反复进入上下文也有成本 | 计算、等待、合并和校验优先由程序完成。统计模型请求次数和网关实际报告的用量 |
| [MiniMax 14:09](https://www.bilibili.com/video/BV1zvCEzVE6F/?t=849) | 分屏监督会把调度负担转移给用户 | 在原对话显示一张任务卡，默认展示结果与异常，可展开看每一步 |
| [MiniMax 18:37](https://www.bilibili.com/video/BV1zvCEzVE6F/?t=1117) 和 [20:13](https://www.bilibili.com/video/BV1zvCEzVE6F/?t=1213) | 已经验证的工作方法可再次使用 | 把真实失败提炼成不含用户数据的样例和回归检查，复用时重新检查条件 |
| [gdymind 07:20](https://www.bilibili.com/video/BV1mZCrzdE5k/?t=440) 和 [14:55](https://www.bilibili.com/video/BV1mZCrzdE5k/?t=895) | 多个执行者可能重复探索、领取同一问题 | 协调服务集中维护依赖、所有权和租约。只并行化能独立验收的步骤 |
| [gdymind 15:46](https://www.bilibili.com/video/BV1mZCrzdE5k/?t=946) 和 [22:43](https://www.bilibili.com/video/BV1mZCrzdE5k/?t=1363) | 等待外部事件与管理有限上下文需要不同机制 | 等待设备不轮询模型。向下游传递完成步骤的必要产物，不重发全部会话 |
| [gdymind 25:31](https://www.bilibili.com/video/BV1mZCrzdE5k/?t=1531) 和 [34:48](https://www.bilibili.com/video/BV1mZCrzdE5k/?t=2088) | 重放、评价与验收决定了优化方向 | 固定输入和验收器，检查文件、摘要、依赖顺序和重复执行。仅凭模型宣称完成不能过关 |

## 工程和产品决策

### 1. 一个目标可以包含多种工具

[Cursor 的长期协作复盘](https://cursor.com/blog/scaling-agents)记录了共享锁造成的等待，也介绍了规划、执行、判断的分工。[DeepSeek 的公开原型](https://github.com/deepseek-ai/dsh-superagent-prototype/blob/main/docs/001-domain.md)把对话、任务和一次派工分开。由此采用一条消息对应一个任务、一个任务对应多个有依赖的作业。用户指定的范围是硬约束，终端只接收自己的输入。

[Google 等团队的对照研究](https://arxiv.org/abs/2512.08296)指出，多体协作的收益与任务结构有关。对话、翻译等串行请求只选一个执行端。文件统计和校验可以并行。最终交付必须等待所有必需输入。设备空闲不意味着应该创建更多工作。

### 2. 保留中间结果，限制失败范围

[Argo 的 DAG](https://argo-workflows.readthedocs.io/en/latest/walk-through/dag/)把依赖声明和运行顺序分开。[LangGraph 持久化](https://docs.langchain.com/oss/python/langgraph/persistence)与 [Temporal 的幂等约定](https://docs.temporal.io/activity-definition)提示，进度需要落盘，重试还要考虑已发生的副作用。这里继续用 SQLite 做单写入点，保留已经验收的结果。设备确认前断电仍可能发生重复尝试，应把结果去重与物理执行次数分开说明。

[GitHub Actions 的依赖图](https://docs.github.com/en/actions/how-tos/monitor-workflows/use-the-visualization-graph)、[局部重跑](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/re-run-workflows-and-jobs)和[产物交接](https://docs.github.com/en/actions/tutorials/store-and-share-data)给了三个界面问题清晰答案。用户要知道卡在哪一步、从哪一步继续、拿到的文件是哪一份。[Linear 的活动设计](https://linear.app/developers/agent-interaction)也把执行动态放回用户原来的工作上下文。保留会话作为入口，避免另开一套调度控制台。

### 3. 成本需要和验收一起看

[MiniMax 技术报告](https://arxiv.org/html/2612.13801v1)与[开源实现](https://github.com/MiniMax-AI/minimax-code)考虑了模型成本、用户投入和能力复用。其第 8 节也说明部分注意力指标来自近似估算。这个 Demo 不把其他厂商的节省比例当成本机结果。任务按实际调用记录分开显示规划与生成。网关未提供 token 时标明未知，不从字数估算账单。

[Anthropic 的并行编译器实验](https://www.anthropic.com/research/building-c-compiler)和[评测方法](https://www.anthropic.com/research/demystifying-evals-for-ai-agents)说明，验收应关注环境中的最终状态。[HarnessGym](https://harnessgym.com/)强调将候选改进放到独立环境验证后重放。这里使用匿名样例、真实终端和独立校验器三层检查。不会自动加载、运行或发布模型写出的新工具。

### 4. 互操作留边界

[A2A 规范](https://a2a-protocol.org/latest/specification/)将能力、任务状态、消息和产物分开描述。借用这组边界有利于以后接入其他执行器。当前节点仍走受限 SSH，未声称兼容 A2A，也不依赖 Kubernetes、外部队列或其他调度服务。

## 升级前的可复现问题

基线为 Git 提交 `c106b7a`，用纯本地函数 `simple_action` 与 `scope` 检查，不需要凭据或模型调用。

| 请求 | 1.2.0 实测选择 | 有效验收条件 |
| --- | --- | --- |
| 上传 CSV 并要求分析、计算 SHA-256、保存 Markdown | 仅选 hash | 两项独立计算，最终文件同时含统计与源文件摘要 |
| Linux 统计附件，Windows 计算哈希，Mac 保存报告 | 仅选 hash，目标 auto | 每步的执行端和工具均正确，汇总端不需要原始附件 |
| 检查 Windows 显卡，在 Linux 跑 CPU 基准，最后在 Mac 写简报 | 普通 report，目标 auto | 不给三台设备重复下相同任务，Mac 收到两份结果后交付 |
| 对比三台电脑的系统版本 | system，目标 all | 保留原有多端读取，不额外生成文件或调用模型 |

## 每轮迭代的做法

1. 记录一个真实失败或明确需求。把敏感数据替换成合成输入。
2. 找对应的一手材料，说明设计选择和不适用的前提。
3. 先写验收条件，再实现。保留单步、异常、重连和越权的回归用例。
4. 使用同一组样例比较结果、额外模型调用和重做步骤。只在结果正确时讨论效率。
5. 以小提交发布代码与脱敏结论。真实任务、设备标识、会话、文件、密钥都留在私有部署。
