# 17 测试与质量

## 17.1 测试层次

| 层次 | 工具 | 范围 | 要求 |
|---|---|---|---|
| 单元测试 | `go test`、`vitest` | 纯函数、编译器、DSL 校验、CEL 函数 | 核心包（schema、data、authz、expr、registry）行覆盖率 ≥ 80% |
| 集成测试 | `testcontainers-go` + `postgres:19` | 迁移引擎、写入管道、RLS、任务队列 | 每个测试用独立数据库（模板库克隆，< 1 秒） |
| 契约测试 | 自研 | 每个能力的 `Examples` 作为测试：输入通过 Schema、执行成功、输出符合 outputSchema | 全部能力 |
| 一致性测试 | `test/conformance` | CEL Go 与 JS 实现在同一用例上结果一致（含 `optionalOldSelf` 的 optional 类型：cel-js 以 `enableOptionalTypes: true` 创建环境、`oldSelf` 声明为 `optional<dyn>`，第 5.5.5 节）；CEL→SQL 与 Go 求值一致（第 8.6 节子集全覆盖）；MCP 协议合规（2026-07-28，以及 2025-11-25 无状态请求） | 用例集 ≥ 500 条（CEL） |
| 端到端测试 | Playwright | 关键用户路径（17.3） | 夜间/手动全量运行（每次推送只跑快速检查，见 17.4） |
| 性能测试 | `k6`（外部工具，不进依赖）；没有 k6 时用 `test/perf/loadgen`（Go 标准库实现，同一份清单、请求、标签与阈值，输出与 k6 摘要相同结构的 JSON，ADR-099） | 第 1.5 节指标 | 每个里程碑运行，结果入库对比；结果分 "验收"（第 1.5 节硬件）与 "本机基线"（其他硬件，只用于发现回退与瓶颈），见第 15.12 节；夜间 CI 用缩小档，属于本机基线（ADR-483） |
| 混沌测试 | 自研脚本 | 迁移中途杀进程、数据库主备切换、网络中断 | 迁移引擎每个阶段都覆盖 |
| 客户端兼容性验证 | 手工 + 脚本 | 用 Claude、Cursor 等主流 MCP 客户端的当前版本实测 2026-07-28 协议、MRTR 与 URL 模式 elicitation；不支持时验证降级路径（2025-11-25 无状态请求、非 URL 模式时返回确认链接文本，第 10.6.3 节）（第 19 章 Q11） | M1 第 4 周完成，之后每个里程碑复测 |
| 浏览器扩展 | `node --test`（`browser-extension/tests/`）+ `scripts/package.sh` 打包校验（CMake target `test-extension`/`extension-package`，CI `check-web`） | 协议纯函数（URL 白名单、配对校验、组桥桥接核心）；不使用浏览器自动化 | 每次合并运行 |
| 安全测试 | `go test`、Playwright | 出站请求规则（第 16.6 节：协议限定、内网地址允许、重定向次数、超时、大小上限、请求记录）；DSL 导入时 API 组名改写（第 5.2.4 节）；CSP 无违规（端到端测试监听 `securitypolicyviolation` 事件，出现即失败，第 16.2 节）；`platform.confirmation.view` / `decide`、`platform.consent.get` / `decide` 经非界面通道调用在 registry 第 ① 步视为不存在（`ChannelMCP` 为 JSON-RPC `-32602`，`ChannelWorkflow` / `ChannelAssistant` 为 `not_found`，第 10.6.1 节），界面中会话用户 ≠ 冻结的 `user_id` 时返回 forbidden；确认重复提交只执行一次 | Go 部分每次合并运行；Playwright/CSP 部分随端到端夜间/手动运行 |

**测试目录与入口（与第 3.7 节仓库树一致）：**
- Go：单元/集成随包（`internal/**/*_test.go`、`cmd/zeokeel/*_test.go`）；共享测试辅助在 `test/pgtest`、各包 `*test` 子包；
- 端到端：`test/e2e/`（Go e2e + `fakellm`/`fakeserve`/`extsink` 假服务）与 `test/e2e/playwright/`（独立 pnpm 包；CMake target `test-playwright` 或 CI `e2e` job）；
- 一致性：`test/conformance`；跨语言/跨模块夹具：`test/fixtures`（例如 `notification_links.json`、`assistant/create/*.yaml`）；
- DSL 检查器完备性（ADR-508，第 5.16 节）：正负用例库与语义变异测试在 `cmd/zeokeel`（`dsl_corpus*_test.go`、`dsl_fuzz*_test.go`），放行的变异在 PostgreSQL 临时 schema 中预演；
- 性能/模糊/混沌：`test/perf`、`test/fuzz`、`test/chaos`、`test/fakemcp`（夜间 CI）；`test/assistant-eval/run.sh` → `tools/aieval`（AI 助手在线评测入口，需 `ZEOKEEL_EVAL_URL` 与 `ZEOKEEL_EVAL_PASSWORD`）；
- 前端：各包/应用 `*.test.ts(x)`（vitest，`pnpm run test`）；浏览器扩展：`browser-extension/tests/*.test.cjs`（`node --test`）。

## 17.2 迁移引擎的专项测试

1. **计划快照测试：** 每种 DSL 变更（第 6.6.2 节操作表中的每一行）有输入（旧 DSL、新 DSL）和期望的计划（文本快照）。
2. **往返测试：** 随机生成 DSL 变更序列（属性测试），执行后用 introspect 读取数据库实际结构，与物理模型比较必须完全一致。
3. **中断恢复：** 在每个步骤前后注入失败（`failpoint` 风格的测试钩子，只在测试构建中启用），重新运行后结果与无中断时一致。
4. **并发写入：** 迁移过程中持续写入（每秒 200 次），迁移结束后数据无丢失、无不一致，写入失败率 < 0.1%（只允许重试一次后成功的 42703 类错误）。
5. **版本矩阵：** PG 19.0 和最新 19.x 小版本。

## 17.3 关键用户路径（端到端）

1. 首次安装 → 登录 → 从模板创建 CRM 应用 → 新建客户和商机。
2. 修改 DSL 增加字段和校验规则 → 发布 → 表单中出现新字段并校验生效。
3. 商机赢单触发审批 → 审批人同意 → 状态变更 → 自动化流程创建合同。
4. 销售只能看到自己的商机，经理能看到下属的；对不可见记录的直接访问返回 404。
5. MCP 客户端完成 OAuth 授权（授权码 + PKCE、CIMD）→ 查询 → 创建 → 需要确认的操作返回 URL 模式 elicitation（或降级结果）并打开确认页 → 用户确认 → 客户端通过 MRTR 重试或 `confirmation_get` 取得结果（第 10.6.3 节）。
6. 字段改名 → 旧名字在别名期内仍可用 → 期满后清理。
7. 上传附件 → 无权用户无法下载。
8. 只读 token 调用写工具 → 返回 403 `insufficient_scope` → 客户端追加授权后成功（第 10.9.4 节）。
8a. **开放 API（ADR-080）：** 用户在 "个人设置 → API 令牌" 创建只读令牌 → 以 `Authorization: Bearer` 调用 `/api/call` 查询成功、写入返回 `insufficient_scope` → `/api/openapi.json` 只列出令牌范围内的能力 → 吊销后 60 秒内返回 401（`cmd/zeokeel` 的 `TestServe_APITokens`，mock 端到端 `50-api-tokens.spec.ts`）。

v2 新增（第 1.6 节使用旅程）。需要模型的路径使用 `test/e2e/fakellm`：一个按用例脚本返回固定回复与工具调用的 OpenAI 兼容假服务（e2e 启动时把 `assistant.base_url` 指向它；出站请求默认允许回环地址，ADR-027），保证结果确定：

9. **冒烟：** 以平台管理员、应用构建者、终端用户三种身份遍历控制台与应用站点的全部固定路由（第 12.2 节），无未捕获异常、无控制台错误、无 CSP 违规；工作台在 0 个应用与 12 个应用时都正常渲染。
10. **描述建应用（AI）：** 构建者在工作台输入需求 → 向导创建应用（`stage: draft`）→ 假模型先追问一次、再给出提议（首次提议含一个校验错误，验证自动修复循环把它修好）→ 全部接受 → 预览四个标签可见 → 测试版就绪 → 生成示例数据 → 在 `/t/<key>/` 新建一条记录 → 发布到正式版 → 终端用户打开 `/a/<key>/` 看不到任何测试数据，可以新建记录。
11. **模板建应用（无 AI）：** 未配置模型时工作台以模板为主入口 → 选 "费用报销" → 测试版生成示例数据（来自 `samples/`）→ 以 "employee" 角色视角提交报销 → 审批人不是测试成员时由发起人代审批 → 发布 → 正式版中走一遍报销审批。12 个模板各有一条 "从模板新建 → 测试版种子数据 → 主流程走通" 的冒烟用例（可并行）。
12. **分步构建：** 未配置模型时用分步构建建一个 2 对象、1 角色、1 审批的应用并发布，表单与列表按设计显示。
13. **对话式迭代：** 已上线应用中让 AI "增加字段并修改审批条件" → 只接受字段项（依赖项自动勾选）→ 测试版同步后字段可用、审批未变 → 逐项撤销该字段 → 草稿与正式版一致（草稿被丢弃）。并发：两个标签页分别接受提议，后者得到 "提议已过期"。
14. **测试环境隔离：** 测试版中触发带 Webhook 与 `call: http` 的流程 → 外部假服务没有收到请求，`testenv.effects` 列出两条拦截记录；测试版 MCP 端点 `/mcp/apps/<key>/test` 用正式版令牌访问返回 401；清空测试版后记录数为 0、正式版不变；同步受阻（不可执行的变更）→ 重置后恢复。
15. **站点外观与移动端：** 修改 `branding`（主色、Logo、`navLayout: top`）→ 测试版站点立即生效、正式版发布后生效；移动 UA 访问 `/a/<key>/` 被 302 到 `/m/a/<key>/`；未登录访问站点 → 登录后回到原地址；构建中应用对终端用户显示 "应用尚未发布"。

**Agent 平台新增（第 20 章）：**

16. **沙箱生命周期：** 沙箱可用（默认启用；`runtime doctor`/`runtime selftest` 通过）→ 用户发起任务，`user_runtime` 出现 `state = running` 的行 → 执行 `bash -c "echo hi; sleep 1"` 返回 stdout → 任务结束 → `sessions/<runtime_id>/` 目录被删除、`users/<uid>/workspace/` 仍在 → 再发起一个新任务，得到**新的** `runtime_id` 且 `workspace` 里上次的文件可见。
17. **沙箱隔离负向用例**（第 16.7 节测试要求）：在沙箱内尝试二次 overlay、`ptrace` 兄弟进程、写 `/sys/fs/cgroup/release_agent`、访问 `/proc/1/root`——**全部必须失败**；尝试直连数据库端口必须失败（只有 `zeokeel-call` 通道可用）。
18. **出网与流量记录：** 沙箱内 `curl https://example.com` 成功（不设白名单）→ `platform.sandbox_egress` 出现该主机的 `bytes_out` / `bytes_in` 均 > 0 的行；用原始 TCP socket（不读 `HTTP_PROXY`）连同一地址**仍成功**且仍被计数；任务终态后立即查询能看到完整的最后一段流量（强制 flush）。
19. **计费预扣与硬停：** 部门预算设为极小值 → 发起任务，模型调用返回 `budget_exceeded`，任务转 `failed`；确认 `usage_record` 有预扣行且 `settled` 正确、`billing_account.used` 未被写成负数；并发两个任务同时预扣，总额不超 `budget`。
20. **任务状态机与恢复：** 构造 `waiting_user`（模型调 `ask_user`）→ 提交回答 → 回到 `running` → `done`；对 `done` 的任务点「停止」返回 `conflict`；杀进程后重启，`state = running` 但 lease 过期的任务按「有副作用无结果 → `blocked`」处理，**不重复执行已完成的工具调用**（幂等键可查）。
21. **多 Agent 与黑板：** 主助理派发 2 个子任务 → 子 Agent 写入黑板 → 主助理读黑板汇总 → 主助理**不能**直写业务数据（返回 `forbidden`）；黑板单条目超 64KB 被拒。
22. **MCP 按人授权取最严：** 用户同时属于「部门 A（readonly）」与「组 B（write）」→ 实际 stage 为 `readonly`；给该用户单独 `app = NULL` 的 grant 后，**新建的**应用不在其覆盖范围内。
23. **Skill 加载与提权防护：** 创建者 A 建 Skill（含 A 有权、接收者 B 无权的能力）→ 分发给 B → B 加载后**无法**调用该能力（`not_found`）；B 能用的是三者交集。
24. **助理工作台三栏与任务详情：** 首次进入显示工作台（三形态判定第 3 条）→ 发起任务 → 中栏内联任务卡、右栏全局文件列表 → 打开任务详情，五段齐全，**时间线是业务动作而非工具调用**；网络折叠区展示该任务访问过的主机与流量。
25. **视觉回归门禁**（第 20.7.4 节）：第一期（ADR-262、ADR-450）为 10 个关键页 × 1440/375 × 浅/暗约 40 张，测试纳入 mock 项目，基线图不进 git（由 `ZEOKEEL_VISUAL_SNAPSHOT_DIR` 外部提供；无基线时显式 skip）；全量目标如下——`toHaveScreenshot` 基线覆盖 30 页 × 5 断点 × 2 主题（300 张），提供基线时 CI 中任一图超 `maxDiffPixels` 即失败；`axe` 违规即构建失败而非警告。

> **17.3 的编号说明**：原文第 20 章曾引用「e2e 路径 25–32」，但本节到 15 为止。现已补 16–25 共 10 条，覆盖沙箱、出网、计费、状态机、多 Agent、授权、Skill、界面、视觉回归。第 20 章如再引用，按本节实际编号。
>
> **沙箱 e2e 的运行环境**：e2e 16–24 需要 Linux runner 且 `zeokeel runtime doctor` 通过（user namespace、cgroup v2、loop 设备、以及第 16.7 节要求的 capability）。CI 在具备条件的 Linux runner 上运行真实沙箱集成（`test-sandbox-root` / 发布镜像 smoke）；在 `zeokeel runtime doctor` 失败的 runner 上这些用例以显式 `test.skip` 并打印原因，**不得静默通过**；单 compose 的部署验收按 `docs/user/sandbox-acceptance.md` 执行。e2e 25（视觉回归）在普通 runner 运行。macOS 开发机（无 userns）只能跑其余用例。
>
> **容器内沙箱集成（ADR-461）**：`test-sandbox-root` 在虚机上直接以 root 运行，测不到 compose 的 capability、只读根、cgroup namespace 与 umask。新增 CMake target `test-sandbox-container`（脚本 `test/sandbox-container.sh`）：用本地构建的本体镜像、与 `deploy/compose/docker-compose.yaml` 中 `zeokeel` 服务完全相同的安全选项（脚本从 compose 文件读取，不手抄）启动容器，执行镜像入口的 cgroup 委派与 `sandbox-mount`，再在容器内以真实 `sandbox.img` 运行 `internal/sandbox` 全部真实集成用例；关键用例被跳过即失败。发布流水线在 smoke 之前运行它，本地发布前验收也必须运行。

## 17.4 CI 流水线

**统一构建入口（ADR-449）**：本地与 CI 的前后端编译、品牌生成、测试与发布包都经 `CMakeLists.txt`（`cmake -S . -B build` + `cmake --build build`）驱动；Go 测试在 CMake 配置阶段按包测试规模分成 `ZEOKEEL_TEST_SHARDS`（默认 4）片；`ZEOKEEL_TEST_SPLIT` 列出的大包（默认 `internal/platform` 6 份、`cmd/zeokeel` 4 份、`cmd/zeokeel/internal/adapt` 3 份、`internal/schema/exec` 2 份）由 `test/gosplit/gosplit.sh` 按顶层用例拆成多个 `go test` 进程，每份作为独立单元先参与轮转，避免单包成为长尾（ADR-463）；`cmake --build build -j --target test` 会并行跑 Go 分片、前端 vitest 与扩展测试；CI 全量时把测试包分成 8 个 Go 分片矩阵（排除 `test/e2e`），`test/e2e` 用 4 个内部 shard 独立 job 并发；本地机器核数多时可加大分片，如 `cmake -S . -B build -DZEOKEEL_TEST_SHARDS=24 -DZEOKEEL_E2E_SHARDS=12 -DZEOKEEL_GO_TEST_EXCLUDE_E2E=ON` 后 `cmake --build build -j --target test test-e2e`；Playwright mock 用 4 个 `--shard` 矩阵 job、real 单独 job，mock/real 复用 `build` job 上传的二进制与前端产物。前端与后端编译在 `zeokeel` 目标中并行（`go-compile` 与 `web-build` 并行，最终链接等待 web 产物），风格检查、类型检查、扩展测试/打包在 `check-web` 中并行，Go 的 lint/speccheck/staticcheck 在 `check-go` 中并行。沙箱基础镜像（SquashFS + zstd 单层只读镜像，ADR-558）由 `cmake --build build --target sandbox-image` 构建（调用 `deploy/rootfs/build-rootfs.sh --format img`，需 root/网络/`squashfs-tools`），测试/调试用 rootfs 目录打包由 `sandbox-rootfs-tar` 构建；`image` 目标依赖 `sandbox-image`。

**工作流按功能拆分（ADR-514）**：`.github/workflows/ci.yml` 只负责触发与编排，作业按功能放在可复用工作流中：`check.yml`（Go、前端静态检查）、`security.yml`、`test-go.yml`（单元、核心集成、完整分片、E2E、沙箱真实集成）、`test-web.yml`、`build.yml`、`e2e.yml`（Playwright，等待构建）、`fuzz.yml`（DSL 模糊测试与夜间全量模糊测试）、`nightly.yml`（混沌、性能、AI 助手评测）；各作业的触发判断沿用调用方事件，完整测试由输入 `full` 指定。仓库级安全另有独立工作流（不进入 `ci.yml`，ADR-559）：`dependency-review.yml`（PR 新增/变更依赖审查）与 `codeql.yml`（CodeQL：Go、JavaScript/TypeScript、GitHub Actions 工作流）。推送与 PR 只改动文档（`**.md`、`docs/**`）或官网（`website/**`）时不触发 CI；官网由 Cloudflare Pages 自行构建（`website/README.md`）。

**分层回归（ADR-452）**：每次 push/PR 的目标是 5 分钟内给出反馈，只跑能快速发现回归的检查（静态检查、安全扫描、`go test -short`、核心 PG 集成白名单 `test-core`、前端逻辑单测 `test-web-pr`、单架构二进制构建、沙箱真实集成）；完整 Go 集成/契约/一致性/`test/e2e`、完整前端 vitest（页面/样式/性能）、Playwright 浏览器端到端、amd64 本体镜像（含 sandbox.img）在夜间（schedule）或手动（workflow_dispatch）全量运行。完整套件不删除、降级为夜间门禁；发布（`release.yml` + `ci.yml` 的 `full: true`）运行完整检查，构建可复现的 `sandbox.img` 与本体镜像、推送 GHCR，并生成/发布唯一 `docker-compose.yaml`（ADR-454）；不再构建/保存 postgres、caddy 镜像或离线综合包。

**耗时测试的抽样与全量（ADR-522）**：`cmd/zeokeel` 中按种子穷举的 DSL 测试有抽样与全量两档，由环境变量 `ZK_TEST_FULL=1` 选择全量；CI 只在夜间（schedule）与手动（workflow_dispatch）触发的完整 Go 分片中设置它，发布前的完整检查与本机 `test` 运行抽样版本。抽样版本仍覆盖全部种子类别，只减少规模：`TestRenameEverything` 只对正向用例库改名（全量另含全部官方模板）；`TestIncrementalMatchesFull` 每个种子 5 组修改（全量 30 组）；`TestDSLMutationRehearse` 每个模板 2 组变异（全量 6 组）；`TestLargeAppProdEditBudget` 在 `-race` 下只做 1 次（全量 3 次；`-race` 下本来就不检查用时预算）。`ZK_DSL_INC_N`、`ZK_DSL_FUZZ_DB_N` 显式设置时优先。

**执行计划检查（ADR-526）**：`test/plancheck` 是 Go 集成测试，随 `./...` 在每次 CI 中运行。它在新建的平台库与一个应用的系统表上，把 `internal/` 下全部 `.sql` 文件里的具名语句（`-- name:`）逐条执行 `EXPLAIN (GENERIC_PLAN, VERBOSE)`，并在会话中设 `enable_seqscan = off`：这时计划里仍有顺序扫描，说明没有可用的索引。随运营时间增长的表上出现顺序扫描，或出现没有索引条件、只靠过滤把整个普通索引扫一遍（上层没有 `LIMIT`）的索引扫描，就失败；扫完整个部分索引不算，它只含满足谓词的行。行数与运营时间无关的表（配置、字典、组织目录，以及每名员工至多几行的表）登记在测试的 `smallTables` 中，按设计扫描大表的语句登记在 `allowed` 中，两者都要写明原因。含 `{{…}}` 动态片段、多语句和非 DML 的语句跳过；检查的语句少于 300 条时测试失败，防止解析规则失效后检查静默变空。新增的 `.sql` 具名语句自动纳入检查；写在 Go 代码里的 SQL 不在检查范围内，涉及大表时应移入 `.sql` 文件。

| 阶段 | 内容 | 失败时 |
|---|---|---|
| 检查 | gofmt、go vet、Biome、TypeScript 类型检查、`tools/archcheck`（依赖方向与第 3.3 节注入边表）、路由白名单检查（第 10.12 节）、版本表与锁文件一致性（第 2 章）；staticcheck 在夜间/手动全量运行 | 阻止合并 |
| 安全 | govulncheck、pnpm audit、许可证检查；Dependency Review（PR 高危漏洞与许可证）；CodeQL（Go / JS/TS / Actions，结果进 Security 页）；Secret scanning 与 push protection；Dependabot alerts / security updates | 阻止合并（高危）；密钥推送被拦截；CodeQL 告警按代码扫描合并保护策略处理 |
| 测试（每次推送） | Go 单元 `test-short`、核心 PG 集成 `test-core`（迁移/RLS/写入/工作流/契约/初始化升级）、前端逻辑单测 `test-web-pr` | 阻止合并 |
| 测试（夜间/手动/发布前） | 完整 Go 集成、契约、一致性、`test/e2e`、完整前端 vitest（页面/样式/性能断言） | 生成报告，回退时提缺陷；发布前阻止发布 |
| 端到端（夜间/手动/发布前） | Playwright（Chromium，mock + real） | 生成报告，回退时提缺陷；发布前阻止发布 |
| 沙箱端到端 | 独立沙箱 job：Linux + userns/cgroup v2 + loop，先跑 `zeokeel runtime doctor`，再跑 e2e 16–24 | 在具备条件的 CI 上阻止合并；不可用时显式标为「未执行」，不得算通过 |
| 构建（每次推送） | 单架构二进制（内嵌前端）；amd64 本体镜像（含 `sandbox.img`）与发布用 compose 仅在夜间/手动与发布时构建/推送；postgres/caddy 使用官方镜像 | 阻止合并 / 阻止发布 |
| DSL 模糊测试（改动了 DSL 引擎时） | `fuzz-dsl` job：推送与 PR 比较本次改动，发布前（`release.yml` 复用本流水线）与手动触发比较上一个标签，改动落在 `test/fuzz/dsl-changed.sh` 的范围内时运行 `test/fuzz/dsl.sh 1 2m`（DSL 原生 fuzz 目标与语义变异 / 增量差分测试各 1 轮，ADR-513、ADR-518）；未改动时跳过 | 阻止合并 / 阻止发布 |
| 夜间（每天 02:00 定时） | 完整 Go 测试、Playwright、amd64 产物、性能、混沌、全部模糊目标的全量模糊测试（每个目标 10 分钟，约 1 小时；只在定时任务中运行，手动触发与发布前不跑）、AI 助手评测集（离线检查始终运行；配置 `ZEOKEEL_EVAL_URL` + `ZEOKEEL_EVAL_PASSWORD` 时经 `test/assistant-eval/run.sh` 跑在线评测） | 生成报告，回退时提缺陷 |

## 17.5 发布

- 版本号：`vMAJOR.MINOR.PATCH`；`main` 分支打标签发布。
- Release **只发布一个 `docker-compose.yaml`**（ADR-454）；镜像从仓库拉取：`ghcr.io/zeokeel/zeokeel:v1.0.1`（linux/amd64，公开，含内置 `/app/sandbox.img`）、`postgres:19.0`、`caddy:2.11.9-alpine`（官方镜像）。不再发布离线综合包、二进制包、镜像 tar、systemd/Helm 交付物、`SHA256SUMS` 或 SBOM 附件；版本号、镜像 tag 与 compose 中的固定版本一致；变更日志/升级说明写入 Release 正文（本文件 `docs/releases/<tag>.md`）。
- 可复现构建：`-trimpath`、固定 `SOURCE_DATE_EPOCH`、`-buildvcs=false`（镜像构建上下文不含 `.git`，版本与提交由 `-ldflags -X` 注入，ADR-460）。
- 不使用 PGO（`cmd/zeokeel` 下没有 `default.pgo`）：本机读写混合基准中 PGO 构建的进程 CPU 与普通构建在测量误差内（ADR-540）；目标硬件上重测有收益时再引入。
- 内嵌前端完整（ADR-045、ADR-449）：`cmake --build build --target web-build` 一起构建桌面端与移动端（`dist/m`）并检查两端的 `index.html`；`zeokeel`、`dist` 等目标等待 web 产物（桌面端已构建而移动端缺失，或反之，即失败）；镜像（`deploy/Dockerfile`）构建两端并做同样的检查；`go test ./internal/web` 的 `TestEmbeddedBuildComplete` 对内嵌产物做同样的检查。

## 17.6 完成标准（每个功能）

一个功能只有同时满足以下条件才算完成：

1. 是一个能力（第 1 章允许的例外：纯前端偏好、CLI 运维命令、管道内部行为）；除第 10.12 节豁免外，同时在界面和 MCP 可用（MCP 按第 10.9.5 节的里程碑接入）；
2. 有授权测试和契约测试；
3. 写操作有审计；
4. 有中文用户文档（`docs/user/`）；
5. 在第 18 章对应里程碑的验收用例中通过。

## 17.6.1 事务内不取第二个连接、不做外部 I/O（第六轮 r6sched，ADR-320）

- 持有平台事务（尤其持有行锁）时，不得再从连接池取第二个连接（例如另开事务写审计、调用经 registry 的能力），也不得做网络、沙箱、文件导入等外部 I/O：连接池满载时会自锁，外部调用慢时长时间持锁。需要的副作用在提交（或回滚）之后做；必须原子的部分用事务外先做、再用短事务记录结果（配合幂等键）。
- 回归测试用 `smallPoolDeps(t, 1)`（连接池只有 1 条连接）复现嵌套取连接；新增的平台写路径如涉及能力调用，应补一条单连接池用例。

## 17.6.2 运行时健壮性基线与源码守卫（ADR-474）

`go run ./tools/archcheck` 在依赖方向检查之外，按 AST 扫描 `internal/` 与 `cmd/` 的非测试 `.go` 文件（跳过 `testdata`），任一违规即失败（`tools/archcheck/guards.go`，样例测试 `guards_test.go`）：

| 规则 | 要求 |
|---|---|
| 出站 HTTP | 禁止 `http.DefaultClient` 与 `http.Get` / `Post` / `PostForm` / `Head`；自建 `http.Client` 字面量必须设 `Timeout`，白名单见第 16.6 节 |
| HTTP 服务 | 每个 `http.Server` 字面量必须设 `ReadHeaderTimeout` 与 `IdleTimeout`（取值见第 15.9 节） |
| 包级缓存 | 包级 `map` / `sync.Map` 变量（声明类型、map 字面量、`make(map…)` 或取地址）必须在自己的文档注释或行尾注释（不分组时也可写在 `var` 上方）中写 `bounded:` 说明淘汰方式：只读常量表写 "只读常量表，初始化后不再写入"；进程内缓存必须有上限（如 `internal/platform` 的 LRU）或在生命周期结束时删除，失败结果不缓存 |
| 后台 goroutine | `run.Go` 的 `onErr` 不得为 `nil`；没有更合适的处理时用 `run.LogError`（错误与 panic 写 error 日志，ctx 取消 / 超时不记录） |

其他基线（无法静态检查，由评审与测试保证）：业务状态行与后台任务成对出现时，处理器只对确定性失败返回 `queue.Permanent`，并由维护任务对账孤儿行（第 11.1.2、11.6 节）；批量处理（如调度器）的单项失败用保存点隔离，不让整轮回滚；流式写出每次写前设写截止时间。

## 17.7 Agent 平台专项测试与性能口径（第 20 章）

- **单元/集成**：任务状态机的合法/非法迁移（非法 → `conflict`）；检查点恢复幂等（有副作用无结果不重做）；计费预扣并发与结算钳制、日限额与 80% 告警；授权四轮过滤（含 Skill 三者求交）、`ChannelAgent` 的 `allowedCaps` 与 `not_found`；会话删除保护（有非终态任务返回 `conflict`）；通知去重。
- **安全**：第 16.7 节容器逃逸负向用例；`zeokeel runtime doctor` 的缺项失败与通过两条路径；出网重定向与计数（含绕过 `HTTP_PROXY` 的原始 TCP）。
- **性能口径**（阈值在 D1 压测后填入本节的基线记录，先固定度量项）：沙箱创建延迟 P50/P95、首次 exec 延迟、代理转发额外延迟、单实例可承载的活跃会话数、SSE 断线重连补齐时延、出网聚合落库延迟（不超过 flush 周期）。
- **计数规则**：沙箱相关用例只在 `zeokeel runtime doctor` 通过的 runner 上计入通过；不可用时记为「未执行」，不能算通过。
