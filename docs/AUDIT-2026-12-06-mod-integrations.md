# AUDIT 2026-12-06 — 模块 F：连接器 / 插件装配 / experimental / PTC / SDK

审计员：`aud-integrations`（会话 `f3275310-e46a-4ef0-b516-050776c46e54`，共享任务 `task-6`）
审计对象：`packages/connector/**`、`packages/bundle/**`、`packages/boot/**`、`packages/preset/**`、
`packages/extensions/**`、`packages/sdk/**`、`packages/ptc-runtime/**`、`packages/typert/**`、
`packages/telemetry/**`、`packages/identity/**`、`packages/account/**`、`packages/experimental/**`、
`packages/browser-use/**`、`packages/computer-use/**`、`packages/acp/**`、`packages/feedback/**`
基线：`git HEAD 21bd724`（工作区另有 10 个未提交修改，见「局限」）
方法：`go run ./tools/dshinv -check`、真实 `go build -tags purego` + 三个 stdio 应用的实跑、仓库外一次性探针
（`$TMPDIR` 在仓库外，不落产品源码）、逐包 `go test`、`tools/privacy/egress-check.sh`（netns 隔离实测）。

---

## 结论摘要

**ZeoKeel 的插件装配地基是真实且自洽的（217 行组合全部可解析、DSH 行名逐条一致、编译期不可增删承诺成立），
但三个「非 Web」应用外壳里有两个——ACP 与 SDK——在真实启动路径上必然失败，因为只有 Web 之外的应用从未安装
stdin；同时 `experimental/**` 里有 **16 个包**（合计 16,956 行非测试代码）标着 `status: done` 却不存在于任何随附
bundle，其中 `environment*`/`browser-use-*`/`webhook*`/`hooks*`/`computer-use-cua-driver-*` 连 DSH 声明的可选
bundle 都没有，属「有实现、无装配」的死代码。**

| 严重度 | 数量 | 编号 |
| --- | --- | --- |
| P0 | 2 | F-01（ACP 应用无法启动）、F-02（SDK 应用无法启动） |
| P1 | 6 | F-03 … F-08 |
| P2 | 7 | F-09 … F-15 |

三条被本次审计**证伪**的项目自述（详见各条）：
1. 「`acp`/`sdk` 已补齐」（`docs/HANDOFF.md:270`、`:273`）——两者在当前 HEAD 都无法启动（F-01/F-02）。
2. 「所有新行已在 `apps/cli/plugins.go` 接线」（`docs/HANDOFF.md:107`）——接线 ≠ 可达：`registry` 里 332 个行名，
   只有 275 个被某个随附 bundle 插入；扣掉 26 条可解释项（内置插件 / 子路径入口 / alias / 二选一后端 / OnDemand /
   opt-in），仍有 **31 个包注册了 Loader 行但没有任何随附 bundle 会插入**（F-07 + 附录 A、B）。
3. `docs/PARITY.md` 把 `@deepseek-ai/dsh-browser-use` 等标为「已移植」（`docs/PARITY.md:69` 等），
   但它们既无 npm 对照源也没有任何 bundle 会挂载它们（F-05）。

---

## 一、连接器状态判定表（全量 9 个）

「被装配」指：`apps/cli/plugins.go` 里是否有空白 import（编译期可用），**以及**是否存在任何随附 bundle 的
`cordis.patch.yml` 会插入该行（运行期可达）。后者由一次性探针穷举 `frontend/dist/bundles/@deepseek-ai/*/cordis.patch.yml`
的 `insert`/`replace` 行得出（26 个随附 bundle）。

| 连接器 | 判定 | 实现规模 | 被装配（编译期 / 运行期） | 依据文件:行号 | 缺什么 |
| --- | --- | --- | --- | --- | --- |
| `cli-account` | **可用**（真正实现了 CLI 账号运行时） | 1507 行，非测试 | ✅ / ✅ **在 base 层常挂** | 实现 `packages/connector/cli-account/index.go`、`runtime.go`、`executor.go`；行 `packages/bundle/base/rows.go:61`；随附 patch `frontend/dist/bundles/@deepseek-ai/dsh-base/cordis.patch.yml:244-245` | — |
| `upstream-skills` | **可用** | 736 行 | ✅ / ✅ **在 base 层常挂** | `packages/connector/upstream-skills/archive.go:198`（真实下载 + 多源回退）；行 `packages/bundle/base/rows.go:79`；patch `:330-331` | — |
| `dingtalk` | **可用但未接线**（默认不装，属设计：Connector bundle） | 1748 行 + 内嵌 skills | ✅ / ❌ | 实现 `index.go:97` `Activate`、`release.go:407-464`（SHA-256 校验、Content-Length 双校验、原子 staging rename）；未被任何随附 bundle 引用 | **DSH 的 `dsh-dingtalk` bundle 包及其 `cordis.patch.yml` 未随包发布**；见 F-08 |
| `feishu` | **可用但未接线**（同上） | 1323 行 + skills | ✅ / ❌ | 实现 `index.go:70` `Apply`、`cli.go:1-9`（**D7：不下载**，只找 PATH/binDir）；未被随附 bundle 引用 | 同上；另 F-09 |
| `wecom` | **可用但未接线** | 823 行 + skills | ✅ / ❌ | `index.go:72` `Apply`；上游技能真实下载 `skills.go:22-30`（`WecomTeam/wecom-cli` @ `4c74ff28`） | 同上 |
| `tencent-meeting` | **可用但未接线** | 897 行 + skills | ✅ / ❌ | `index.go:73` `Apply`；`skills.go:23-31`（`TencentCloud/tencentmeeting-cli` @ `e631b355`） | 同上 |
| `notion` | **可用但未接线** | 169 行（薄壳：把托管 MCP 交给 mcpManager） | ✅ / ❌ | `index.go` 全文；`Config` 默认 `https://mcp.notion.com/mcp` | 同上 |
| `linear` | **可用但未接线** | 169 行（同上） | ✅ / ❌ | `index.go:85` `manager.Register(...)`；`oauth.credentialKey = "mcp-client/linear"` | 同上 |
| `tencent-docs` | **可用但未接线** | 169 行（同上） | ✅ / ❌ | `index.go`；默认 `https://docs.qq.com/openapi/mcp` | 同上 |

**对判定表的三条实跑证据**：把每个连接器的行按 profile composer 的方式手工插进 `base + web-app` 组合后，
7 个 connector 行（dingtalk/feishu/wecom/tencent-meeting/notion/linear/tencent-docs）在真实 `appboot.Boot`
下全部 `ACTIVE`，无 boot error、无 warn —— 即「实现本身没问题，缺的只是把一个 bundle 层加进 profile」。

**「不做」项：无。** 9 个连接器全部有真实实现，没有一个是 `return nil` 空壳；`PARITY.md` 状态均为
`status: done` 且内容与代码相符（逐文件映射、偏差逐条列出、测试覆盖说明）。这一点与任务假设（"很多可能是空壳"）
相反，应当在总报告中更正。

---

## 二、experimental 包状态判定表（全量 79 个目录 + 1 交叉登记 = 80 行）

分类口径：
**A** = 已定决策不做（`status: skip` 且有理由）；**B** = 声称完成但未接线/半成品；**C** = 真实可用且可达。

「可达」判定基于同一探针（26 个随附 bundle 的行）∪ `base`/`web-app` 常挂行。`experimental/` 下共 79 个目录
（含 bundle 空壳包），逐行如下。

| # | 包名 | 判定 | 依据 / 说明 |
| --- | --- | --- | --- |
| 1 | `api-speech-to-text` | C | 208 行；`voice-input-bundle` patch 插入 `@deepseek-ai/dsh-experimental-api-speech-to-text` |
| 2 | `auto-review` | C | 1242 行；`dsh-experimental-auto-review` bundle 的 patch 内是它自己的行 |
| 3 | `badge-skill-bundle` | C | 41 行 bundle 壳；随附 patch 只插 `@deepseek-ai/dsh-skill-badge` |
| 4 | `browser-use-chrome-devtools-mcp` | **B** | 120 行真实现 + runtime 依赖，但**无任何 bundle 插入**（探针列 DEAD）；F-05 |
| 5 | `browser-use-playwright-mcp` | **B** | 146 行真实现，**无任何 bundle 插入**；F-05 |
| 6 | `browser-use-runtime` | C（库） | 1136 行，非插件（无 Loader 行），被 #4/#5/#7 引用；本身不需接线 |
| 7 | `browser-use-stagehand-native` | **B** | 2879 行真实现（含 `internal/browsermcp` 替换），**无任何 bundle 插入**；F-05 |
| 8 | `claude-code-mods` | A | `status: skip`，理由 HANDOFF §7 D4 |
| 9 | `client-ui-claude-code-mods` | A | `status: skip`，同上 |
| 10 | `client-ui-connectors` | C | 1937 行；`dsh-client-ui-connectors` 是 20 个 OPTIONAL_BUNDLES 之一 |
| 11 | `client-ui-cot-translation` | C | 420 行；`cot-translation-bundle` 插入 |
| 12 | `client-ui-forge` | C | 10752 行；`forge-bundle` 插入 |
| 13 | `client-ui-office-frame-forwarding` | C | 2458 行；`office-frame-forwarding-bundle` 插入 |
| 14 | `client-ui-read-aloud` | C | 17 行（浏览器半边）；`read-aloud-bundle` 插入 |
| 15 | `client-ui-sidechat` | A | `status: skip`（D4） |
| 16 | `client-ui-stats` | C | 18 行；`inspector-profile` bundle 插入 |
| 17 | `client-ui-voice-input` | C | 44 行；`voice-input-bundle` 插入 |
| 18 | `computer-use-cua-driver-mcp` | **B** | 228 行，**无任何 bundle 插入**；F-06 |
| 19 | `computer-use-cua-driver-native` | **B** | 2147 行，**无任何 bundle 插入**；F-06 |
| 20 | `cot-translation-bundle` | C | 30 行 bundle 壳 |
| 21 | `cua` | C | 7952 行；`cua-bundle` 与 `cua-mcp` 两个 bundle 都插入 |
| 22 | `cua-bundle` | C | 45 行；随附 patch 插 `dsh-computer-use`/`cua-macos`/`cua-windows`/`cua` |
| 23 | `cua-macos` | C | 1809 行；`cua-bundle` patch 按 `process.platform === 'darwin'` 启用 |
| 24 | `cua-mcp` | C | 2537 行；**本次实跑通过**（见 F-01 对照），独立 profile 可服务 MCP stdio |
| 25 | `cua-windows` | C | 2230 行；同上按 `win32` 启用 |
| 26 | `deepseek-chat-import` | C | 3073 行；20 个 OPTIONAL_BUNDLES 之一 |
| 27 | `environment` | **B** | 4506 行，DSH 服务全部移植，**无任何 bundle 插入**；F-07 |
| 28 | `environment-local` | **B** | 259 行，同上；F-07 |
| 29 | `environment-ssh` | **B** | 1451 行，同上；F-07 |
| 30 | `environment-ssh-config` | **B** | 957 行，同上；F-07 |
| 31 | `forge` | C | 3062 行；`forge-bundle` 插入 |
| 32 | `forge-bundle` | C | 47 行 bundle 壳 |
| 33 | `forge-github` | C | 7899 行；`forge-bundle` 插入 |
| 34 | `forge-gitlab` | C | 8947 行；`forge-bundle` 插入 |
| 35 | `forge-session` | C | 2533 行；`forge-bundle` 插入 |
| 36 | `frame-forwarding` | C | 2256 行；`office-frame-forwarding-bundle` 插入 |
| 37 | `hook-protocol` | C（库） | 943 行，非插件，被 #38/#39 引用 |
| 38 | `hooks-claude-code` | **B** | 1016 行，**无任何 bundle 插入**；F-07 |
| 39 | `hooks-codex` | **B** | 863 行，**无任何 bundle 插入**；F-07 |
| 40 | `im` | A | `status: skip`（D4 第二次修订：IM/Satori 家族明确不做） |
| 41 | `im-bundle` | A | `status: skip` |
| 42 | `im-session-commands` | A | `status: skip` |
| 43 | `inspector` | C | 17571 行；`inspector-profile` bundle 插入 |
| 44 | `inspector-profile` | C | 71 行 bundle 壳 |
| 45 | `liveshare` | C | 14466 行；`dsh-experimental-liveshare` bundle 插入（opt-in） |
| 46 | `liveshare-protocol` | C（库） | 1637 行，被 #45 引用 |
| 47 | `llm-mock` | **B** | 128 行，**无任何 bundle 插入**（测试用 provider，见 F-12） |
| 48 | `office-frame-forwarding-bundle` | C | 37 行 bundle 壳 |
| 49 | `plugin-market-bundle` | C | 69 行 bundle 壳 |
| 50 | `ralph-bundle` | C | 81 行 bundle 壳（插 `workflow-ptc` + `tool-ralph`） |
| 51 | `read-aloud` | C | 2251 行；`read-aloud-bundle` 插入 |
| 52 | `read-aloud-bundle` | C | 35 行 bundle 壳 |
| 53 | `sandbox-policy-git` | **B** | 656 行，**无任何 bundle 插入**；F-07 |
| 54 | `session-inspector` | C | 18 行；`inspector-profile` bundle 插入 |
| 55 | `session-search` | C | 83 行；`dsh-experimental-session-search` bundle 插入 |
| 56 | `session-title-all-prompts-llm` | C | 294 行；`session-titles-bundle` 插入 |
| 57 | `session-titles-bundle` | C | 88 行 bundle 壳 |
| 58 | `skill-badge` | C | 139 行；`badge-skill-bundle` 插入 |
| 59 | `speech-to-text` | C | 931 行；`voice-input-bundle` 插入 |
| 60 | `speech-to-text-deepseek` | C | 667 行；`voice-input-bundle` 插入 |
| 61 | `speech-to-text-sensevoice` | C（宿主可用，原生推理不可用） | 1918 行；`voice-input-bundle` 插入。`runtime.go:87` `workerCommand` 恒为 `nil` → 恒报 `errNativeRuntimeUnavailable`（D40 已声明，见 F-13） |
| 62 | `subagent-oar` | A | `status: skip`（D4） |
| 63 | `terminal-bundle` | C | 61 行 bundle 壳 |
| 64 | `terminal-panel` | C | 1230 行；`terminal-bundle` 插入 |
| 65 | `text-to-speech` | C | 761 行；`read-aloud-bundle` 插入 |
| 66 | `text-to-speech-deepseek` | C | 769 行；`read-aloud-bundle` 插入 |
| 67 | `timeline` | C | 8127 行；`dsh-timeline` 是 OPTIONAL_BUNDLES 之一 |
| 68 | `tool-ralph` | C | 829 行；`ralph-bundle` 插入 |
| 69 | `tool-session-query` | C | 1786 行；`session-search` bundle 插入 |
| 70 | `@deepseek-ai/dsh-tool-session-list`（`packages/session-query/tool-session-list`） | **B** | 注册了但**无 bundle 插入**；与 `tool-session-query` 职责重叠，需 docs 澄清；附录 B-11 |
| 71 | `tool-subagent-oar` | A | `status: skip`（D4） |
| 72 | `tool-terminal` | C | 973 行；`terminal-bundle` 插入 |
| 73 | `tool-worktree` | C | 232 行；`worktree`/`forge-bundle` 插入 |
| 74 | `translator` | C | 2052 行；`cot-translation-bundle` 插入 |
| 75 | `voice-input-bundle` | C | 48 行 bundle 壳 |
| 76 | `webhook` | **B** | 1038 行，**无任何 bundle 插入**；F-07 |
| 77 | `webhook-github` | **B** | 562 行，**无任何 bundle 插入**；F-07 |
| 78 | `worktree` | C | 2495 行；`worktree`/`forge-bundle` 插入 |
| 79 | `webworker-packer` | A | `status: skip`（D4） |
| 80 | `webworker-runtime` | A | `status: skip`（D4） |

**计数**（`ls packages/experimental/` = **79 个目录**；`PARITY.md` 首行 = **69 `done` / 10 `skip`**）：
表内 **80 行** = 79 个目录 + 1 个交叉登记包（`@deepseek-ai/dsh-tool-session-list` 属 `session-query/`，与
`experimental/tool-session-query` 同族故随表列出）。逐行判定：**A（不做）10 / B（`status: done` 但无任何随附 bundle
可达）16 行（对应 15 个目录 + 1 个交叉登记包）/ C（真实可用且可达）54**。
B 类的 16 行由探针逐个复核，完整清单见附录 A。
**B 类合计 16,956 行非测试 Go 代码**（逐包实测，降序）：`environment` 4506、`browser-use-stagehand-native` 2879、
`computer-use-cua-driver-native` 2147、`environment-ssh` 1451、`webhook` 1038、`hooks-claude-code` 1016、
`environment-ssh-config` 957、`hooks-codex` 863、`sandbox-policy-git` 656、`webhook-github` 562、
`environment-local` 259、`computer-use-cua-driver-mcp` 228、`browser-use-playwright-mcp` 146、`llm-mock` 128、
`browser-use-chrome-devtools-mcp` 120。

关键区分（重要，避免误判）：**browser-use / computer-use / environment / hooks / webhook 不是「可选 bundle 里的包」**。
20 个 OPTIONAL_BUNDLES 的 patch 已逐个核对，它们只插入 `cua`/`cua-macos`/`cua-windows`/`cua-mcp`/`computer-use`
（`dsh-cua-bundle`、`dsh-cua-mcp`），**不**插入 `browser-use-*`、`computer-use-cua-driver-*`、`environment*`、
`hooks-*`、`webhook*`。因此 `docs/HANDOFF.md:107`「所有新行已在 `apps/cli/plugins.go` 接线」对这些包只做到了
**编译期链接**，运行期永远不会有行被插入——见 F-07。

---

## 三、实质发现

### F-01（P0）ACP 应用在本构建里 100% 无法启动：`cmdline.Internals().Stdin` 在非测试进程里恒为 nil

- **严重度**：P0（整个 `acp` profile / ACP server 功能不可用；且以「startup failed」退出码 1 呈现，用户无法绕过）
- **位置**：
  - `packages/bundle/acp-app/index.go:48` — `cmdline.ExitOnStdinEnd(ctx, "acp-app.stdin")`
  - `packages/boot/cmdline/index.go:101` — `internals = Streams{Stdout: os.Stdout, Stderr: os.Stderr}`（**Stdin 未设**）
  - `packages/boot/cmdline/index.go:134-137` — `stdin := Internals().Stdin; if stdin == nil { return errors.New("stdio app: no stdin is available") }`
  - `apps/cli/main.go:392` — 启动器只 provide `CmdlineArgs`/`AppExit`/`AppReady`，**从不** `cmdline.SetInternals`
  - `packages/acp/acp/index.go:113` — 真正的 ACP 传输自己用 `os.Stdin`，与上述检查是两套东西
- **对照依据（DSH 源码，存在）**：`frontend/node_modules/@deepseek-ai/dsh-cmdline/src/index.ts:102-108`
  ```ts
  export const internals: { stdin: AppStdin; ... } = { stdin: process.stdin, stdout: process.stdout, stderr: process.stderr }
  ```
  DSH 的 `internals.stdin` **默认就是 `process.stdin`**（`:129` `const stdin = internals.stdin`，随后 `stdin.once('end', onEnd)`）。
  Go 移植把默认值丢掉了：`Streams.Stdin` 零值 nil，而只有测试和 `cua-mcp` 会 `SetInternals` 补上。
- **实际行为**（本机实跑，HEAD 21bd724）：
  ```
  $ echo '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1}}' | ./.tmp/zk --profile acp
  zeokeel [error] loader: @deepseek-ai/dsh-acp-app: plugin failed: stdio app: no stdin is available
  zeokeel: startup failed: 1 required plugin did not activate
  Failed plugins (1):
    acp-app-startup
      Package: @deepseek-ai/dsh-acp-app
      stdio app: no stdin is available
  Plugins waiting for services (1):
    acp (required)  acpAppStartup
  ```
  `/dev/null` 重定向同样失败（不是「stdin 已 EOF」的问题，是「根本没有 stdin 对象」）。
- **为什么现有测试没发现**：`packages/bundle/acp-app/startup_test.go:43` 与 `sdk-app/startup_test.go:55`
  都先调 `cmdline.SetInternals(...)` 注入假 stdin——即测试补的正是产品缺的那一步，属典型「测试替身掩盖产品缺陷」。
- **对照实证（对照组）**：同仓库的 `cua-mcp` 用同样机制但自己兜底（`packages/experimental/cua-mcp/stdio.go:206-211`
  在 `Internals().Stdin == nil` 时包装 `os.Stdin` 并 `SetInternals`）。本报告实测 `--profile cua-mcp` 正常应答 MCP
  `initialize`：
  ```
  {"result":{"protocolVersion":"2024-11-05",...,"serverInfo":{"name":"dsh_cua",...}},"jsonrpc":"2.0","id":1}
  ```
  这证明故障点精确在「谁负责安装 `internals.Stdin`」，而不是传输或协议层。
- **复现**：`go build -tags purego -o .tmp/zk ./cmd/zeokeel`，`ZEOKEEL_HOME=<空目录> .tmp/zk --profile acp`（任何 stdin 形态均失败）。
- **建议修法**（择一，推荐 1）：
  1. 让 `cmdline.Internals()` 在 `Streams.Stdin == nil` 时回落到一个包装 `os.Stdin` 的 `AppStdin`（等价 DSH 的
     `stdin: process.stdin` 默认值），并把 `Streams` 的零值语义定为「进程标准流」。这是最小、最贴近 DSH 的改法，
     且会自动修好 F-02。
  2. 在 `apps/cli/main.go:392` 的 `ProvideCmdline` 之前 `cmdline.SetInternals(cmdline.Streams{Stdin: <os.Stdin 包装>})`。
  3. 仅救 acp/sdk：照 `cua-mcp/stdio.go:206-211` 在 `acp-app`/`sdk-app` 里自己兜底（会产生三份重复代码，不建议）。
- **已声明/未声明**：**未声明偏差**。`docs/HANDOFF.md:270`「session-query/subagent/SDK/ACP/bundle/桌面壳全部补齐」
  与 `:273`（`acp/acp`、`bundle/acp-app` 列入已补齐清单）现已被实跑证伪。

### F-02（P0）SDK 应用同样无法启动（同一个根因，独立入口）

- **严重度**：P0
- **位置**：`packages/bundle/sdk-app/index.go:71`（`cmdline.ExitOnStdinEnd(ctx, "sdk-app.stdin")`），根因同 F-01
  （`packages/boot/cmdline/index.go:101`、`:135`）
- **对照依据**：同上 `dsh-cmdline/src/index.ts:107`；DSH 的 `sdk-jsonrpc-server` 行 `inject: [sdkAppStartup, loader]`
  （见 `frontend/dist/bundles/@deepseek-ai/dsh-sdk-app/cordis.patch.yml`），故 startup 一失败，`sdk-jsonrpc-server`
  也随之 pending。
- **实际行为**：
  ```
  $ (sleep 4; echo '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1}}') | ./.tmp/zk --profile sdk
  zeokeel [error] loader: @deepseek-ai/dsh-sdk-app: plugin failed: stdio app: no stdin is available
  zeokeel: startup failed: 1 required plugin did not activate
  Plugins waiting for services (2):
    sdk-jsonrpc-server (required)  sdkAppStartup
    schedule                       sdkSessionActivation
  ```
- **复现**：同上命令。
- **建议修法**：修 F-01 的方案 1 会一并修复。
- **已声明/未声明**：**未声明偏差**。`packages/sdk/server/PARITY.md`、`docs/HANDOFF.md:273` 均声称 SDK 已补齐。

> **旁注（不计入 F-01/F-02，但同源且值得一并处理）**：acp/sdk 启动失败时，`apps/cli` 的 stderr 会出现
> 3-6 次 `zeokeel [error] SettingsForms: runtime error: invalid memory address or nil pointer dereference`
> （`settings/settings/index.go:346-348` 的 recover 分支把空指针当成普通错误上报）。只因这两个 profile
> 未挂 `settings` 行、而 `apps/cli/main.go:346` 的 exporter 仍以该名字输出，属噪声干扰诊断。参见 F-10。

### F-03（P1）`environment*`（7173 行）、`browser-use-*`（3 个 provider，3145 行）、`webhook*`（1600 行）
被移植并被当作「done」，但没有任何随附 bundle 会挂载它们

- **严重度**：P1（大块功能对最终用户完全不可达；项目自述为「已移植」，属声明失真）
- **位置**：
  - 注册：`apps/cli/plugins.go:111-114`（`environment`、`environment-local`、`environment-ssh`、`environment-ssh-config`）、
    `:94-96`（`browser-use-*` 三个）、`:142-143`（`webhook`、`webhook-github`）、`:120-121`（`hooks-*`）、
    `:126`（`sandbox-policy-git`）、`:124`（`llm-mock`）
  - 无插入：对 26 个随附 `cordis.patch.yml` 穷举，上述 9 个行名**一次都没出现**
  - 服务侧还能看到「没人在等它」：`environment` 只注册服务名
    （`packages/experimental/environment/index.go:34` `ServiceName = "environments"`），全仓 grep
    （排除自身与测试）**没有任何 inject 消费者**；`browser-use` 同理（`packages/browser-use/browser-use/index.go:15`
    `ServiceName = "browserUse"`），唯一消费者是同样不可达的 `browser-use-stagehand-native`。
- **对照依据**：`packages/util/official-bundles/bundles.go:66-88`（20 个 OPTIONAL_BUNDLES）与
  `:103-112`（7 个 ConnectorBundles）**都不含**这些包；DSH 侧也不存在一个把它们装起来的标准 bundle。
  即 DSH 里它们本就是「装不上的散件」，但 DSH 的 PARITY 不会把它们列为「已移植的能力」。
- **实际行为**：`docs/PARITY.md` 把 `@deepseek-ai/dsh-browser-use` 列为「已移植 65 行」、`dsh-environment` 记为
  「已移植 2145 行」；`packages/experimental/webhook/PARITY.md:1` 为 `status: done`。用户在任何 profile 里都得不到
  这些能力，也没有任何 UI/文档路径能开启它们（`plugin-manager` 的 bundle 列表里没有对应项）。
- **复现**：一次性探针（本审计使用，仓库外）穷举随附 patch 行名 ↔ `registry.Names()`：
  `registered 332, used-by-bundles 275, unreachable 57`（完整清单见「附录 A」）。
- **建议修法**：二选一并落实文档：
  (a) 若确为「不做」，把这些包的 `PARITY.md` 改为 `status: skip` 并在 `PACKAGE-COVERAGE.md` 写明「有实现、无装配、
  用户不可达」，同时从 `docs/PARITY.md` 的「已移植」计数里剔除；
  (b) 若确为「要做」，补一个可选 bundle（DSH 没有就自己新增并声明为 Go-only bundle）把这些行装进去，
  尤其 `environment-ssh*`/`ssh*` 一族的注入链（`fs-ssh`/`sandbox-ssh`/`subprocess-ssh`/`tool-lsp` 等，见附录 A）。
- **已声明/未声明**：**未声明偏差**（与 `docs/HANDOFF.md:107`「所有新行已在 `apps/cli/plugins.go` 接线」冲突）。

### F-04（P1）7 个官方连接器包「有实现、无 bundle 包」：用户永远装不上

- **严重度**：P1（连接器是产品卖点；`docs/PRIVACY.md:125` 也写着「连接器默认不装」——但实际是「装不上」）
- **位置**：`packages/util/official-bundles/bundles.go:103-112` 声明了 7 个 ConnectorBundles；
  `packages/boot/app-boot/profile.go:389-412` 的 `resolveBundle` 只从 `frontend/dist/bundles/<name>`（内嵌）或
  `profiles/<p>/node_modules/<name>`（磁盘）解析 bundle 包；而 `frontend/dist/bundles/@deepseek-ai/` 下
  **不存在** `dsh-linear`/`dsh-notion`/`dsh-dingtalk`/`dsh-feishu`/`dsh-wecom`/`dsh-tencent-docs`/`dsh-tencent-meeting`
  任何一个目录（`ls | grep -E 'linear|notion|dingtalk|feishu|wecom|tencent'` 无输出），且本构建拒绝 npm 安装
  （`packages/boot/plugin-manager/unsupported.go:29` `UnsupportedText`，HANDOFF D6）。
- **对照依据**：DSH 侧连接器是**公开 npm 包**（`bundles.go:98-102` 注释：「public DSH release members published at
  the DSH version and installed separately」），装得上；ZeoKeel 关了安装通道又没有内嵌这些 bundle 的 patch，
  于是 `SetBundleEnabled` / `InstallBundle` 对该名字只会返回 `operation-error`。
- **实际行为**：`InstallBundle`（`unsupported.go:148`）对任何 spec 一律返回 `ApplicationFailed` + `UnsupportedText`；
  `SetBundleEnabled`（`bundles.go:422`）→ `selectBundle`（`bundles.go:447`）→ `ReadBundleManifest`（`bundle_access.go:122`）
  → `resolveBundle` 失败，报 `cannot resolve profile bundle "@deepseek-ai/dsh-linear" from the dsh installation or …`。
  即使手工往 `profiles/<p>/node_modules/@deepseek-ai/dsh-linear/` 放一个带 `dsh.bundle` 的 package.json，
  也会因内嵌 `dist/bundles` 里**没有该包的 locale/icon** 而在插件页显示为无元数据（见 `plugin-manager/bundles.go:303-307`
  的注释把这种情形当作「未选中」）。
- **复现**：随便一个 profile 下 `--patch` 加一行 `insert: [{id: linear, name: '@deepseek-ai/dsh-linear'}]`
  → 实测该行会 **ACTIVE**（连接器实现没问题），但这正说明「缺的只是 bundle 层」。反之走 UI 路径必定装不上。
- **建议修法**：把 7 个 connector 的 `cordis.patch.yml`（内容已在各 `PARITY.md` 记录）作为内嵌 bundle 加入
  `frontend` 收集清单（`tools/dshfrontend`），使之进入 `frontend/dist/bundles/@deepseek-ai/`；或在
  `docs/PRIVACY.md`/`README` 明写「本构建不提供官方连接器」，并把这 7 个包从「可用」降级。
- **已声明/未声明**：**声明不足**。`docs/PRIVACY.md:125`「连接器默认不装」暗示「可以装」，实际不可安装。

### F-05（P1）`browser-use-*` 三个 provider（MCP/Stagehand 桥）只有宿主半边，浏览器侧替换无任何装配点

- **严重度**：P1
- **位置**：`packages/experimental/browser-use-stagehand-native/index.go:1-8`（自述「Go 没有 JS 运行时，
  改用 `internal/browsermcp` 的进程内 driver」）、`packages/experimental/browser-use-runtime/mcp.go`、
  `apps/cli/plugins.go:94-96`
- **对照依据**：`browser-use` 服务的契约在 `packages/browser-use/browser-use/PARITY.md:5-14`，但
  它只在 `cordis.patch.yml` 中被插入时才存在；三个 provider 的 `Inject` 都含 `browseruse.ServiceName`
  （`browser-use-stagehand-native/index.go:55-57`）。没有任何随附 patch 提供 `@deepseek-ai/dsh-browser-use` 行，
  故 provider 即使被插入也会因缺服务而 pending。
- **实际行为**：三个 provider 注册了 Loader 行名但 0 引用；`browser-use` 服务本身 0 消费者。
  这是一条「两端都移植了、中间没有装配点」的完整死链。
- **复现**：附录 A 探针；或 grep `'@deepseek-ai/dsh-browser-use'` 在 `frontend/dist/bundles` 下 0 命中。
- **建议修法**：与 F-03 一并处置（补 bundle 或降级声明）。若补 bundle，需同时提供一个真实的
  浏览器驱动（`internal/browsermcp` 目前只做 CDP+MCP 服务端，见其 PARITY 自述）。
- **已声明/未声明**：**声明不足**。`docs/HANDOFF.md:96-107` 的清单只列了 20 个 `OPTIONAL_BUNDLES` 及其依赖
  （`browser-use-*`/`environment*` 不在其中，这点没错），但 D4 第二次修订（`docs/HANDOFF.md:715`）明确写
  「**browser-use\*（runtime + 两个 MCP provider + stagehand-native）、computer-use-cua-driver-\*、environment\*、
  hooks\*、webhook\*、llm-mock 全部移植**」——「移植」完成但**从未给出装配方式**，用户可见后果为零，
  而 `PACKAGE-COVERAGE.md` 与各包 PARITY 都没写「用户如何开启这些能力」。

### F-06（P1）`computer-use-cua-driver-mcp` / `-native` 同样无装配点，且与可达的 `cua` 家族职责重叠

- **严重度**：P1
- **位置**：`apps/cli/plugins.go:104-105`；`packages/experimental/computer-use-cua-driver-native`（2147 行）、
  `-mcp`（228 行）
- **实际行为**：两者都不在任何随附 bundle；可达的是 `dsh-cua-bundle`（插 `dsh-computer-use` + `cua-macos`/
  `cua-windows`/`cua`）与 `dsh-cua-mcp`。也就是说「driver」这一族是 DSH 里另一条路径，ZeoKeel 移植了却没接。
- **建议修法**：并入 F-03 的统一处置。若判定不做，从 `docs/PARITY.md` 的已移植计数与 `plugins.go` 中移除，
  避免「注册了却永远 pending」的噪声。
- **已声明/未声明**：**未声明偏差**。

### F-07（P1）`apps/cli/plugins.go` 的「接线」是编译期链接而非运行期可达；31 个包注册了永远用不上的行

- **严重度**：P1（这直接推翻了 HANDOFF 的收口声明）
- **位置**：`apps/cli/plugins.go:1-5`（文件头注释自称「every ported package that registers Loader rows is linked
  in here, so the registry knows its implementations when the web profile mounts」）与 `docs/HANDOFF.md:107`
  （「所有新行已在 `apps/cli/plugins.go` 接线」）
- **实际行为**：`plugins.go` 里的空白 import 只让 `init()` 跑 `registry.Register`，**使行名可解析**；
  一个行名要真正挂载，必须被某个 bundle 的 `cordis.patch.yml` 插入。本审计确认：332 个已注册行名中 **275 个**
  被某个随附 bundle 插入、**57 个**没有；57 个里 **26 条可解释**（内置 `cordis:*` 插件、子路径入口、平台 alias、
  二选一后端、OnDemand 包、opt-in 包——见附录 B），**剩余 31 个是真·不可达**（完整清单见附录 A 的 `B —` 标记项）。
  其中：`environment` 族 4 个、`browser-use` 族 4 个、`hooks` 2 个、`webhook` 2 个、`ssh`/`lsp` 族 8 个
  （`ssh`/`fs-ssh`/`sandbox-ssh`/`subprocess-ssh`/`lsp`/`lsp-stdio`/`tool-lsp`、`environment-ssh*` 已计）、
  7 个官方连接器、`sandbox-policy-git`、`llm-mock`、`tool-session-list`、`computer-use-cua-driver-*` 2 个。
- **复现**：附录 A 的探针（332 已注册 / 275 被 bundle 引用 / 57 未被引用）。
- **建议修法**：把 `plugins.go` 头注释改成「编译期可用 ≠ 运行期可达」，并引入一个 CI 门槛：对
  `registry.Names()` 与「所有随附 bundle 行名 ∪ 常挂 base 行名」求差，差集必须为 0 或出现在一个显式的
  `unreachable-plugins.txt` 期望清单里。这样 F-03/F-05/F-06 会在 CI 里立刻暴露。
- **已声明/未声明**：**声明失真**（P1）。

### F-08（P1）dingtalk 是唯一自行下载可执行文件的连接器，与 D7 的「不自动下载」口径不一致

- **严重度**：P1（安全面 + 隐私口径）
- **位置**：`packages/connector/dingtalk/release.go:407-464`（`download` → `fetchArchive`）、
  `packages/connector/dingtalk/index.go:69-78`（默认 `releaseUrls` =
  `https://github.com/DingTalk-Real-AI/dingtalk-workspace-cli/releases/download` 与 gitee 镜像）
- **对照依据**：`docs/HANDOFF.md:718`（D7）：「连接器外部 CLI（lark-cli、wecom-cli、tmeet）v1 只使用用户 PATH 与
  DSH 约定的 binDir 中已存在的 CLI，缺失时给出 DSH 原文的安装指引；**不自动下载**」。feishu 严格遵守了
  （`packages/connector/feishu/cli.go:1-8` 明写「ZeoKeel never downloads (HANDOFF §7 D7)」），
  但 dingtalk **自带下载器**，D7 的清单（lark-cli/wecom-cli/tmeet）恰好没列 dws。
- **实际行为**：启用 dingtalk 且未配 `binDir`/`skillsDir` 时，宿主会主动 GET GitHub/Gitee release 资产。
  下载侧防护是齐全的（`release.go:436` `Accept-Encoding: identity`、`:443` 校验 Content-Length == 钉死的字节数、
  `:454-456` 校验 SHA-256、`:355-377` staging 目录 + 原子 rename），所以不是代码缺陷，而是**与 D7 口径的偏差**
  和**一条 D7 未涵盖的真实出站路径**。
- **隐私文档核对**：`docs/PRIVACY.md:126` 有「`github.com`/`gitee.com`（release 下载）… 钉钉/企微/腾讯会议/飞书
  CLI 与技能资产 / 用户点安装 / 无 / 不安装即不联网」——**已声明**，但该行暗示 feishu/wecom/tmeet 也会下载，
  与 D7 实际做法（不下载）相反，属于「隐私文档比实现更宽」的声明偏差。
- **建议修法**：二选一并同步文档：把 dws 也改成「只查 PATH/binDir」（与 feishu 一致），或把 D7 修订为
  「钉钉例外、自带带校验的下载器」并在 `PRIVACY.md:126` 精确到只列 dingtalk + `codeload.github.com`
  （`packages/connector/upstream-skills/index.go:55` 的 `skillsUrls` 默认 `https://codeload.github.com`）。
- **已声明/未声明**：**矛盾声明**（D7 与实现、PRIVACY 与实现三方不一致）。

### F-09（P2）`upstream-skills` 的真实出站与 `PRIVACY.md` 的域名清单不完全对应

- **严重度**：P2
- **位置**：`packages/connector/upstream-skills/index.go:55`（默认 `skillsUrls: ["https://codeload.github.com"]`）、
  `packages/connector/wecom/skills.go:24`（`WecomTeam/wecom-cli`）、
  `packages/connector/tencent-meeting/skills.go:25`（`TencentCloud/tencentmeeting-cli`）
- **对照依据**：`docs/PRIVACY.md:126` 只写了 `github.com`/`gitee.com`（release 下载）、`codeload.github.com`（技能包）。
  `codeload.github.com` 有列，但**实际下载的内容是第三方厂商仓库的技能包**，不是「钉钉/企微/腾讯会议 CLI」本身。
- **实际行为**：`upstream-skills` 行**常挂在 base 层**（`packages/bundle/base/rows.go:79`、
  `dsh-base/cordis.patch.yml:330-331`），因此只要有 wecom/tencent-meeting 行插入，技能下载就会发生。
  当前因 F-04 这些连接器装不上，故默认不触发；一旦修好 F-04，这条会成为默认路径上的第三方外发。
- **复现**：`grep -n "downloadSkillSet\|DownloadSkillSet" packages/connector/*/skills.go`（wecom/tencent-meeting 均在
  provider 就绪前调用）。
- **建议修法**：在 `PRIVACY.md` 的 ② 表里把 `codeload.github.com` 的「携带数据」列改为「仓库名 + commit（在 URL
  路径里）」，并补上 `WecomTeam/wecom-cli`、`TencentCloud/tencentmeeting-cli`、`DingTalk-Real-AI/dingtalk-workspace-cli`
  三个具体来源。
- **已声明/未声明**：**声明不足**（域名对得上，数据流与第三方仓库归属未声明）。

### F-10（P2）acp/sdk 启动失败时出现 6 行 `SettingsForms: … nil pointer dereference`，污染诊断输出

- **严重度**：P2（不改变功能，但让 P0 的根因更难看清；`settings` 行在这两个 profile 里根本没挂）
- **位置**：`packages/settings/settings/index.go:343-349`（`go func(){ defer func(){ if r := recover() {
  s.ctx.Logger().Error(fmt.Sprint(r), nil) } }() ... }`）、`apps/cli/main.go:189-209`（`stderrExporter`
  以 `record.Name` 作前缀输出）
- **对照依据**：DSH 的 `queueMicrotask` 刷新器不存在这种「用 recover 把空指针转成 error 日志」的形态；
  Go 版把「owner fiber 已消失」这个可预期状态做成了**异常路径**，而 `s.ctx.Fiber()` 在 `:358` 已经判过 nil，
  真正的 nil 在后面 `s.Describe(...)` → `s.editor()`/`s.schema()` 里读 `entry.Fiber()`（`:387`、`:545`）。
- **实际行为**：`--profile acp` / `--profile sdk` 每次启动固定打印 3–6 行该错误；`--profile web` 不打印
  （web profile 有 `settings` 行，走正常路径）。
- **复现**：`ZEOKEEL_HOME=<空> ./.tmp/zk --profile acp 2>&1 | head`。
- **建议修法**：在 `invalidate` 的 goroutine 里先判 `s.ctx.Fiber() == nil || !Active` 再进 `Describe`（`:358-361`
  已有该守卫，但 `Describe` 里对 `row.Entry.Fiber()` 仍会解引用），或把该 recover 的日志级别降为 Debug 并
  用一次性标志去重。
- **已声明/未声明**：**未声明偏差**。

### F-11（P2）`ptc-runtime-node` 的 bootstrap 落盘权限为 0644 / 0755，内容可被同机其他用户改写

- **严重度**：P2
- **位置**：`packages/ptc-runtime/ptc-runtime-node/bootstrap.go:77`、`:80`、`:99-105`
  （`os.MkdirAll(dir, 0o755)`、`writeAtomically(path, processScript)` 内 `fsmode.Restrict(name, 0o644)`）
- **对照依据**：`docs/PRIVACY.md:140` 把 PTC 归为 ③（仅本地回环/子进程）；但落盘路径在
  `os.UserCacheDir()/zeokeel/ptc-runtime-node/<version>-<sha6>/`，**目录 0755、文件 0644**，任何本机用户可读，
  **且目录 0755 不允许他人写入**（这点没问题），但**同用户的其他进程**可覆写；复用前只做
  `bytes.Equal(current, processScript)` 校验（`:70-72`），故篡改会被发现并重写——**实际安全性成立**。
- **未提交修改核实（任务要求）**：工作区把 `os.Chmod(name, 0o644)` 换成了 `fsmode.Restrict(name, 0o644)`
  （`bootstrap.go:102-104`）。该改法在 POSIX 上与原来等价（`fsmode.go:38-45`：非 Windows 直接 `os.Chmod`），
  在 Windows 上把「无 POSIX 位」视为可忽略——**没有引入放宽**（0644 仍是 0644）。结论：**该未提交修改正确**。
- **另核实任务提到的 `fsmode.MakeReadOnly` 未提交修改**：`packages/util/fsmode/fsmode.go:47-61` 在 Windows 上改为
  **no-op**（原来 `os.Chmod(path, 0o444)` 会置只读属性导致后续 `DeleteFile`/硬链接失败）。文档注释给了理由。
  风险：Windows 上内容寻址对象不再被标只读，可被同用户进程改写；但注释指出「按摘要逐字节校验」兜底——
  **与 PTC bootstrap 的校验模式一致**，可接受，但应在 `docs` 中声明「Windows 上的不可变性由摘要校验而非 ACL 提供」。
- **建议修法**：把 materialize 目录改为 `0o700`（`UserCacheDir` 下属于单用户就该私有），并在 `PRIVACY.md`
  ③ 表补一句落盘权限。
- **已声明/未声明**：**声明不足**（PRIVACY 未写落盘权限与校验方式）。

### F-12（P2）`llm-mock` 注册了 Loader 行但无任何装配点：`status: done` 却是纯测试工具

- **严重度**：P2
- **位置**：`packages/experimental/llm-mock`（128 行）、`apps/cli/plugins.go:124`、附录 A
- **对照依据**：`docs/PARITY.md` 把 `@deepseek-ai/dsh-llm-mock` 记入已移植；但它是 DSH 的测试替身
  （`docs/HANDOFF.md:715` 的 D4 修订把它列入「全部移植」清单）。
- **实际行为**：注册了行名、可解析、没有任何 bundle 会挂载；生产二进制里恒为死代码，但其 `init()`
  仍占用编译产物体积与注册表条目。
- **建议修法**：从 `plugins.go` 与 `registry` 剔除（改由 `test-support` 侧引入），或明确标注「仅测试」。
- **已声明/未声明**：**声明不足**。

### F-13（P2）`speech-to-text-sensevoice` 的宿主侧可用、原生推理恒不可用

- **严重度**：P2
- **位置**：`packages/experimental/speech-to-text-sensevoice/runtime.go:87-89`
  （`var workerCommand = func() []string { return nil }`）、`:94-95` `errNativeRuntimeUnavailable`
- **对照依据**：`docs/HANDOFF.md:92` 记载「`speech-to-text-sensevoice` 按所有者决定（D40）把本地 ONNX 推理改判
  C 类、包状态 done，宿主侧全部移植，语音输入走云端 `deepseek-asr`」——**已声明**。
- **实际行为**：包内 `//go:embed runtime/assets.json` 仍声明 `huggingface.co`/`hf-mirror.com` 模型资产
  （`config.go:25` 默认 `assetsUrls`），即**如果**将来补上 worker，它默认会去 HuggingFace 下载；
  当前 `workerCommand` 恒 nil 所以永不下载。这是「声明已说清楚但配置默认值仍指向第三方」的隐患。
- **建议修法**：把 `config.go:25` 的默认 `assetsUrls` 改为空（与「本构建不下载模型」一致），
  否则将来接上 worker 会静默引入未声明出站。
- **已声明/未声明**：**已声明为主偏差**，但默认值隐患未声明。

### F-14（P2）装配层的实测：地基可信，但 CI 缺一条「运行时可达」门槛

- **严重度**：P2（结论：装配地基是**好的**，仅观测口径与文档数字不足）
- **实测数据**（本报告新增的正面证据，供 lead 引用）：
  1. `go run ./tools/dshinv -check` → `parity: ok（444 包；偏差 2037 条，行内 Deviations: 0 条）`。
     **同时发现三处文档数字不一致（P2，交 docs 审计员）**：
     - `README.md:31` 写「偏差 **1877** 条（308 个包有偏差）」，`docs/HANDOFF.md:267` 同样写 398 已移植；
       而 `docs/PARITY.md:7`（生成物）与 `dshinv -check` 实测均为 **2037 条 / 324 个包**。
     - `README.md:28` 写「其中已移植 **398**」，`docs/HANDOFF.md:267`/`:371` 写「398 已移植 / 3 部分 / 43 不做」；
       而 `docs/PARITY.md:5` 写「不做 27 · 已移植 **417**」，表内状态单元实测 `已移植 417 / 不做 27`。
     - `find packages -name PARITY.md` 共 **420** 个文件，首行状态只有 `done 405` / `skip 15`，**没有 `partial`**；
       与 HANDOFF 的「3 部分」口径不符（HANDOFF 的 partial 可能指 PARTIAL-CAPABILITY-AUDIT 的分类而非
       `PARITY.md` 首行）。三处数字来自不同代际，README/HANDOFF 未随 `PARITY.md` 刷新。
  3. `--dump-config --profile web` → **221 行**；真实 `appboot.Boot` 组合（`base` 100 + `web-app` 117）→ **217 行**，
     **216 个不同行名全部可解析，0 unresolved，0 warn**。
  4. `packages/bundle/base/rows.go` 与 `web-app` 的 Go 行表与内嵌 DSH patch **逐行一致**
     （`diff` 两个文件的 `name:` 序列 → `BASE ROWS IDENTICAL` / `WEBAPP ROWS IDENTICAL`）。
  5. `tools/privacy/egress-check.sh --binary .tmp/zk` → `PASS: first screen + one conversation used loopback only`
     （netns 隔离，134 条 socket 快照，无一条离回环）。
- **结论**：「编译期决定装哪些、编译后不可增删」的承诺**成立**：`registry.Register` 是 `init()` 期唯一的注册入口，
  没有运行期从磁盘加载 Go 插件的路径（`appboot.Boot` 的 `Lookup` 只查 `internal/registry`，磁盘上的
  `profiles/*/node_modules` 只用于读 **bundle 的 YAML patch**，而 patch 里的行名仍必须被注册表解析）。
  `InstallBundle`/`UpdateBundle`/marketplace 一律拒绝（`unsupported.go:29`、`:148`）。
- **缺口**：没有任何 CI 门槛检查「注册了但永远挂不上」（即 F-03/F-05/F-06/F-07 的机器可判定形态）。
- **建议修法**：见 F-07 的 CI 门槛建议。

### F-15（P2）`typert-loader` 的编译期反射表恒为空：`Contribute` 零调用者，整层退化为空操作

- **严重度**：P2（当前无用户可见后果，但是**死接缝**：任何依赖 Typert 反射的功能都会静默拿不到描述符）
- **位置**：`packages/typert/loader/index.go:58-67`（`Contribute` 定义）、`:69-74`（`contributorOf`）、
  `:529`（`_, contributes := contributorOf(pkgName)`）、`:534`（`s.remember(pkgName, "")` 空贡献分支）；
  `apps/cli/plugins.go:264`（`_ ".../typert/loader"`，此时 `init()` 里**没有任何 `Contribute` 调用**）
- **对照依据**：DSH `packages/typert/loader` 的设计是「动态 import 每个 entry 的 `./typert` 导出」
  （`packages/typert/loader/PARITY.md` 首段自述：「Go cannot import at run time: a package that contributes
  Typert reflection calls `Contribute` from its `init()`」）。DSH 里有 **几十个包** 生成 `TYPTERT` 清单；
  Go 侧一个都没接。
- **实际行为**：`typert-loader` 行在 `dsh-base` 与 `web-app` 里**都是常挂的**（`dsh-base/cordis.patch.yml:49-51`），
  其 `Options.Packages` 为空（patch 无 `config`），随后 `Activate` 的 `for _, entry := range l.Entries()` 会对
  所有行名前缀查 `contributorOf` → 恒 false → 全部记为空贡献。整层不报错、不产出任何 descriptor、也不触发
  `contributors/error`（因为 `contributes == false` 被当作「该包不导出 typert」，而不是「漏接」）。
- **复现**：
  ```bash
  grep -rn '\.Contribute(' --include=*.go .          # → 0 命中（产品代码）
  grep -c 'Contribute(' packages/typert/loader/loader_test.go   # → 3（仅测试）
  ```
- **建议修法**：二选一：(a) 明确声明这一层在 Go 侧不需要，从 `plugins.go` 与 `base` 的 `typert-loader` 行移除，
  并在 `packages/typert/loader/PARITY.md` 把 status 改为 `skip` + 理由；(b) 若 Typert 反射是 API 契约的一部分
  （`docs/CAPABILITY-AUDIT.md:402-403` 把 `ptcRuntime` 的 service/config 都列为门槛项），为每个 Remote owner
  在 `init()` 里 `Contribute(pkg, …)`。当前形态最坏：占着一个常挂行，却永远不产出任何东西。
- **已声明/未声明**：**未声明偏差**。`packages/typert/loader/PARITY.md` 声称「Everything after resolution —
  entry qualification, per-package caching, the activation aggregate, steady-state logging and withdrawal on
  unmount — follows DSH」，但**"resolution" 那一步在 Go 侧恒为空**，该 PARITY 描述掩盖了这一点。

---

## 四、逐项对照任务的回答（便于核对覆盖）

| 任务要求 | 结论 |
| --- | --- |
| 1. 连接器逐个判定（真实现/桩/是否注册/认证/凭据/限流/偏差） | 见「一、连接器状态判定表」。**9/9 真实现，0 桩**。认证与凭据全部**委托给外部 CLI**（`cliAccounts` + `dws`/`lark-cli`/`wecom-cli`/`tmeet`），宿主本身不落令牌；`cli-account` 明确只在内存持有 `credential-free account view`（`types.go:5`）。**限流**：宿主侧无通用限流（与 DSH 一致，DSH 也没有）；`releaseTimeoutMs`/`skillsTimeoutMs` 只限单次下载。**凭据落盘**：无（第三方 CLI 自己管），故无明文/权限问题。 |
| 2. bundle/boot/preset 装配（顺序/依赖/enable/profile patch 合并/loader 行名/编译期不可增删） | 行名逐条一致（F-14 实测）；patch 合并走 `include` 引擎且 `--dump-config` 与真实 boot 一致；enable/disable 走 `SetBundleEnabled`→`reloadInto`（`bundles.go:422-447`）；**编译期不可增删成立**，但「接线 ≠ 可达」（F-07）。 |
| 3. experimental 逐包判定（A/B/C） | 见「二、experimental 包状态判定表」（79 个目录 + 1 交叉登记 = 80 行）：A 10 / B 16 / C 54。 |
| 4. ptc-runtime / typert 安全边界 | PTC：Node 子进程执行（`bootstrap.go:153-183` `LocateNode`，版本闸门 `^24.22.3 \|\| >=26.13.1` 与 DSH 的 `engines.node` 一致）；超时/输出/V8 堆上限全部有 schema（`config.go:47-60`：`timeoutMs`/`maxTimeoutMs`/`maxOutputBytes`/`maxOldGenerationSizeMb`/`maxMessageBytes`/`maxPendingCalls`/`stopGraceMs`）；写文件权限见 F-11。typert：**`Contribute` 在全部产品代码里 0 调用者**（`grep -rn '\.Contribute(' --include=*.go .` → 0 命中；仅 `typert/loader/loader_test.go` 里 3 次测试用）。因此 `typert-loader` 的 `contributorOf` 恒 false（`typert/loader/index.go:529`），每个包走 `s.remember(pkgName, "")` 空贡献分支，**整张编译期反射表为空**。功能不受影响：`gateway.Register` 直接走 `registry.Of(ctx).RegisterLocal`（`packages/api/gateway/remote.go:214-224`），不经过 `typert-loader`。属「遗留空接缝」，见 F-15。 |
| 5. privacy（telemetry/identity/account/browser-use/deepseek-*） | netns 实测默认零外发（F-14 #5）。逐条硬编码主机核对：`account/deepseek-auth/index.go:47`（`api.deepseek.com`）、`deepseek-account/index.go:55-59`（platform/harness/inference 三个 origin）均在 `PRIVACY.md:123` 已声明；`identity` 包无出站。未声明项：F-08（dingtalk 下载口径）、F-09（upstream-skills 第三方仓库）、F-13（sensevoice 默认资产 URL）。 |
| 6. 未接线 grep | 附录 A（57 条未引用行名）+ 附录 B（26 条可解释项）。 |

---

## 附录 A — `registry.Names()` 中未被任何随附 bundle 引用的行名（57 条）

探针口径：`go run <探针>`（仓库外，一次性）→ 载入 `apps/cli` 的全部 `init()` → 遍历 26 个
`frontend/dist/bundles/@deepseek-ai/*/cordis.patch.yml` 的 `insert`/`replace` 行名（含 `group` 递归）→
求差。输出：`registered 332, used-by-bundles 275, unreachable 57`。

```
@deepseek-ai/cordis-plugin-group            (内置插件，经 Loader.Builtins 解析，非行)
@deepseek-ai/cordis-plugin-hmr              (同上)
@deepseek-ai/cordis-plugin-http             (同上)
@deepseek-ai/cordis-plugin-include          (同上)
@deepseek-ai/dsh-agent-tool-presentation    B/C — 见附录 B-1
@deepseek-ai/dsh-bash-local                 子实现，被 bash-sandbox 包装（附录 B-2）
@deepseek-ai/dsh-browser-use                B — F-05
@deepseek-ai/dsh-client-config              浏览器库，无宿主 apply（browseronly 自述）
@deepseek-ai/dsh-client-ui-directory-picker-browse   有 host 对应行，见附录 B-3
@deepseek-ai/dsh-client-ui-directory-picker-native   同上
@deepseek-ai/dsh-dingtalk                   B — F-04
@deepseek-ai/dsh-environment                B — F-03
@deepseek-ai/dsh-environment-local          B — F-03
@deepseek-ai/dsh-environment-ssh            B — F-03
@deepseek-ai/dsh-environment-ssh-config     B — F-03
@deepseek-ai/dsh-experimental-browser-use-chrome-devtools-mcp  B — F-05
@deepseek-ai/dsh-experimental-browser-use-playwright-mcp       B — F-05
@deepseek-ai/dsh-experimental-browser-use-stagehand-native     B — F-05
@deepseek-ai/dsh-experimental-computer-use-cua-driver-mcp      B — F-06
@deepseek-ai/dsh-experimental-computer-use-cua-driver-native   B — F-06
@deepseek-ai/dsh-feishu                     B — F-04
@deepseek-ai/dsh-fs-ssh                     B — F-03（ssh 族，无装配）
@deepseek-ai/dsh-hooks-claude-code          B — F-07
@deepseek-ai/dsh-hooks-codex                B — F-07
@deepseek-ai/dsh-host-directory-picker-browse   附录 B-3
@deepseek-ai/dsh-host-directory-picker-native   附录 B-3
@deepseek-ai/dsh-host-frontend-static           附录 B-4（被 web-app 以服务方式使用）
@deepseek-ai/dsh-linear                     B — F-04
@deepseek-ai/dsh-llm-mock                   B — F-12
@deepseek-ai/dsh-llm-pi-ai/provider         子路径入口，附录 B-5
@deepseek-ai/dsh-lsp                        B — F-03（lsp 族）
@deepseek-ai/dsh-lsp-stdio                  B — F-03
@deepseek-ai/dsh-mcp-client                 附录 B-6（mcp-manager 内部创建）
@deepseek-ai/dsh-mcp-manager/server         子路径入口，附录 B-5
@deepseek-ai/dsh-notion                     B — F-04
@deepseek-ai/dsh-persona                    附录 B-7（合成期权威包）
@deepseek-ai/dsh-plugin-market/tools        子路径入口，disabled:true 由 base 声明
@deepseek-ai/dsh-pwsh-local                 附录 B-2（pwsh 侧）
@deepseek-ai/dsh-sandbox-policy-git         B — F-07
@deepseek-ai/dsh-sandbox-ssh                B — F-03
@deepseek-ai/dsh-session-persistence-sqlite 与 session-persistence-jsonl 二选一（附录 B-8）
@deepseek-ai/dsh-ssh                        B — F-03
@deepseek-ai/dsh-storage-sqlite             与 storage-json 二选一（附录 B-8）
@deepseek-ai/dsh-subprocess-ssh             B — F-03（ssh 族，无装配）
@deepseek-ai/dsh-subagent-acp               OnDemand/可选（附录 B-9）
@deepseek-ai/dsh-subagent-claude-code       OnDemandBundles（bundles.go:91）
@deepseek-ai/dsh-subagent-codex             OnDemandBundles（bundles.go:92）
@deepseek-ai/dsh-subagent-dsh-sdk           附录 B-9
@deepseek-ai/dsh-tencent-docs               B — F-04
@deepseek-ai/dsh-tencent-meeting            B — F-04
@deepseek-ai/dsh-tmux-context               附录 B-10（opt-in 上下文包）
@deepseek-ai/dsh-tool-lsp                   B — F-03
@deepseek-ai/dsh-tool-session-list          B — F-07 / 附录 B-11（职责重叠待澄清）
@deepseek-ai/dsh-tool-str-replace-editor     附录 B-12（被 tool-fs 取代）
@deepseek-ai/dsh-webhook                    B — F-07
@deepseek-ai/dsh-webhook-github             B — F-07
@deepseek-ai/dsh-wecom                      B — F-04
```

## 附录 B — 未引用行名中「可解释」的 26 条（不属于未接线缺陷；其余 31 条见附录 A 的 `B —` 标记）

> 附录 A 的 57 条里，标 `B —` 的 **31 条**是真·不可达（已按 F-03…F-07 汇总）；本附录逐类说明剩下 **26 条**为何可接受。

1. **`agent-tool-presentation`**：不是一个独立行；`registry.Lookup(PtcToolRegistryPackage)` 由
   `packages/core/agent-tool-presentation/package.go:76` 在 **ptc 模式**下取用（`agent-tool-presentation/presentation_test.go:59`
   断言未注册时的分支），属「按需查表」而非 bundle 行。
2. **`bash-local` / `pwsh-local`**：`bash-sandbox` 以 Go 直接包装其 `Engine`（`packages/shell/bash-sandbox/index.go:23,33,37,59`），
   DSH 的 base patch 同样只插 `bash-sandbox`/`pwsh-sandbox`（`dsh-base/cordis.patch.yml:259-260`、`:291-292`）。
   这是**正确的 1:1 移植**。
3. **`host-directory-picker-browse` / `-native` 与 `client-ui-directory-picker-*`**：web-app patch 插的是
   `directory-picker`（`web-app/cordis.patch.yml` 行 id `directory-picker`），它按平台选实现。
4. **`host-frontend-static`**：被 `packages/bundle/web-app/index.go` 以服务方式挂载（`web-app` 行内使用），
   不作为独立行出现，与 DSH 相同。
5. **`llm-pi-ai/provider`、`mcp-manager/server`、`plugin-manager/tools`**：子路径入口，由宿主包在
   `init()` 里一并注册（`plugin-manager/tools` 在 base patch 里是 `disabled: true` 的独立行，见
   `dsh-base/cordis.patch.yml` 首行）。
6. **`mcp-client`**：`mcp-manager` 内部创建客户端（`packages/mcp/mcp-manager`），DSH 亦然。
7. **`persona`**：合成期权威包（`packages/preset/persona/index.go`），由部署方在 `cordis.patch.yml` 里按需插入，
   DSH 的随附 bundle 同样不含它。**声明为「部署方可选」可接受**，但应在 docs 说明。
8. **`session-persistence-sqlite` / `storage-sqlite`**：与 jsonl/json 同族的可选后端，随附 profile 选 jsonl/json。
9. **`subagent-acp` / `subagent-dsh-sdk`**：`subagent-claude-code`/`subagent-codex` 已在 `OnDemandBundles`
   （`packages/util/official-bundles/bundles.go:90-93`）；另两个属同类按需装配，但**未列入 OnDemandBundles**，
   建议补齐（P2）。
10. **`tmux-context`**：opt-in 上下文包（`packages/context/tmux-context/package.go`），DSH 随附 bundle 亦不含。
11. **`tool-session-list`**：`session-search` bundle 只插 `session-query-sqlite` + `tool-session-query`；
    两者关系需 docs 澄清（若 `tool-session-query` 已覆盖 `session/list`，则应删除重复包）。
12. **`tool-str-replace-editor`**：被 `tool-fs` 的编辑能力取代（DSH 侧同名包在 web-app 里也不作为独立行），
    属「保留实现但不再挂载」，建议标注 deprecated。

## 附录 C — 复核用的命令与计数

```bash
# 基线
cd /data/zeokeel
export TMPDIR=/data/zeokeel/.tmp/gotmp GOTMPDIR=$TMPDIR GOCACHE=/data/zeokeel/.gocache
go run ./tools/dshinv -check
# → parity: ok（444 包；偏差 2037 条，行内 Deviations: 0 条）

# PARITY 首行状态分布（实测：405 done / 15 skip / 0 partial，共 420 个 PARITY.md）
find packages -name PARITY.md -exec head -1 {} \; | sort | uniq -c
# PARITY.md 表内状态单元（实测：已移植 417 / 不做 27）
grep -c "| 已移植 |" docs/PARITY.md ; grep -c "| 不做 |" docs/PARITY.md

# 组合行数
./.tmp/zk --profile web --dump-config | grep -c '^- id:'      # 221
# 真实 boot 组合（base 100 + web-app 117）、216 个唯一行名、0 unresolved

# 未引用行名探针
#   registry.Names() × 26 个 frontend/dist/bundles/@deepseek-ai/*/cordis.patch.yml
#   → registered 332, used-by-bundles 275, unreachable 57

# 行表与 DSH 内嵌 patch 逐行比对
diff <(grep -oP "name: '\K[^']+" third_party/include/testdata/bundle/base/cordis.patch.yml) \
     <(grep -oP "name: '\K[^']+" frontend/dist/bundles/@deepseek-ai/dsh-base/cordis.patch.yml)
#   → 无差异（BASE ROWS IDENTICAL / WEBAPP ROWS IDENTICAL）

# P0 复现
go build -tags purego -o .tmp/zk ./cmd/zeokeel
ZEOKEEL_HOME=$(mktemp -d) ./.tmp/zk --profile acp   # → stdio app: no stdin is available
ZEOKEEL_HOME=$(mktemp -d) ./.tmp/zk --profile sdk   # → stdio app: no stdin is available
# 对照组
printf '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}\n' \
  | ZEOKEEL_HOME=<cua-mcp profile> ./.tmp/zk --profile cua-mcp   # → 正常返回 result.serverInfo

# 隐私
tools/privacy/egress-check.sh --binary .tmp/zk --timeout 90
# → PASS: first screen + one conversation used loopback only
```

---

## 五、局限

1. **无法核验 DSH 对照源的那一半**：本作用域里 **20 个包**在 `frontend/node_modules/@deepseek-ai/` 下
   有可读的 `src/*.ts`（如 `dsh-acp`、`dsh-cua-mcp`、`dsh-persona`、`dsh-cli-account`、`dsh-timeline` 等），
   其余（**且恰好是连接器与 environment/browser-use/webhook/hooks 这一族**）**没有 npm 包目录**，只能核到
   `docs/dsh-packages.json` 的清单字段。因此附表一「与 DSH 对应包的偏差」一列对 dingtalk/feishu/wecom/
   tencent-meeting/notion/linear/tencent-docs/environment*/browser-use*/webhook*/hooks* 只能做
   「Go 内部自洽性 + PARITY 自述」核对，**不能**做逐字节对照。这与 behavior 审计的 64 包结论一致，
   但注意：`docs/dsh-packages.json` 里这些包**有** `dir` 字段（说明 DSH 源码树里有它们），只是未随 npm 发布到本机。
2. **未提交修改**：审计开始时工作区有 10 个未提交改动（`apps/cli/startup_diagnostics.go`、
   `packages/api/session-controller/{commands,index}.go`、`packages/attachment/attachment/{error,index}.go`、
   `packages/experimental/environment-ssh/artifact.go`、`packages/fs/fs-local/fsio.go`、
   `packages/preset/agent-preset/skills.go`、`packages/ptc-runtime/ptc-runtime-node/bootstrap.go`、
   `packages/util/fsmode/fsmode.go`）。本报告只核实了其中 2 个（F-11：`bootstrap.go` 与 `fsmode.go`），
   其余超出本作用域或需由对应审计员判定。所有实跑数据取自**含这些改动**的工作区构建。
3. **测试结果**：本作用域全量 `go test` 除 **依赖 `os.UserHomeDir()` 且写在 `/root` 下锁目录**的用例
   （`packages/experimental/cua/run_code_composition_test.go:257-260`、`ptc-runtime-node/setup_test.go:146`、
   以及若干 `sandbox_linux_test.go`）在本机只读 `/root` 下失败外，其余全部 PASS。单条重跑
   `TestRetainedDeadlineTerminatesAfterAFailedRevocation`、`TestSharesTheSystemInputDecisionForASystemButtonWithPointerMovement`
   均 PASS，确认是**并发/环境噪声**而非产品缺陷。`packages/experimental/cot-translation-bundle` 的 3 条失败
   在第二次（换了 `HOME`）运行中不再复现。
4. **未做的验证**：无真实 DeepSeek API key（`DEEPSEEK_API_KEY` 未设），故所有涉及真实模型的路径（会话、
   PTC 端到端、translator/read-aloud 的真实推理）都未实跑；`F-01/F-02` 的结论不依赖模型。
5. **Windows/macOS 未实跑**：`cua-windows`/`cua-macos` 的窗口/输入路径只能静态读，`fsmode` 的 Windows 分支
   只能读代码（F-11 已注明）。
6. **连接器的「认证/令牌刷新」判定依据是委托关系**：宿主不持有凭据，第三方 CLI 自己管理 token，
   因此「限流/令牌刷新是否完善」在 ZeoKeel 侧无法也不应判为缺陷；若需要，应审计 `dws`/`lark-cli` 本身（不在本仓库）。
7. **本报告未修改任何产品源码**；所有一次性探针放在仓库外 `$TMPDIR`，构建产物在 `.tmp/`。