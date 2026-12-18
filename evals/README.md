# 三端路由回归

`make eval` 读取 `cases.jsonl`，按从 Mac 发起、自动分配的条件检查路由。文件用例只传“是否附带文件”的标志，实际的字节验证在后端、终端和集成测试中进行。每行包含请求、是否有附件和期望的工具与目标。多步计划还必须满足保存步骤等待前序结果、复核步骤依赖交付的条件。

可用下面的命令在仓库根目录重放历史版本。保留当前重放器，仅切换历史版本的路由代码。在信任的本地提交上使用此参数，脚本会导入所选目录的 Python 代码。

```sh
base=$(mktemp -d)
git archive c106b7a hub | tar -x -C "$base"
python3 evals/replay.py --hub "$base/hub"
python3 evals/replay.py --json
```

任何未匹配的用例都会使程序返回非零。旧版在对照实验中会出现预期的未匹配。`needs_model_classifier` 代表程序没有单独做出路由决定，实际部署可能由模型正确处理。`needs_clarification` 代表程序停下待澄清。

新增用例时先写期望结果，然后重复运行 `make test`。请勿提交真实用户提示词、附件、设备名或凭据。工具选择和交付结果属于两类验收，不能互相替代。
