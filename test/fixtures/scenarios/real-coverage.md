# 真实模型 / 真实部署 UI 端到端覆盖清单

与 `work-environments.json` 的 150 条可执行配置矩阵配合，`test/e2e/playwright/tests/real/` 通过浏览器 UI 操作覆盖真实模型与真实平台行为（不直接调内部函数）：

| 文件 | 场景数 | 覆盖的工作环境/任务 |
|---|---:|---|
| `30-real-model-assistant.spec.ts` | 4 | 管理员模型连接测试、员工对话真实回答与刷新保留、工作区文件创建、上传 Excel/Word 读取总结 |
| `31-live-office-bench.spec.ts` | 10 | OSWorld 适配办公任务：Word/Excel/PPT 编辑、公式/数值、结构/格式、回读验证与下载（输入在 `fixtures/office-bench`） |
| `32-live-mcp-oauth.spec.ts` | 1 | 管理员登记外部 MCP → OAuth 每用户授权 → 同步批准 → 两个员工各自授权 → 助理调用外部工具身份隔离 |
| `33-live-context-compaction.spec.ts` | 1 | 小窗口读 200KB 长日志，自动上下文压缩且首尾信息答对，数据库核对 `context_compacted` |
| `34-live-app-builder.spec.ts` | 1 | 真实模型一句话新建设备报修应用 → 提议接受 → 预览 |
| `35-live-platform-oauth-accounts.spec.ts` | 1 | 界面建 CRM 应用/角色/本地账号绑定/OAuth 客户端 → 员工授权 → 平台 MCP 调用、数据隔离与只读权限拒绝 |
| `36-live-parallel.spec.ts` | 1（3 并发任务） | 三个员工浏览器上下文同时对话，答案正确且任务时间重叠 |
| `38-live-personal-mcp-oauth.spec.ts` | 1 | 员工个人自定义 MCP 向导（发现元数据 + 动态客户端注册）→ 人工 OAuth 允许 → 完成连接 → 助理 whoami 返回本人账号 |
| `39-live-browser-bridge.spec.ts` | 1 | 真实 Chromium 加载扩展 → `/me/browser` 连接码 → 插件弹窗人工确认 → WSS 配对 → 助理经浏览器桥打开测试页并读取标题 |
| `test/fixtures/assistant/create/*.yaml`（`test/assistant-eval/run.sh`） | 20 | 20 个「新建应用」需求（12 个模板对应 + 8 个模板之外）真实模型生成、校验、自动修复、完整应用判定 |

覆盖矩阵：
- 配置/提示/循环/工具/安全/个人 MCP：150 条（`work-environments.json`，`TestWorkEnvMatrix` 逐条执行）；
- 真实模型构建助手：20 条（`tools/aieval` + `run.sh`）；
- 真实模型个人助理办公：10 条（31 文件）+ 4 条（30 文件）；
- 真实部署权限/MCP/OAuth/并发/上下文/浏览器桥：32、33、35、36、38、39 文件；
- 浏览器扩展核心单元/真实 Chromium CDP：`browser-extension/tests/*.test.cjs`（协议、配对、保护期、页面动作、真实 CDP 操作）。

运行矩阵：`/usr/local/go/bin/go test -tags ne -run TestWorkEnvMatrix ./internal/platform ./internal/assistant`
