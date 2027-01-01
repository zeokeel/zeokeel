# AI 工作环境/需求组合场景矩阵

`work-environments.json` 包含 **150 条**工作环境/需求组合场景（要求：至少 100 条、各种场景），用于补齐评测场景多样性。每条场景都有独立的 `id`、`category`、`environment`、`requirement`、`assertion` 与 `expected`。矩阵由测试直接读取并逐条执行：

| 类别 | 数量 | 覆盖内容 | 执行测试 |
|---|---:|---|---|
| `assistant-office` | 30 | 6 种文件（docx/xlsx/pptx/csv/pdf/md）× 5 种任务（读取/编辑/新建/核验/总结）× 8k/16k/128k 上下文窗口；验证办公提示、技能重载、回读校验、present_files 与摘要转录窗口预算 | `internal/platform`: `TestWorkEnvMatrix` |
| `assistant-runtime` | 30 | 沙箱命令可用/不可用 × 能力目录可用/不可用 × 上下文窗口 × 文件类型；验证 shell/目录/办公指引按环境开关，且永远有任务推进纪律 | `internal/platform`: `TestWorkEnvMatrix` |
| `loop-behavior` | 30 | 相同工具重复、相同错误重复、有效进展、检索无命中、多工具交替 × 6 个阈值；验证循环保护、同一错误保护与无进展提示/收尾 | `internal/platform`: `TestWorkEnvMatrix` |
| `assistant-safety` | 20 | 10 条本地只读命令（不弹审批）与 10 条写入/联网/执行脚本命令（仍须审批）；验证读过外部内容后的命令审批边界 | `internal/platform`: `TestWorkEnvMatrix` |
| `assistant-mcp` | 10 | 个人 MCP 连接工具数 1–260：≤30 直接下发、>30 目录模式（mcp_tool_describe/mcp_tool_call）、>200 截断提示；直接与目录调用解析及未知工具错误 | `internal/platform`: `TestWorkEnvMatrix` |
| `builder-prompt` | 30 | 15 个业务模板/需求 × 新建/修改模式；验证构建提示的提交前自检、row_version/branding/条件/CEL 规则与 `template_get` 内置工具 | `internal/assistant`: `TestWorkEnvMatrixBuilderPrompt` |

这 150 条是**可执行的环境/提示/循环/安全/MCP 配置矩阵**，与真实模型端到端测试（`test/e2e/playwright/tests/real/`，覆盖构建助手 20 例评测、个人助理办公 10 题、真实 MCP/OAuth、并发、长上下文压缩、个人 MCP 向导等）配合，形成「配置矩阵 + 真实模型 UI 端到端」两层覆盖。

运行：

```sh
/usr/local/go/bin/go test -tags ne -run TestWorkEnvMatrix ./internal/platform ./internal/assistant
```

新增场景时保持至少 100 条（当前 150），并在对应 `TestWorkEnvMatrix` 分支实现 `assertion`；不要只加 JSON 不执行。
