# ZeoKeel 交接文档与执行计划（2026-12-04）

> 这是给接手的模型/工程师用的**可执行计划**。总体设计见根目录 [PLAN.md](../PLAN.md)，移植手册见 [PORTING.md](PORTING.md)，
> 工程约定见 [CONVENTIONS.md](CONVENTIONS.md)，逐包进度见 [PARITY.md](PARITY.md)（`make parity` 生成），
> 能力面审计见 [CAPABILITY-AUDIT.md](CAPABILITY-AUDIT.md)（`make capaudit` 生成）与
> [PARTIAL-CAPABILITY-AUDIT.md](PARTIAL-CAPABILITY-AUDIT.md)（partial 包的余项分类），线协议见
> [WIRE-AUDIT.md](WIRE-AUDIT.md)，互通见 [INTEROP.md](INTEROP.md)，发布前门槛见
> [RELEASE-READINESS.md](RELEASE-READINESS.md)，**包级落法（哪些包是 Go 实现、哪些是 Go 原生等价物、哪些
> 按所有者决定不做）见 [PACKAGE-COVERAGE.md](PACKAGE-COVERAGE.md)**。本文与它们冲突时，以 PORTING.md /
> CONVENTIONS.md 与生成物为准，并回来修正本文。

---

## A. 快速上手（接手后前 30 分钟照做）

```bash
cd /data/zeokeel
git log --oneline -5 && git status --short | head -50      # 应在 master，工作区干净
git config user.name; git config user.email                # 必须是 ZeoKeel / dev@zeokeel.com

# 环境：/tmp 很小，所有 go 命令前都要设置
export GOTMPDIR=/root/.cache/zeokeel-tmp TMPDIR=/root/.cache/zeokeel-tmp
mkdir -p $GOTMPDIR

# DSH 参考源码（只读）。若目录不存在：
#   git clone https://github.com/deepseek-ai/deepseek-harness.git /root/.cache/zeokeel-scratch/src/dsh
#   git -C /root/.cache/zeokeel-scratch/src/dsh checkout dsh-v0.2.3-alpha.3
export DSH_SRC=/root/.cache/zeokeel-scratch/src/dsh

# 前端（已安装则跳过）：frontend/node_modules 是 DSH 已发布的 npm 包，frontend/dist 是收集产物
ls frontend/node_modules/@deepseek-ai | wc -l || make frontend

# 构建与运行
go build -tags gtk3 ./...
go run ./cmd/zeokeel web --no-open  # 浏览器版：按输出的地址打开即是 DSH 界面
make desktop && ./bin/zeokeel-desktop   # 桌面壳；无桌面会话的服务器：xvfb-run -a dbus-run-session -- ./bin/zeokeel-desktop

# 测试
go test -tags gtk3 ./apps/cli/                  # 快速冒烟：web profile 启动、所有行激活、首屏轨迹用例
go test -tags gtk3 -race -count=1 ./...         # 全量（约 10–20 分钟）

# 下一批能做的包
python3 tools/ready.py
```

关键位置速查：

| 位置 | 内容 |
| --- | --- |
| `apps/cli/plugins.go` | 编译进来的全部插件（空导入）；新包在这里登记 |
| `apps/cli/main.go` | 入口；先处理沙箱隐藏子命令 `sandboxlocal.HiddenCommand` |
| `apps/desktop/main.go` | Wails 桌面壳入口（同样先处理隐藏子命令） |
| `apps/ssh-helper` | 远端 SSH helper 可执行文件 |
| `packages/<group>/<name>/` | 与 DSH 同路径的移植包，每个都有 PARITY.md |
| `third_party/*` | DSH vendor 包的移植（loader、schemastery、include、group、timer、http） |
| `internal/registry` | Loader 行名 → Go 插件的注册表 |
| `internal/deps` | 固定第三方依赖的地方 |
| `testdata/dsh/boot-empty-home.ndjson` | DSH 空 home 首屏参考轨迹 |
| `tools/dshgolden/` | 用 npm 包生成 DSH golden 的脚本 |
| 内核仓库 | github.com/zeokeel/zeokeel-kernel（v0.1.3；PR #7、#8 待合并） |

---

## 0. 不变的总体思路（每个任务开工前重读）

1. **目标**：ZeoKeel = Wails 3.1.0 桌面壳 + **原样不改**的 DSH v0.2.3-alpha.3 前端发布包 + **Go 1:1 源码级移植**的 DSH 宿主。
2. **1:1 的含义**：
   - 目录与模块名与 DSH 一致：`packages/<group>/<name>` ↔ `@deepseek-ai/dsh-<name>`；Loader 行名、服务键、Remote 方法名、事件名、配置 schema 全部一致。
   - **线上协议**（Remote 方法的请求/响应/流帧）逐字节一致——用 DSH 参考轨迹比对。
   - **盘面格式**与 DSH 字节兼容（会话 jsonl/sqlite、storage、settings、credentials、profiles），只是数据根目录换成 `~/.zeokeel`（环境变量 `ZEOKEEL_HOME`）。
   - 文案、错误信息保持 DSH 原文；品牌替换统一放在 M6。
3. **插件**：只有源码插件——编译期链接（`apps/cli/plugins.go` 的空导入 + `internal/registry`），运行时只能启用/停用/改配置；**不做** npm 安装、插件市场、动态 Cordis 插件（相关接口返回空/不支持）。
4. **沙箱是第一优先级的正确性**：Linux bwrap + Landlock（隐藏子命令 `__dsh-landlock-run`）、macOS Seatbelt、Windows 受限令牌 + ACL（`__dsh-windows-acl-run`）。行为、拒绝结果、错误码、文案必须与 DSH/Node 一致，三平台都要有真实运行的测试。
5. **隐私与默认**：默认不向 DeepSeek 发送任何遥测（product-telemetry 端点为空，session-telemetry 把 DSH 生产收集器视为未配置）。不得把用户信息、凭据发往外部服务。
6. **依赖**：只用 PORTING.md §3 列出的第三方库；`golang.org/x/crypto` 不允许。新依赖必须先在报告里提出，由负责人决定后经 `internal/deps` 固定。
7. **内核**：`github.com/zeokeel/zeokeel-kernel`（Cordis 的 Go 版，当前 v0.1.3）。内核改动走单独仓库 PR + 打 tag，ZeoKeel 再升级；**发布内核版本前必须征得仓库所有者同意**。
8. **提交身份**：本仓库作者/提交者一律 `ZeoKeel <dev@zeokeel.com>`（仓库级 git config 已设置）；提交信息和 PR 描述**不加** `Co-Authored-By` 或任何 AI 署名。不得提交 `.local/`、`.gocache/`、`.gomod/`、编译产物和任何凭据。

---

## 1. 当前状态（2026-12-04，阶段 1–4 全部完成；剩余项属发布/所有者决定）

数字一律以生成物与门槛命令的**当前输出**为准：`make parity` / `make capaudit` / `make wire-audit` /
`make e2e-remote-matrix` / `make e2e-tool-matrix` 的产物（[PARITY.md](PARITY.md)、
[CAPABILITY-AUDIT.md](CAPABILITY-AUDIT.md)、[WIRE-AUDIT.md](WIRE-AUDIT.md)、
[REMOTE-MATRIX.md](REMOTE-MATRIX.md)、[TOOL-MATRIX.md](TOOL-MATRIX.md)）。本节数字全部取自这些文件；
与文件不一致时以文件为准，改文档前先重跑对应目标。

- **包级进度**（`go run ./tools/dshinv`）：444 个 DSH 包 —— **已移植 417 · 部分 0 · 不做 27**
  （进行中 0、未开始 0）；逐包偏差 **1891 条 / 308 个包**（行内 `Deviations:` 写法 0 条）；
  `go run ./tools/dshinv -check` = `parity: ok`。`cua-macos`、`cua-windows` 宿主 spec 全部补译后升 done；剩余项是 **B 类环境限制**（真实 Swift/C#
  原生 helper 的构建、签名与系统权限只能在 macOS/Windows 真机验证），各包 PARITY 写明用户可见后果。`speech-to-text-sensevoice` 按所有者决定（D40：语音识别不用做）把本地 ONNX 推理改判 C 类、包状态 done，
  宿主侧全部移植，语音输入走云端 `deepseek-asr`；
  其余已移植包的差异只有 **B 类**与 **C 类产品决定**（D4/D5/D6/D16、JS 语言语义、DSH 自己也没有的面），
  逐条带**用户可见后果**写在 [PARTIAL-CAPABILITY-AUDIT.md](PARTIAL-CAPABILITY-AUDIT.md) 与各包 `PARITY.md`。
- **可选 bundle 全量移植（D4 修订的收口，2026-12-04）**：DSH 0.2.3 安装包随附、插件管理里可开启的 **20 个
  `OPTIONAL_BUNDLES` 及其依赖已全部移植**（`cua`/`cua-macos`/`cua-windows`/`cua-mcp`、`timeline`、
  `office-frame-forwarding`（frame-forwarding + client-ui-office-frame-forwarding）、`session-search`（tool-session-query）、
  `ralph`（tool-ralph）、`terminal`（terminal-panel + tool-terminal）、`badge-skill`（skill-badge）、
  `session-titles`（session-title-all-prompts-llm）、`voice-input`（speech-to-text 家族 + api-speech-to-text +
  client-ui-voice-input）、`read-aloud`（text-to-speech 家族 + client-ui-read-aloud）、`cot-translation`
  （translator + client-ui-cot-translation）、`auto-review`、`inspector-profile`（inspector + session-inspector +
  client-ui-stats）、`liveshare`（liveshare + liveshare-protocol）、`plugin-market`（plugin-market 服务 +
  client-ui-plugin-market）、`worktree`/`tool-worktree`、`forge`（forge + forge-github + forge-gitlab +
  forge-session + client-ui-forge）、`deepseek-chat-import`、`client-ui-connectors`）。每个 bundle 包都有
  与已发布 `cordis.patch.yml` 逐行比对的校验测试与经真实 Loader 的组合测试；所有新行已在
  `apps/cli/plugins.go` 接线。仍按 D4 不做的只剩不在任何随附 bundle 里的包（列表见 §7 D4）。
- **能力面**（`make capaudit`）：444 个包里 capaudit 口径 **已配对 348 / 未实现 96**——未实现的 96 个中
  **40 个是 PARITY 的「不做」包**，另 **56 个是纯浏览器半边的包**（`packages/client/ui-*` 等，Go 侧没有可比对的宿主
  能力项）；门槛面（`entry`/`service`/`event`/`remote`/`tool`/`config`/`command`/`skill`）上「仅 DSH 有」的已配对包
  **0 个**；只有导出符号差异的 328 包（`export` 面按 D33 不进门槛，Go 命名惯例不同）；无法判定 160 条（占 0.74%）；
  能力项 DSH 6917 / Go 14423；扫描 DSH 2241 个 TS / Go 2214 个文件；Remote 端点 297 个。按已定决策不做（D5）的
  13 项在 `tools/capaudit` 的 `acceptedGaps` 里显式登记，新增能力项不会自动落入豁免。
- **线协议**（`make wire-audit`，D28）：DSH 47 包 / 297 个 Remote 方法 vs Go 47 包 / 288 个注册；两边都有 288 对、
  **门槛拦截 0**、提示 2 项（`agentPresets/list`、`account/getProfile`，运行时抓包复核均为已知非差异——见
  [WIRE-AUDIT.md](WIRE-AUDIT.md) §"已核对"）；仅 DSH 有 9 个方法（全部属 D5 的 `dynamicCordisRunner/*`）、
  仅 Go 有 0。
- **运行时对照**（与静态审计**同源**，D37）：
  - [REMOTE-MATRIX.md](REMOTE-MATRIX.md)（`make e2e-remote-matrix`）：`WIRE-AUDIT` 里两边都有的 **288 个方法**
    在 ZeoKeel 与已发布 DSH 两个真实 web profile 上各调一次最小合法请求 —— **一致 275 / 仅状态码一致 0 /
    不一致 0 / 无法调用 6（两侧行为逐字相同）/ 已解释 7**（`refs` 节点计数、插件 i18n、pnpm 字段 D6 等，逐条台账）。
    判据是 `{ok, code, body-shape-hash}`：形状骨架哈希（键名/嵌套/类型/数组元素的多重集，不比顺序与取值）
    ＋抹掉 id/home/端口后的错误文案骨架。本轮由它抓出并修掉 4 个真缺陷（见 [CHANGELOG.md](../CHANGELOG.md)「修复」）。
  - [TOOL-MATRIX.md](TOOL-MATRIX.md)（`make e2e-tool-matrix`）：6 种模式的工具数、顺序、description、input_schema
    逐字节一致 —— `default` 33 / `plan` 34 / `minimal` 2 / `ptc` 1 / `mcp` 38 / `mcp-lazy` 37；**真实缺陷 0**
    （本轮修掉的 4 个工具 schema 见 CHANGELOG）。脚本内置比对器自检 5/5，并单列已发布 DSH 自身的版本偏移
    （0.2.2-rc.5 与 0.2.3-alpha.3 差 7/7/2/1/7/6 条），不算 ZeoKeel 的账。
- **盘面互通**（[INTEROP.md](INTEROP.md)，`make e2e-interop`）：已发布 DSH **0.2.2-rc.5** 读回 ZeoKeel 写的 zstd
  会话（30 事件、批准对、`turn/end`、最终答案一致）；反向 `dsh headless` 经本地假 Messages 端点写的会话被
  ZeoKeel 读回且事件逐值相等；zstd / 明文 `.jsonl` 双向 + 两种 `encodingMismatch` 文案逐字相同 —— **3/3 全绿**
  （13 条 PASS，约 62 s）。**尚未进 CI**（要装已发布 DSH npm 包 + node）。
- **首屏与端到端**：`make e2e-boot` 空 home 首屏响应体逐字段比对 `body mismatches: []`（启动图 entry 顺序按 D26
  单列）；`make e2e-journey` 真实 Chromium 两段共 60 + 43 条断言；`make e2e-capabilities` 十三组能力
  **110 PASS / 0 FAIL / 1 KNOWN_GAP**（唯一 gap 是 `session/delete`——DSH 产品面本就没有该方法，按设计）；
  `make e2e-desktop`（D34）在 Xvfb 里真跑壳：1355 元素 / 81 大块 / WebKit console `errors=[]` /
  `/api/remote.mux` 拿到字面 101 且一帧进一帧回 / 截图非空白，每次先跑"正确源 PASS、缺陷源四条全中"的**正向对照自检**。
- **隐私**（[PRIVACY.md](PRIVACY.md)，`make privacy`）：在 `unshare -nm` 隔离命名空间里跑首屏 + 一轮对话，
  `ss` 200 ms 采样断言"除回环外零连接、零监听"，脚本自带"故意外连必须被抓到"的负例自检；实测 PASS
  （19 行快照 0 违规），负例退出 1。30 条出站路径逐条列在文档里，默认**零遥测外发**；两处真违规已修
  （桌面自动更新无关闭开关、组合层仍读 `DSH_` 命名遥测变量）并各有开关/回归。
- **性能**（[PERFORMANCE.md](PERFORMANCE.md)，`bash tools/perf/baseline.sh` 一把出 JSON + 表）：冷启动到可交互
  中位 **2.42 s**（p90 2.81；同机已发布 DSH 2.51 s / p90 3.43）、空闲 RSS **102.4 MiB**（DSH 313.6 MiB，约 1/3）、
  1003 条事件的 `session/events` **21.6 ms**、单轮（假模型）**35.0 ms**、`bin/zeokeel` 76.1 MiB；每项同时给墙钟与
  schedstat CPU 时间（后者不受并发负载影响，是更可比的口径）。
- **并发与回归**：三轮 `-race` 抽检 —— 第一批 19 个热点包、第二批其余 279 个含测试的包（279/279）、第三批本轮新增
  测试的 60 包加深复检（[RACE-SWEEP.md](RACE-SWEEP.md)、[RACE-SWEEP-2.md](RACE-SWEEP-2.md)、
  [RACE-SWEEP-3.md](RACE-SWEEP-3.md)）。产品侧抓到并修掉 **1 个真 DATA RACE**（`goal-round-driver` 的 attempt
  字段无锁读）＋ **4 个丢时序的真缺陷**（pi-ai OAuth 回调页、subprocess scope 判定发布序、subprocess SIGTERM、
  session-controller 状态失效丢失）＋ **1 处"失败被挂起掩盖"**（`ptc-runtime-node`），每条都有"修前 N/次数 →
  修后 0"的证据。全仓回归报告：[REGRESSION-2026-12-03-a.md](REGRESSION-2026-12-03-a.md)（前半 148 包）、
  [REGRESSION-2026-12-03-b.md](REGRESSION-2026-12-03-b.md)（后半 166 包）。
- **发布前门槛**（[RELEASE-READINESS.md](RELEASE-READINESS.md)）：第二轮报告在快照 A `21f5207c` 上跑完 8 条门槛
  （另在快照 C `92605cd4` 对失败项做最小复检），提出 4 项阻塞 + 2 项流程问题，逐条处置：F1（`workflow-ptc`
  取消语义）在 A→C 之间已修；F3（`subprocess-local` scope 复探）由 `589fdb9f` 修掉（修前 e2e `-count=30` 8 败 →
  修后 `-count=50`、`-race -count=20` 全绿）；F4（mcp 传输的 Connect×Close）由 `8c79ba31` 修掉（修前
  `-race -count=20` 复现 1 次 → 修后 `-count=50` 0 race；本机复核 `-race -count=3` 的 mcp-manager / mcp-client 均 ok）；F5/F6（生成物在脏树上重生成、`capaudit` 不能裸跑）
  由 `5364a8a5` 处理（`capaudit` 自动发现 DSH 源码、豁免与"无法判定"排序固定后 8 次输出全同）；F2（失败放大成
  挂死）的**潜在**结构见该报告 §0.1。报告表格**保持快照原样**（历史证据，不追平当前计数）。
- **里程碑**：M0 ✅ · M1 盘面 ✅（v0→v4 迁移、jsonl/sqlite、组提交、与 DSH 双向字节互通）· M2 最小循环 ✅ ·
  M3 体验完整 ✅ · M4/M5 服务面 ✅ · **M6 桌面与发布 ✅（主体）**：壳与桥接层（`25fa9e66`）、打包与发布流程
  （`afabe537`：Linux tar.gz + deb、macOS `rcodesign` + notary v2、Windows `osslsigncode`、tag 触发的三平台
  发布 workflow）、自动更新（HTTPS-only + 强制 `SHA256SUMS` + 回滚）、三平台 `zeokeel://` 协议注册片段全部就绪。
  **只剩"定版本与渠道"与"三平台干净环境安装验收"两项属所有者决定**（`ProductVersion` = `0.1.0`，当前提交链上
  没有 tag；仓库里 96 个 `v0.6.x` 等 tag 属重启前的旧历史，不可达）。
- **内核**（[KERNEL-REQUESTS.md](KERNEL-REQUESTS.md)）：K-1 已按**仓库侧**方案落地（`08254955`，内核 0 行；
  完整解法仍是内核带失败通道的 `ParallelAsyncErr`）；K-2 复核后**归零**（`typert` 的 lookup 叠加本就已移植，
  `fff2f729` 补齐接线，不动内核）；**只剩 K-3**（loader 的 `internal/commit`：程序化 `fiber.update()` 的
  raw config 回写）。内核 PR（#7/#8）与打 tag 需所有者同意（D18）。
- 三项 HIGH 审计问题的修复细节见 §2。

---

## 2. wave 3h：已处理完（2026-12-03）

wave 3h 的代码曾整体提交到 `wip/wave-3h`。本轮已逐条复核、修复、补测并全部提交，结论如下。

**三项 HIGH（已修，均有回归测试）**
1. **沙箱逃逸**：移植了 DSH 的 `ensureSandboxModeFence`。Go 内核的 dispatch 钩子只读、`session/event` 在后，
   因此在 core/session 增加**提交前否决点** `Session.AddAppendVeto`（`packages/core/session/append_veto.go`，
   DSH 的 `internal/dispatch` 语义），terminal-bash 在 `Spawn` 时装围栏
   （`packages/terminal/terminal-bash/fence.go`，模块级表 + 随 Agent ctx 释放）。测试：`TestSandboxModeFence*`
   五例（含未发布 spawn、backend 卸载后仍在、owner 释放后清除）与真实 bwrap 回归
   `TestModeFenceBlocksThePersistentShellEscape`（danger-full-access → read-only 被拒；关掉 shell 后切换生效且新 shell 被关）。
2. **网关挂死**：`/remote-stream` 的关闭序列改为在连接锁内一次性关闭代际、随后 `failQueued()` 让所有已入队帧的结果
   落定，写循环退出时也失败剩余队列。测试：`TestMuxDisconnectInsideSendWindowSettlesTheProducer`（确定性交错，
   测试专用 `sendWindowHook`）+ `TestMuxDisconnectSettlesEveryProducer`（200 次断连压力）。
3. **agent-loop 并发**：inbox 的"读投影→append"整段加锁 + 提交前否决兜底；唤醒锁存覆盖所有非 idle 阶段并在锁内复查；
   abort cause 原子化、`AssembleContextFor` 传 signal、`ReplayState` 错误返回、teardown 有界（2min）、startup 计数修复。
   并发压力测试 `TestSerializesConcurrentInboxMutations`、`TestDeliversAWakeThatArrivesWhileTheDriverEndsItsTurn` 等。

**其余审计项**
4. `apps/cli/plugins.go` 的接入按包复核：25 个包逐个与 DSH 源码/spec 比对（见各包 PARITY）。补齐了
   **tool-fs**（原半成品）、**tool-jobs**、**tool-lsp**、**tool-session-list** 的 PARITY 与测试并接线；
   base bundle 需要的 `dsh-tool-fs` 已接。
5. PARITY 虚标已改：tool-registry-ptc → partial（并补了 21 个审批升级用例 + 修掉 ptc-dispatch 事件顺序 bug）；
   tool-bash/pwsh-persistent 补围栏说明；agent-preset PARITY 重写。另新增 `tools/dshinv -check`（D22）机器校验，
   现在 `parity: ok`。
6. 中/低项：jsonl batch 定时器、`ZEOKEEL_*` 清理、shell-env 注册竞争、ssh 信号泄漏与 `[null]` 校验、
   settings 的不可取消 goroutine 与 profile 缺失静默、agent-preset 的 `/tmp` 回退（改为用户私有缓存、失败即报错）
   都已修；WebSocket Origin 与 DSH 一致（DSH 也不校验），作为已接受风险记入 gateway PARITY。
7. 测试可信度：本机已 `apt-get install ripgrep`（tool-fs-search 集成测试真实执行）；权限类测试需要非 root（CI 里
   以非 root 用户跑）；`ZEOKEEL_REQUIRE_INTEROP=1` 已在 CI 里声明，测试侧的接线见 §5 待办。

**B-1（预设技能内嵌）**：`@deepseek-ai/dsh-agent-preset/skills` 46 个文件原样内嵌并物化到
`os.UserCacheDir()/zeokeel/agent-preset/<ver>-<sha12>/`（0700、逐字节校验、复用前校属主），`createRequire(...).resolve`
在 loader 里解析到该目录（拒绝 `..`/绝对路径/符号链接）。D2 的"未解析行跳过"改为**白名单**：只跳过明确不做的包与
`pendingPortRows` 清单（每条注明待移植阶段），清单外仍按 DSH 标 broken，并有防腐蚀测试。

**TestAgentTerminal 时序**：根因是 `Drain()` 语义不足（Go 的 reader goroutine 可在读取与入队之间被抢占，join 看不到
进程已写出的输出），修复见 D25；另一层"粘行"是 shell 分行 write + 行规程回显，e2e 改为按受控 `PS1` prompt 同步
（断言一条未减）。修前满载 ≤10 次必挂，修后 >90 次全绿。

---

## 3. 阶段计划

每个阶段都是"一批包 + 一组验收"。阶段内的包可以并行（每个代理 3–8 个包，按依赖分组）；跨阶段按顺序。
可移植清单随时用 `python3 tools/ready.py`（见 §6）求出"依赖都已移植"的包。

**状态总览（2026-12-04 按实际提交核对；变更条目见仓库根 `CHANGELOG.md`）**

| 阶段 | 状态 | 依据 |
| --- | --- | --- |
| 1 首屏接口 + M2 | ✅ **完成** | `da51c989`：首屏 0 差异、M2 旅程跑通、与已发布 DSH 双向读写会话 |
| 2 M3 体验完整 | ✅ **完成** | `270c78ea`、`ce55dd61`、`51341242`、`22ea0185`、`3ac8aa48` |
| 3 M4/M5 能力面与外延 | ✅ **完成** | 33 批 + 独立修复 `91d6608b`，之后补齐/复核到第六十五批，再经 A 类补测批次直到 partial 归零（`84081399`）；`make wire-audit` 拦截 0 / 提示 2、`make capaudit` 门槛面缺口 0 包、`make parity` 398 已移植 / **3 部分（两个 cua 原生 helper B 类 + sensevoice 本地推理 C 类）** / 43 不做 |
| 4 桌面与发布（M6） | ✅ **主体完成（剩两项属所有者）** | 壳/桥接/品牌 `25fa9e66`、打包与发布流程 `afabe537`、桌面缺陷修复 `92605cd4`/`7c938a74`、冒烟门槛 `c7ac4824`；**只剩「定版本与渠道」「三平台干净环境安装验收」两项需所有者拍板**（§5.1） |
| 贯穿：沙箱与平台 | ✅ **Linux 全绿 · Windows 验证面就位 · macOS 待真机** | Linux 真实运行（真 bwrap 0.12 + Landlock + user-systemd scope + 真 PTY + 真 flock，D31）；Windows 有 `windows-parity.yml` 在 windows-latest 真跑 25 条 `//go:build windows` 测试（D32，**首次真机绿待记录**）；macOS 仍只有交叉 vet + Seatbelt profile 逐字符比对（真机属环境限制，§5.2） |

### 阶段 1：清空首屏接口 + 接通 M2（最高优先级）

**状态：✅ 完成（`da51c989`）。** 1.1–1.8 全部交付：wave 3h 审计项处理完并提交（§2）；首屏每个 client-request
响应体与 DSH 参考逐字节相等（启动图 entry 顺序按 D26 记为已接受偏差）；M2 旅程用脚本化 adapter 跑通，真实模型
旅程由 `DEEPSEEK_API_KEY` + `-tags live` 门控；`tools/e2e/dsh-reads-zeokeel-session.sh` 用已发布 DSH 读回
ZeoKeel 会话。遗留只属后续阶段（见 §5）。

| 任务 | 包 | 验收 |
| --- | --- | --- |
| 1.1 处理 wave 3h | §2 全部 | §4 门槛全绿，提交 |
| 1.2 会话控制器 | api/session-controller（4.8k 行）及其缺的依赖（`sessions` 服务的提供者需先核对：DSH 里 `sessions` 行是谁注册的） | `session/list`、`session/control`（流）、`session/modelCatalog` 与轨迹一致；接入 ui-session-status、ui-trajectory（已移植未导入），`sessionStatus/follow` 一致 |
| 1.3 设置控制器 | api/settings-controller（依赖 agent-preset-registry） | `settings/describe`、`credentials/describe` 一致；settings 实现 `Configure(map[string]any, *cordis.Fiber)` 供 settings_seam 消费者使用 |
| 1.4 插件事件 | boot/plugin-manager（只做源码插件：列出编译进来的行、启用/停用/改配置；安装/卸载/市场返回不支持） | `pluginEvents/follow` 一致；插件管理界面能开关插件 |
| 1.5 动态 Cordis | extensions/cordis-host-runner：**只实现返回空清单的 Remote 面**，不移植运行器本体 | `dynamicCordisRunner/*` 一致；PARITY 标"不做（产品决策）"+ 理由 |
| 1.6 MCP | mcp/mcp-client、mcp-manager（满足 `McpManager{List,StartAuthorization,CancelAuthorization,SignOut,Restart}`）；随后导入 mcp-account、各连接器、action-cards 剩余部分 | `connectorAccounts/watch` 一致；用 `@modelcontextprotocol/server-everything` 级别的本地 stdio 服务做 e2e |
| 1.7 首屏回归 | — | `tools/dshrecord` + `tools/e2e/drive.mjs` + `compare.py`：空 home 首屏 **0 差异** |
| 1.8 M2 端到端 | 用真实 DeepSeek API（**只用仓库所有者提供的 key，经环境变量，不落盘、不提交**）在桌面壳里：发一句话 → 流式回复 → bash 工具调用（含审批）→ 落盘 | 录制 DSH 同一旅程的轨迹，Go 回放比对；DSH 能继续打开 ZeoKeel 写出的会话（`DSH_HOME=~/.zeokeel`），反之亦然 |

### 阶段 2：M3 体验完整

**状态：✅ 完成（`270c78ea`、`ce55dd61`、`51341242`、`22ea0185`、`3ac8aa48`）。** 五批全部交付：压缩/计量/溢写、
非持久 bash/pwsh、会话控制与引用、subagent 全家（四个外部适配器在阶段 3 落地）、team、workflow、goal 轮驱动、
test-support 七包，以及"需要 agent-loop"的 spec 回补（含 5 处真缺陷）。仍标 partial 的包是按事实保留的缺口，
逐条写在各自 PARITY（例如 compaction-image-offload 的 e2e 依赖自动压缩行为）。

- compaction/compaction-basic（然后接入 command-compact）、compaction-tool-result-pruner、spill/spill-policy、llm/token-meter。
- shell/tool-bash、tool-pwsh（非持久版）、session/tool-session-control、context/session-reference、goal/goal-round-driver、workflow/workflow-ptc。
- subagent 全家（subagent、tool-subagent、tool-subagent-control、subagent-fork-in-process、subagent-spawn-in-process；codex/claude-code/acp/dsh-sdk 适配器放阶段 4）、team/agent-team、tool-agent-team。
- 回补所有"需要 agent-loop"而被跳过的 spec（plan-mode、tool-todo、agent-instructions、guards、checkpoint、compaction-image-offload 等）。
- test-support：按 spec 需要移植 agent-loop-testkit、tool-testkit、llm-mock-server、llm-replay、session-snapshot（作为 Go 测试支撑，放 `packages/test-support/*`）。
- 验收：日常编码旅程（读文件、改文件、跑测试、子代理、压缩、计划模式）各录一条 DSH 轨迹并比对通过。

### 阶段 3：M4/M5 能力面与外延

**状态：✅ 完成。** 计划内的 33 批（`b3f73e4d` … `308ab919`）加一次独立修复 `91d6608b` 之后，又用
第三十四至六十五批（`34808c75` … `963e20f9`）把能力面逐个补齐并复核，随后进入 A 类补测阶段（`38ea465d` …
`84081399`，见 §5）。当前事实：产品面 444 个包 100% 有实现（96 个"不做"有逐包 skip PARITY）；
`make parity` = **398 已移植 / 3 部分 / 43 不做**（2026-12-04 可选 bundle 收口后；`84081399` 时为 348/0/96）；`make wire-audit` 拦截项 0、提示 2；
`make capaudit` 门槛面缺口 0 包、D 类真实能力缺口 0 条（`a01633b7`、`55fbe999`）；
`experimental/*`（78 个）与 `typert/generator`、`boot/plugin-market`、`client/web` 等共 **84 个包**写 `status: skip` 的 PARITY；LLM 全 provider 逐字节对齐（golden 75 场景）、
会话格式迁移三包 done 且双向字节互通、schedule/session-query/subagent/SDK/ACP/bundle/桌面壳全部补齐。

- document/tool-document、schedule/schedule + tool-schedule、host/plugin-inventory、llm/plugin-package-inventory-deepseek、extensions/creation-recommendations、plugin-recommendations、tool-cordis。
- sdk/protocol、sdk/server、sdk/client；acp/acp；bundle/headless、sdk-app、acp-app、sdk-minimal、base。
- 已"部分"的包逐个补满：deepseek-account、feishu/wecom/tencent-meeting（连接器 CLI 分发方式待决策，见 §7）、terminal-bash（终端查询应答、沙箱模式围栏）、ssh（远端 helper 分发）、ptc-runtime-node（剩余 host 侧 spec）、llm-deepseek 剩余 spec、pi-ai 未移植的 provider。
- vendor/im、`browser-use-*`、`environment*`、`hooks*`、`webhook*`、`webworker-*` 等**不在任何随附 bundle 里的包默认不做**（§7 D4 修订）；
  DSH 0.2.3 随附的 20 个可选 bundle 及其全部依赖已按 D4 修订全部移植（见 §1）。typert/generator：不做（Go 侧不需要）。

### 阶段 4：桌面与发布（M6）

**状态：✅ 主体完成（`25fa9e66`、`afabe537`，后续三批：`04ab2448`、`2ece2ecd`、`88454de3`；
能力复核与 4 处桌面缺口 `92605cd4`、白屏根因 `7c938a74`、冒烟门槛 `c7ac4824`）。**
剩下两项**都是所有者决定、不是工程缺口**：定版本与渠道、三平台干净环境安装验收（§5.1）。

- **已完成**：`apps/desktop` 与 `apps/desktop-host` 的窗口、单实例、深链接、原生菜单、托盘（含无
  StatusNotifier 时的降级与诊断）、文件拖放、通知、外链打开、退出检查、品牌覆盖层、GitHub Releases
  自动更新（HTTPS-only 检查 → 下载 + 强制 `SHA256SUMS` 校验 → 征询 → 安装，`2ece2ecd`）、托盘降级
  （`ProbeTray` + `diagnostics/tray.json`）、`zeokeel://` 的三平台注册片段（入 `packaging/protocol/`）与桌面-宿主
  桥接层（私有凭据一次性投递，壳不再把令牌放进 URL，`04ab2448`；真机 xvfb 验证过：窗口几何、
  第二实例带深链接退出并聚焦、品牌页、`/assets` 转发、宿主端口 401、SIGTERM 干净退出）；Linux 打包
  （tar.gz + deb，含 desktop entry / `x-scheme-handler/zeokeel` / hicolor 图标 / man1 / `install.sh`）、
  darwin/windows 的 purego 交叉布局、tag 触发的三平台发布 workflow，以及 Linux 侧完成的 macOS 签名+公证
  （`rcodesign` + notary v2 HTTP）与 Windows `osslsigncode` 签名。执行说明见 [RELEASE.md](RELEASE.md)。
- **剩余（都需要所有者先定）**：
  1. **定版本与渠道**：`ProductVersion` 现为 `0.1.0` 且当前提交链上没有 tag（仓库里 96 个 `v0.6.x` 等是重启前
     旧历史的 tag，不可达）；tag 必须等于 `ProductVersion`（`release.yml` 校验）。发布渠道 = GitHub Releases（D16），是否同时发 deb 仓库、是否强制签名（`ZEOKEEL_REQUIRE_SIGNING=1`）
     未定。
  2. **三平台干净环境验收**：本阶段验收要求"安装包在三平台干净环境里完成 1.8 的旅程"，CI 只有 Linux runner（D24），
     macOS/Windows 的真机安装尚未跑。
  3. **`docs/RELEASE.md` §8 的待决项**：自动更新的首选资产（AppImage/dmg/MSIX/NSIS 是否补）、Linux arm64、
     根目录 `LICENSE`、Wails 运行时图标来源、Windows 安装器（绿色 exe 不注册协议）。
  4. **自动更新的重启与首选资产**：下载/校验/安装已实现（Linux deb 走 `dpkg`/`pkexec`、Windows 便携 exe
     原地换镜像失败回滚、macOS/tar.gz 交给桌面完成，见 `apps/desktop/PARITY.md` 偏差 4），但壳**不会自我重启**
     （安装后提示用户重开），且首选资产（AppImage/dmg/MSIX/NSIS）仍未产出——两者的取舍与上面的渠道决定绑在一起。

原始计划（保留以备对照；实际交付见上面的状态块与 [RELEASE.md](RELEASE.md)）：

- apps/desktop：对照 DSH Electron 宿主（12.8k 行）逐项实现窗口、托盘、深链接、单实例、原生菜单、文件拖放、通知、外链打开；apps/desktop-host（946 行）。
- 品牌覆盖层：外壳 `index.html`/favicon、ZeoKeel 品牌前端包、locale 文案覆盖；不改 DSH 前端包本身。环境变量 `DSH_*`（非 home 类）在此统一决定是否改名/双读。
- 三平台打包签名（Linux AppImage/deb、macOS notarize、Windows MSIX/NSIS）、自动更新（不指向 DeepSeek 的更新服务）。
- 验收：安装包在三平台干净环境里完成 §3 阶段 1.8 的旅程。

### 贯穿全程：沙箱与平台

**状态：✅ Linux 全覆盖 · Windows 验证面就位 · macOS 待真机。** Linux 上沙箱与子进程测试真实运行（真 bwrap + Landlock、真 PTY、真 flock、
真 user-systemd scope，见 D31）；Windows 侧按 D32 新增 `.github/workflows/windows-parity.yml`，在 windows-latest
上真实运行 4 个包的 `//go:build windows` 测试（`win32-process`、`sandbox-windows-acl`、`tool-pwsh`、
`ssh-helper-runtime`，共 25 条，`52d5a5be`），缺能力时以 `ENVIRONMENT MISSING` 与真实断言失败分标；**该工作流只是
验证面，不产出发布资产**（D24 的"产物由 Linux 构建"不变）。macOS 仍只有交叉 vet + Seatbelt profile 逐字符比对；
真机安装与 macOS ACL/Seatbelt 真跑仍需所有者确认（见 §5）。

- **Windows 验证**（`windows-parity.yml`）：ACL 授权形状（world deny 先于 capability allow、继承标志、幂等、
  revoke 只删 capability）、Job/ConPTY、CRT 描述符、pwsh 的 argv/编码/退出码、helper runtime 的 SEA 语义。
- **macOS**：Seatbelt profile 逐字符比对 + 真实越权用例（仍待真机）。
- 行为级互测：同一批越权命令（写工作区外、写 /tmp 外、网络、提权）在 DSH 与 ZeoKeel 下跑，拒绝结果/错误码/文案一致，三平台进 CI。

---

## 4. 每个包 / 每一波的工作流与验收门槛

**环境**（必做）：`/tmp` 是 5.8G tmpfs 且常被别的进程占满，所有 go 命令前：
`export GOTMPDIR=/root/.cache/zeokeel-tmp TMPDIR=/root/.cache/zeokeel-tmp`。
Linux 构建标签 `-tags gtk3`；跨平台 vet 用 `-tags purego`（Wails 的 buildguard 需要）。

**单个包**：
1. 读 DSH 源码 `src/` 与全部 `*.spec.ts`（DSH 源码只读副本：`/root/.cache/zeokeel-scratch/src/dsh/`；若丢失，按 PLAN.md 从 v0.2.3-alpha.3 重新取得，放到仓库外的固定位置）。
2. 按 PORTING.md §1 的形状落地：文件一一对应、Loader 行注册、配置 schema（schemastery，序列化必须与 DSH 一致）、Remote 方法（`gateway.Register/Unary/Stream`，`remote:"..."` 标签）。
3. spec → Go 测试；DSH 测真实行为的，Go 也测真实行为（真实 bwrap/Landlock、真实 bash、真实 PTY、`httptest` 代替网络）。
4. 需要和 DSH 字节对照的：写 `tools/dshgolden/*.mjs`（**只 import 已发布的 npm 包**，绝不运行 DSH 源码检出里的脚本），生成 golden 存 `testdata/`。
5. 写 `PARITY.md`：文件映射、已移植/未移植 spec 及原因、偏差（每条说明为什么 Go 只能这样）、状态 done|partial。
6. 在 `apps/cli/plugins.go` 空导入（保持排序）；依赖的服务未移植时**不要导入**（`main_test` 会报 "did not activate"）。

**一波结束的门槛**（全部通过才能提交；目标是"一条命令跑完、结论可复核"）：
```
make verify                 # gofmt + vet(purego) + parity(重生成 docs/PARITY.md) + wire-audit + capaudit
make verify-full            # 上面全部 + vet-gtk3 + cross-vet(darwin/windows) + 全量 test + race-hot
go test -tags gtk3 -race -count=1 ./...   # 或 make test / make race；偶发失败要查根因，不许放宽断言
go run ./tools/dshinv -check               # D22：标 done 却列未移植项即失败
make docs-targets                          # 文档里写的每个 make 目标都必须真实存在（改过 README/docs 时必跑）
make e2e-boot                              # 首屏逐字段轨迹比对，不得新增差异
make e2e-interop                           # 与已发布 DSH 的双向互通（无 DSH/node 时打印 skipped 并 exit 0）
make e2e-capabilities                      # 十三组能力端到端冒烟（真实 web profile + 令牌直呼 /api）
make e2e-remote-matrix / make e2e-tool-matrix  # 动过 Remote 面或工具面时必跑（同源矩阵，见 D37）
make e2e-desktop                           # 动过 apps/desktop* 或壳的反向代理时必跑（D35 + 正向对照自检）
make privacy                               # 发布前：隔离命名空间里断言只连回环
```
`make verify` / `make verify-full` 的覆盖、前置与实测耗时见 §6.1；每一步都能单独跑。
然后以 ZeoKeel 身份提交并推送 master（只推本仓库；其他仓库要先问）。

**并行代理的纪律**（经验教训）：
- 每个代理只改自己的包；必须改别人的包时改动最小，并在报告里列出。
- 代理被中断后，其产出视为**未复核**：检查是否有提示注入、意外的网络访问、意外的 exec、写到预期外目录、被放宽/跳过的测试，再决定采用。
- 测试临时目录必须用 `t.TempDir()` 或遵守 `TMPDIR`；不许在 `/tmp` 留垃圾。
- 不要删除不属于自己的 `/tmp/dsh-workspace-changes-*`（那是用户正在运行的 DSH）。

---

## 5. 待办清单（只剩"需所有者决定"与"环境限制"两类）

> 2026-12-04 第三次逐条核对：**本轮 A 类补测余量全部清零**（`core/agent-loop`、`api/session-controller`、
> `llm/llm-deepseek`、`subagent`、`subagent-codex`、`tool-subagent` 六包全部升 `done`，`84081399` 之后
> `make parity` = 398 已移植 / **3 部分** / 43 不做），因此下面**只剩人拍板的事与环境限制**；其余条目移入
> 本节末尾的「已完成」并注明依据（sha 或文件名）。判断依据是代码与各包 `PARITY.md` 的现状，不是提交信息。

### 5.1 需所有者决定（不阻塞发布，只差拍板）

- **发布定版本与渠道**：`ProductVersion` = `0.1.0` 且当前提交链没有 tag（tag 必须等于 `ProductVersion`，
  `release.yml` 会校验）；发布渠道 = GitHub Releases（D16），但"是否同时发 deb 仓库、是否强制签名
  （`ZEOKEEL_REQUIRE_SIGNING=1`）、首选更新资产要不要补 AppImage/dmg/MSIX/NSIS、壳安装后是否自我重启"这几项
  与版本决定绑在一起，见 §3 阶段 4 与 [RELEASE.md](RELEASE.md) §8。
- **三平台干净环境安装验收**：本阶段验收要求"安装包在三平台干净环境里完成 1.8 的旅程"，CI 只有 Linux runner
  （D24），macOS/Windows 的真机安装尚未跑（属环境限制，但要所有者安排机器）。
- **`LICENSE` 署名行**：仓库根 `LICENSE` 待确认署名行后补（现在由 `packaging/deb/copyright` 承载，
  见 [RELEASE.md](RELEASE.md) §8）。
- **内核 K-3 与内核 PR**：K-3 提案已写（[KERNEL-REQUESTS.md](KERNEL-REQUESTS.md) §3），内核侧 PR #7/#8 待合并；
  打 tag / 推送内核发布前须所有者确认一次（D18）。
- **`web_fetch` 是否拦私网**：[PRIVACY.md](PRIVACY.md) §5.3 —— 默认开启，且本地抓取器不拦私网/链路本地地址；
  文档给了两种改法（默认关 / 加地址闸门）与立即可用的 profile 补丁，取舍属产品决定。
- **DSH 互通是否进 CI**：`make e2e-interop` 已可一键复跑，进 CI 需装已发布 DSH npm 包 + node（会显著拉长 CI）。

### 5.2 环境限制（能力在支持环境下存在，本机/本 CI 拿不到证据）

- **Windows 真机首绿**：`.github/workflows/windows-parity.yml` 已在 windows-latest 真跑 25 条
  `//go:build windows` 测试（`win32-process`、`sandbox-windows-acl`、`tool-pwsh`、`ssh-helper-runtime`，D32），
  **首次真机绿尚未记录**；`sandbox-windows-acl` 的 Win32 侧（受限令牌、DACL/标签、`LockFileEx`）仍只有真机可证。
- **macOS 真机**：只有交叉 vet + Seatbelt profile 逐字符比对；`sandbox-exec` 真跑与真机安装未安排。
- **真实凭据 / 外部 CLI**：三个 subagent 适配器的 `real-product`/`nested-delegation` e2e（`ZEOKEEL_REAL_CODEX=1`
  等门控已就位）、`core/agent-loop` 的 `request-cache.e2e`（需真实端点）。
- **CUA 原生 helper（新，2026-12-04）**：`cua-macos`/`cua-windows` 的宿主半边（native-build、transport、
  Windows helper 租约、macOS 权限引导、失败文案）已移植并有 Linux 上的测试与交叉 vet；真实 Swift/C# helper 的
  构建/签名/启动、系统权限弹窗、AX/截图/输入、Stage Manager、命名管道与 WSL 互操作只能在 macOS/Windows 真机验证
  （包内 PARITY 的 B 类清单）。
- **SenseVoice 本地推理（C 类，2026-12-04）**：`speech-to-text-sensevoice` 的识别子进程在 DSH 里加载
  `sherpa-onnx-node`（原生 ONNX Runtime）；零 cgo 单二进制 + 不随包附带 Node（D9/D24）下不成立，宿主侧行为全部移植，
  本地转写缺失时按 DSH 错误路径回落 `deepseek-asr`（该包 PARITY 偏差 1 写清用户可见后果）。
- **forge 真实 provider（新，2026-12-04）**：`forge-github`/`forge-gitlab` 的 `gh`/`glab` 调用形态、GraphQL/REST
  请求体、错误分类与 diff/讨论解析都有 shim + httptest 断言；真实 `gh`/`glab` 认证与 GitHub/GitLab 网络属 B 类。
- **liveshare 真实 relay（新，2026-12-04）**：注册/探测/claim/转发读都在环回假 Relay 上跑通；真实 TLS/HTTP2 relay
  服务端行为属 B 类。
- **桌面会话手工验证**：WebKitGTK 是否需要通知权限回调、通知是否真弹出；带 StatusNotifier 宿主上的托盘图标与
  菜单（`ProbeTray` 降级与 `diagnostics/tray.json` 已就位）；`office-kit` 的容量组合已在本机真引擎上补齐，但
  部署形态的字体集仍需目标机确认。

### 5.3 已记录、不阻塞发布的小额偏差

这些不是"忘了做"，而是**已知差异**，每条都写在对应包 `PARITY.md` 里；要动时必须按 D29/§4 门槛走（会牵动字节对齐）：

- loader 的行键序（D12 的最后一块，2026-12-05 定界）：**配置子树已保序**，**行本身没有**。
  - 已保序：`config-editor` 写回时用 entry 自己的有序配置作模板（`loader.RestoreConfigOrder`），
    patch 文档只替换该行的 `config` 键、其余键的 YAML 文本原样保留；证据
    `TestWriteBackKeepsMemberOrderOfTheLayers`（写前 `second` 在 `first` 前，编辑后仍保持且编辑生效）。
  - 未保序：`include.PatchOptions` 是 `map[string]any`，行在进入 include 时键序就丢了，所以
    `StringifyEntryYAML` 只能按 canonical 形态写（`id, name`、其余排序、`config` 最后）。
    实测：把 `- name: …\n  id: …` 喂给 `ParsePatchList` 再 dump，输出变成 `id` 在前。
    注意 DSH 源码里**没有**这个 `sortKeys`（它只出现在 plugin-market 的索引），所以这确实是 Go 侧的选择。
  - 影响：只有"整份 patch 被重写"时该行的键序不同；**语义不变**（读写往返幂等、DSH 能读回、我们的读取
    也不依赖键序）。要修必须把 `PatchOptions` 换成有序行类型，牵动 loader 的 `Merge`/`disabled` 与全部
    调用点；在"字节布局 vs 结构风险"之间，这里选择记录而不是改造。

- `llm.MessageSource` 的 `rpcId`/`clientTimeZone` 等可选字段仍留在 `Raw` 里（**已核实不是差异**）：
  DSH 的 `MessageSource` 类型里也没有这两个字段，它们是 session-format v0 的 user-source 可选成员，
  Go 侧按原字节保留在 `Raw` 并原样写回（`session-format-v0-to-v1` 的 payload 校验同样接受），
  wire 形状由 `wireaudit` 守住（拦截 0）。

- **首屏 wire 差异只剩 D26 一类**（2026-12-04 收口）：`make e2e-boot` 现在是
  `body mismatches: []` + 4 条 wire 差异，全部是**分块而非内容**：`preload-grouping`、`boot-batch-membership`
  （entry/批次顺序，D26 已接受）与两条 `static-size`。后者已核实为**同一批字节的两种切分**——
  ZeoKeel 两个 `/plugins/` 响应是 2,394,416 + 7,911,884 = **10,306,300** 字节，DSH 是 3,396,414 + 6,909,886
  = **同样 10,306,300** 字节，只是模块被分到了不同的批次（批次归属由 Loader 的到达序派生，同 D26）。
  原 `settings/describe` 的两条 `key-order` 差异已修掉（见下）。
- **已收口：`settings/describe` 的命名空间成员序**（2026-12-04，`6e3d6e62`）。设置视图的 `value`/`base`/`user`
  改为**有序投影**（按表单声明序，等价于 DSH `resolveConfig` 解析默认值的对象序），`config-editor` 的继承层/
  覆盖层保留有序配置，`schema.meta.default`（如 `llm-deepseek` 的模型目录）按 DSH 字面量序输出，有序对象在
  `redact` / `interpolate` / `RestoreConfigOrder` 三条路径上都保序；`session-format` 新增 `FromPlain` 作为
  「Go 值 → 有序模型」的唯一转换。证据：`make e2e-boot` 的两条 key-order 差异消失，`packages/settings`、
  `api/settings-controller`、`boot/config-editor`、`llm/llm-deepseek` 全绿。

已收口（2026-12-05，D29 迁移完成，证据见各包 PARITY 与测试）：

- `deepseek-llm-api-extensions` 的 `cloneJSON` 不再丢嵌套键序：整体跑在
  `packages/session/session-format` 的有序值上（`*Object`/`[]Value`/JS 数字），
  `json.RawMessage`/`json.Marshaler` 顶层仍按紧凑字节保留、嵌套则重新解析为有序成员，
  Go map 物化为有序对象；`-0`→`0`、非有限→`null`。证据
  `TestPreparedFieldSerializesLikeJSStringify`（含多层嵌套、数组内对象、Unicode 键、
  `-0`/大整数/`1e21`/`0.1`/`1.5e-7`、控制字符与 `</t>`，与 node 的 `JSON.stringify`
  逐字节相等）及同文件的数字/映射/裸字节用例。
- loader 的有序配置对象（D12）：`third_party/include` 的 YAML reader 现在把每个 mapping
  读成有序 `session-format` 对象（行本身仍是 Loader 就地修改的 Go map，叶子 entry 的
  `config` 保序），`stringify` 按成员序回写；`third_party/loader` 的 `Interpolate`/
  `asMap`/`Clone`/`DeepEqual` 认识有序对象，`resolveEntryConfig` 用 map 视图做 schema
  校验再按输入序复原（不改 schemastery 的排序）；`cosmokit` 的 clone/deepEqual/
  volatile 走查同样接受有序对象。证据 `TestConfigKeepsItsYAMLMemberOrderThroughTheLoader`、
  `TestGoldenBaseWebApp`（出厂预设表保序）。
- `permission-presets` 的自定义排序已删除：表序取自配置（有序对象）的真实声明序，
  只有"配置是无序 Go map"时才退回 schema 默认表的声明序。证据
  `TestAdvertisesTableAndResolves`、`TestFoldBreaksBundleTies`、`TestCatalogEndToEnd`。

其余已收口（2026-12-04，证据见各包 PARITY 与测试）：

- `jobs-local.WaitAbortedError` 现在带 `ErrorCode() = "ABORTED"`（DSH `TOOL_ABORTED`）：
  `TestWaitAbortedErrorCarriesTheAbortedIdentity`。
- `cli-account` 的链接检查改用 WHATWG URL + UTS #46 IDNA（复用 `pluginmarketindex.ParseWHATWGURL`）：
  `TestTrustedLinkIDNAHosts`。
- dingtalk 的 Windows `guides` 联接不再走 `cmd /c mklink /J`，改为 `DeviceIoControl(FSCTL_SET_REPARSE_POINT)`
  的 junction（libuv `fs__create_junction` 等价实现，错误文案按 Node 的 `EPERM: … symlink '<t>' -> '<l>'`）；
  证据是 `link_windows_test.go`（本机无法运行，仅 `GOOS=windows go vet` 覆盖）。注：仓库里并不存在名为
  `current` 的联接，唯一的目录联接是 skill root 里的 `guides`。
- `mcp-manager`：`mcp-account` 的状态订阅改走 `OnStatus`，页面回调的 panic 也进聚合
  （`TestStatusListenerPanicIsAggregated`、`TestObservedListenerFailureIsAggregated`）。
- `subagent` 给外部 provider 的 `request.Signal` 是"启动作用域"（DSH 是子代理生命周期，记为偏差 11）；
  loader 的 volatile-only 更新若同时带 schema 外退役键则不提交也不重启；`mcp-manager` 直接注册在内核总线上的
  监听器不进失败聚合（改走 `OnStatus` 即纳入）。
- gateway 方法表随激活注册：控制器因依赖缺失 pending 时，DSH 静态描述符回 `gateway/service-unavailable`，
  ZeoKeel 回 `not found`（docs/INTEROP.md §7.1）。对齐需把各命名空间描述符改为随行静态注册、接收者调用时解析。
- **首屏两个"计数型"差异：已定证为 D26 的下游，不是独立缺陷**（2026-12-05 收口）。`remoteConnection/loginUrl`
  DSH 2 次 / ZeoKeel 1 次、`session/modelCatalog` DSH 4 次 / ZeoKeel 3 次，**响应体逐字相同**。证据链（实测）：
  1. 两边启动图的 **87 个 entry id 完全相同**，`immediately` 的 **13 个成员也完全相同**；
  2. 差别只在**顺序**：`dsh-api-session-controller` 在 DSH 里排第 84、在 ZeoKeel 里排第 8；
     `dsh-client-remote-connection` DSH 第 83、ZeoKeel 第 44；
  3. 顺序决定客户端把模块分成哪几批去请求（两边两个 `/plugins/` 响应是同一批字节的两种切分，见上条），
     进而决定前端插件的 apply 先后 —— 于是"哪一轮发 `status`/`loginUrl`/`modelCatalog`"不同，计数差 1；
  4. 因此这两条由 **D26（entry 顺序来自 DSH 的异步 ESM 到达序，Go 的 Loader 按树序同步起行）** 蕴含，
     不是可独立修复的缺陷；要改必须先复刻 Node 的模块解析到达序。
  另：2026-12-04 已证伪"注入行先后"假设（把 `__DSH_REMOTE_ACCESS__` 的注入行挪到 `__DSH_BOOT__` 之后，
  wire 差异净减 1，但计数不变）。

- Go 测试在 `TMPDIR` 残留 `dsh-subprocess-*`、`dsh-skill-office-*`：**本机最新一轮全仓抽样跑完为 0**。
  残余来自**未 dispose 就退出的测试进程/被 `kill` 的宿主**（两处的清理都挂在 ctx 卸载上：`subprocess` 的
  plugin cleanup 调 `RemoveEmptySpillDir()`，`skill-office` 卸载时 `RemoveAll`），不是某个夹具写错了目录。
  已补：`subprocess-local` 的 `TestMain` 结束后调 `RemoveEmptySpillDir()`，并加
  `TestRuntimeTeardownRemovesThePerProcessSpillDirectory` 钉住"卸载即删空目录"。实测 `bin/zeokeel` 收到
  SIGTERM 后两个目录都被删。若要更硬的保证，需要给测试进程装 exit hook（内核提案），或让每个可能建目录的
  测试二进制都像 `subprocess-local` 一样在 `TestMain` 里收尾。

### 5.4 已完成（本轮追加在前，2026-12-03 的核对清单保留在后；依据是代码/PARITY 现状，不只是提交信息）

本轮新增（2026-12-04 收尾）：

- **可选 bundle 全量移植（D4 修订收口，见 §1）**：20 个 `OPTIONAL_BUNDLES` 及其依赖全部落地；新包约 60 个
  （timeline、cua 家族与平台包、frame-forwarding、inspector 全家、liveshare 全家、forge 全家、translator/cot-translation、
  auto-review、speech-to-text 家族、plugin-market、worktree 家族、session-inspector/client-ui-stats 等）。
  期间修掉的真缺陷：office 预览重挂 token 零尺寸地址复用（`orphanGeneration`）、schemastery transform 数值类型、
  forge 轮询 lane 重复 fetch、forge-session shell-quote 转义、`RegisterBrowserOnly` 未被 capaudit 计为 Loader 行。
- **全量测试**：`go test -tags purego ./...` 在文档规定环境（`TMPDIR=/root/.cache/zeokeel-tmp`）下全绿；
  `go test -tags gtk3 ./apps/cli/`、各新包 `-race` 与交叉 vet（darwin/windows）均绿。

- **A 类补测清零、六个包升 `done`**：`core/agent-loop`（`1d1167bd` +111 例、`59938b47` 最后 54 条 → 342 个测试
  函数，修 4 处真缺陷）、`api/session-controller`（`b857928a`、`04b2d5e0`、`8a67fecd`、`c03f8ae6`、`4ace55ac`、
  `84081399` 六批，共修 13 处真缺陷）、`llm/llm-deepseek`（`9c49ae55` 未移植 9→3 条、`619cc584` runtime.spec
  152 例逐条对账）、`subagent` + `tool-subagent`（`71017f74`）、`subagent-codex`（`39b87c3d`）。
- **状态归一（D38）**：只剩 B/C/非宿主行为的 7 包升 `done`、partial 13→6，43 条清单条目重归类且**一条未删**
  （`0564256f`，[PARTIAL-CAPABILITY-AUDIT.md](PARTIAL-CAPABILITY-AUDIT.md) 第五版）；`experimental` 的
  liveshare/liveshare-protocol/llm-mock 补 skip PARITY 后"未开始"归零（`a628d905`）。
- **新门槛与对照工具**：`make e2e-desktop`（Xvfb 真跑 + 正向对照自检，`c7ac4824`）、`make e2e-remote-matrix`
  （162 方法运行时对照，`10c58949`）、`make e2e-tool-matrix`（6 模式逐字节，`1d52f725`）、`make privacy`
  （出站零违规，`bd25c59e`）、`make verify` / `verify-full` / `gofmt` / `race-hot` / `vet-gtk3` / `cross-vet` /
  `windows-parity` / `parity-check` / `docs-targets`（Makefile 42 个目标，`5a5670ff` + `c7ac4824`）；`capaudit` 自动发现 DSH
  源码且输出确定（`5364a8a5`），`wireaudit -matrix` 让审计与矩阵同源（`10c58949`）。
- **桌面真实缺陷**：Edit 菜单不可见 / 隐藏项空白行 / Settings 永久置灰 / macOS 日志目录（`92605cd4`）；
  白屏根因——壳的反向代理删了 `content-encoding` 又原样转发 gzip 体、并改写 101（`7c938a74`，D35）。
- **并发与回归**：三轮 `-race` 抽检（19 + 279 + 60 包）与全仓回归（前半 148 包 / 后半 166 包），修 1 个真
  DATA RACE + 4 个丢时序缺陷 + 1 处挂起掩盖（`27b834c0`、`8c79ba31`、`589fdb9f`、`01db3a93`）。
- **文档**：CHANGELOG / HANDOFF / README 同步（`31c4aeb7`、`d6553743`、`19dafab9`）；`docs/` 下的
  `PERFORMANCE`、`PRIVACY`、`DESKTOP`、`INTEROP`、`KERNEL-REQUESTS`、`REMOTE-MATRIX`、`TOOL-MATRIX`、
  `REGRESSION-*`、`RACE-SWEEP*`、`RELEASE-READINESS`（第二轮）等 `*.md` 全部入册（`a26694cf`、`bd25c59e`、
  `7c938a74`、`21f5207c`、`10c58949`、`1d52f725`、`0feab755`、`27b834c0`）；生成物在干净树重生成
  （`5364a8a5`、`5350f7e9`、`19dafab9`、`e828fb26`）。

以下是 2026-12-03 逐条核对后从清单移除、并保留为历史依据的条目：

- `agents` 服务的 Agent 接口统一 → 全部改用 `core/agent`，三处替身已删（`a69ade4d`、`715ce83f`）。
- client/modules 的 `DshClientManifest` 现为 `packagemanifest.DshClientManifest` 的类型别名；
  `SchemaNode`/`Volatile` 已改用 schemastery；`IsRemoteJSONValue` 只在 `typert/protocol` 一处（`a69ade4d`）。
- workspace-files、action-cards 的 seam → 真实 fs / `sandboxpolicy.Key` / sessions（`715ce83f`）。
- config-editor 的 `reconcileProfilePatches` 替身 → `app-boot.ReconcileProfilePatches`（`a69ade4d`）。
- web-deepseek-api 改为在 `cmdline.AppReady.OnReady` 里注册（模仿 DSH 导入时序）（`715ce83f`）。
- credentials 的环境变量回退 → `util/launch-environment` 启动环境快照（`90ba2e37`）。
- llm `ImageRequestTarget` / `ImageTargetAdapter` 已返回 error（`715ce83f`）。
- session-persistence-sqlite：组提交已实现（共享事务 + 每批 SAVEPOINT），Windows 发布改为
  `MoveFileExW(MOVEFILE_WRITE_THROUGH)` 写穿（`c1d24ddf`）。
- `ZEOKEEL_REQUIRE_INTEROP=1` 的测试侧接线 → `internal/testenv`，缺 node/rg/golden 时在该变量下直接失败（`da51c989`）。
- MCP OAuth 已收敛到 `authorization` 服务（`RegisterFlow`/`Begin`/`Commit`）（`b846a47d`）。
- `tool-bash` 非持久版已落地（`status: done`），`sandbox_permissions` 逐调用升级是严格加宽阶梯 + fail-closed，
  有真实 bwrap 的"区内成功/区外被拒"用例（`270c78ea`）。
- attachment 的 WebP 编码 → 纯 Go 的 VP8L 无损编码器（`packages/attachment/attachment-local/webp_encode.go`），
  字节经 `golang.org/x/image/webp` 与 libwebp 双向校验（`61a8b284`）；**VP8 有损编码已于 2026-12-03 补齐**
  （`webp_lossy.go`：关键帧、宏块 i16/i4、DCT/WHT、量化、布尔熵编码、跳过宏块、ALPH 走 VP8L），
  alpha 源现在与 DSH 一样按 85/75/60 出有损 WebP；量化参数由 libwebp 帧头反推、体积与画质对比见该包 PARITY。
- web-fetch-http 的 CJK 非法字节：**已复查**——差异确定为 x/text（WHATWG 解码表）与 Node（ICU）的解码结果不同，
  已写入该包 PARITY 作为已接受偏差；要逐字节一致需自带 ICU 表，本阶段不做。
- llm/llm、api/workspace-files 已由 partial 升 done（`6cb943d2`、`22ea0185`）；`ptc-runtime-node`、
  `test-support/session-snapshot` 也由 partial 升 done（`68f1c0b6`、`308ab919`）。
- **插件 enable/disable 热生效（"保存即生效"）已彻底修好（2026-12-04，`4668ad38`、`5cbe8c00`）**。三条根因与修法：
  (a) include 的过期配置回声原先按**内容相等**判定，A→B→A 的合法回滚被当成回声丢弃（`enable` 报
  `Application:overridden`，`apps/cli` 的 `TestWebProfileAppliesPluginEnablementWithoutARestart`
  在 `-race` 下 5/5 红）→ 改为**结构性**判定：`loader.EntryTree.Seq` 单调序列（每条已提交的树内变更
  在 hook 返回后 +1）随交付下传（`TreeCarrier.UpdateConfig(config, seq)`、`EntryTree.Mount`、
  `EntryGroup.UpdateAt`），`Entry.SaveConfig` 返回写入所推进到的序列，include 记录 `writeSeq`，
  "快照早于我的最后一次本地写入"即丢弃（`staleConfigLocked`）；patches 与 `writeSeq` 在同一把锁内发布。
  (b) `Entry.SaveConfig` 把**活 map** 交给提交钩子（钩子在 loader 锁外做 journal diff），与
  `Entry.update`/`EntryGroup.Create`/`syncOwnerLocked` 的锁内写在 `-race` 下报竞争 → 报告改成自带快照
  （`Options`/`Legacy` 深拷贝，`Entry.init` 取 `optionsLocked()`，`EntryGroup.updateAt` 的 id 扫描移进锁内）；
  `EntryGroup.Position` 在身份扫描后按 id 兜底。锁顺序未变（只有 loader.mu 一把，无嵌套新增）。
  (c) 证据：A→B→A 用例在 HEAD 上 3/3 红、修后 3/3 绿；`SaveConfig` 并发用例在 HEAD 上必红（DATA RACE）、
  修后 `-race -count=20`×5 绿；`third_party/include` 与 `third_party/loader` 的 `-race -count=20` 各
  200/200 绿；`apps/cli` 那条用例 `-race -count=5` 绿。详见 `third_party/include/PARITY.md` 4e 与
  `third_party/loader/PARITY.md` 8e/8f。
- **hmr 的 app-boot `recomposeProfile` 接线已完成（2026-12-03）**：`packages/boot/hmr` 的
  `RecomposeProfile`（`ReadProfilePatches` → `ReconcileProfilePatches`，`withResolution: false`）由
  `Plugin.Activate` 装到 `Hmr.Recompose`，与 DSH「`reconcileProfile` 直接调 app-boot」等价，不需要各 launcher
  注入；`plugin-manager` 的 `hmrActive` 门随之改成 DSH 的 `ctx.get('hmr') !== undefined`，插件启用/停用保存后
  **立即生效**（`application: applied`），只有没有 `hmr` 行的 startup-only profile 才仍报
  `restart-required`/`no-hmr`。证据：`packages/boot/hmr` 的 `TestRecomposesTheRunningProfileFromItsPatchFile`、
  `plugin-manager` 的 `TestSetPluginEnabledAppliesWithoutARestartWithTheHostRecomposer`、
  `apps/cli` 的 `TestWebProfileAppliesPluginEnablementWithoutARestart`；本包已由 partial 升 **done**。
- **loader 的 volatile 配置走就地提交（`9b2b8ce8`）**：新增 `config_diff.go`（按 schema 元数据豁免 volatile 字段、
  对象默认值、递归背边、未知键严格比较）与 `volatile.go`；`Entry.update` 的 volatile-only 分支重解析并
  `DeepEqual` 校验，成立则逐引用 `UpdateVolatile` 就地提交、有变化才发一次 `loader/volatile-update`；
  同时新增 `EntryChange`/`EntryTree.Commit`（Create/Remove/UpdateAt 同步报告，跨组 move 携带组成员）。
- **include 的"过期配置回声"与两条并发丢更新（`eadc0a9f`、`eb3490c9`）**：`sameConfig` 比较切片永远为
  false（守卫完全失效）→ 结构性判定；`work()` 读成功且同轮有 pending write 时补回 dirtyWrite；嵌套
  `SaveConfig` 与 reconcile 串行化；include 覆盖配置写回语义随 `345b91e0` 补齐（journal/commit/flush/read/write）。
- **config-schema 投影器与 16 处 Config 声明对齐（`8da9b0c4`、`87444951`、`962bd5f0`）**：app-boot 的
  `configschema_*.go` 是 DSH `config-schema/` 七文件 1:1 移植（`pattern.ts` 用自写 ECMAScript 子集），
  116 行投影中逐字节相同 94 → **113**；`hmr`/`sandbox-policy`/`tool-subagent` 三处 schema 分支改 `required`，
  `apps/cli` 的 `TestConfigSchemaProjectorMatchesDSHGolden` 转绿（RELEASE-READINESS §6.1 的确定性问题）。
- **app-boot profile 准入预检与只读 profile 解析（`34808c75`、`50aa48a2`）**：`prepareProfileEntries/Patches`、
  `evaluatePluginCompatibility`、npm semver 子集（403 组 golden 对齐 semver 7.8.5）、`PluginPackages` 升为
  `pluginPackages` 服务、`profile_resolution.go`（两段 BFS 闭包、first-wins、exports 子路径解析）。
- **能力缺口清零与豁免机读化（`bd6ed0b6`、`6fe7b790`）**：app-boot 补 `dshHomePath`/`dshPath` 两个服务键，
  plugin-manager 补三个事件；`tools/capaudit` 加 `SERVICE_WALK_EXEMPTIONS` 与 `acceptedGaps` 规则后
  「仅 DSH 有」的包 5 → **0**（其中 13 项按 D5 书面对账）。工具本身见 `6fe7b790`（295 包配对）。
- **全仓 carrier 缺陷审计（`a888e06e`）**：扫描 49 处读 `args[i]` 的监听器注册，确认 7 个包为真缺陷并修
  （`tool-web`、`ui-trajectory`、`tool-document`、`creation-recommendations`、`product-analytics`、
  `tool-subagent`、`api/remotes` 的远程审批/提问转发），记录见 [CARRIER-AUDIT.md](CARRIER-AUDIT.md)。
- **能力面审计（`make capaudit`）与能力冒烟（`make e2e-capabilities`）（`6fe7b790`、`12f7f2a4`）**：
  能力面对照工具 + 13 个功能面的端到端脚本（此后扩到 110 条断言：110 PASS / 0 FAIL / 1 KNOWN_GAP）。
- **A 类补测批次（`38ea465d`、`82d3f545`、`692467d1`、`b857928a`、`4eb78234`）**：`core/session`、
  `attachment-local`、`subagent-acp`、`sdk/client`、`spill-policy`、`tool-schedule`、`acp`、`bundle/headless`、
  `creation-recommendations`、`plugin-recommendations`、`session-log-export`、`ssh` 等升 `done`。
- **其余升 `done` 的包**：`deepseek-account`（`c49d4bd4`）、`session-log-deepseek`/`session-title-first-prompt-llm`/
  `session-query`/`session-query-sqlite`/`context/session-reference`（`93bd3be5`）、`agent-preset-registry`
  （`0bd049d5`）、`tool-document`（`66c1aaa8`）、`workflow-ptc`（`5270ed63`）、`plan-mode`/`tool-jobs`（`364a4d98`）、
  `mcp-manager`（`f28df915`）、`llm-pi-ai`（`06923130`）、`client/connection`/`client/hmr`/`third_party/hmr`
  （`01db3a93`）、`boot/hmr`（`5cbe8c00`）、`sdk/server`（`d817c198`）、`session-persistence-sqlite`（`d1a0119a`）、
  `subagent-claude-code`/`subagent-dsh-sdk`/`tool-subagent` 复核（`0d7c89f4`）。
- **Linux 沙箱逃逸/越权加固（`da3028cb`）**：`escape_linux_test.go`（921 行、17 个测试族）在真实 bwrap 0.12 +
  Landlock 上覆盖 8 类写入点、网络、提权与 grant 边界，共 164 条断言级用例；`sandbox-policy` 28/28、
  `sandbox-ssh` 6/6 复核为 1:1。
- **Windows 侧从"交叉 vet 过"变成"真机可验证"（`52d5a5be`）**：25 条 `//go:build windows` 测试
  （win32-process 10、sandbox-windows-acl 6、tool-pwsh 6、ssh-helper-runtime 3）+ `windows-parity.yml`（D32）。
- **桌面三批收尾（`04ab2448`、`2ece2ecd`、`88454de3`）**：私有凭据通路（壳内存持有 32 字节 → 一次性投递 →
  `authentication-desktop` 程序化挂载，URL 不再含 token）、拖放的页面半边（`zeokeel:file-drop`，不放宽 CSP）、
  托盘降级（`ProbeTray` + `diagnostics/tray.json`）、系统级协议注册（`packaging/protocol/` 三平台片段）、
  自动更新（HTTPS-only + 强制 `SHA256SUMS` + 回滚）、崩溃报告与登录 shell 环境等 6 项新补（39 例）。
- **端到端旅程与互通终验（`943cb38d`、`8524bda5`、`12f7f2a4`、`21f5207c`）**：真实 Chromium 首屏旅程
  （60 断言）、浏览器里真实一轮对话（43 断言 + 进程内假 Messages 端点）、能力冒烟（13 功能面，后扩到 110 条断言 / 1 个 KNOWN_GAP）、
  双向互通终验（`make e2e-interop`，3/3 绿，[INTEROP.md](INTEROP.md)）。
- **发布前门槛的 5 + 2 项（`962bd5f0`、`4e4be933`、`eb49630d`）**：第一轮快照 A/B 的确定性问题与抖动全部修掉；
  第二轮（快照 A `21f5207c` / C `92605cd4`）提出的 F1、F3、F4、F5、F6 分别由 `92605cd4` 前后的提交、
  `589fdb9f`、`8c79ba31`、`5364a8a5` 处理（见 §1「发布前门槛」；报告表格保留快照原样，是历史证据）。
- **首屏 `workspace/initializeDefault`**：本仓库已注册该 Remote 方法并有 e2e 用例
  （`packages/api/workspace-controller/e2e_test.go`，`013375ac`），而**两边客户端都不发起该调用**，不构成缺口。
- **`fileReferences/list` 的 lookup 冷解析**：`ApiSessionAgentController.Initialize` 用 `gateway.ConfigureLookup`
  把 `agent`/`session` lookup 叠加成"解析即 resume"，冷会话返回候选列表、会话确实不存在仍报 `session/not-found`
  （`agent_lookup_test.go` 5 条 + `configure_lookup_test.go` 4 条，`fff2f729`）。
- **`ZEOKEEL_REQUIRE_INTEROP=1` 的测试侧接线**、**CI 的非 root 权限用例与真实 ripgrep**、
  **`workspace-files` 的搜索集成测试**：见 `internal/testenv` 与 `.github/workflows/ci.yml`（`dd615910`）。
- **文档**：README 与 GETTING-STARTED（能力面对照结果、构建运行、验证命令、FAQ，58 个相对链接逐个核对，
  `87f9ca2d`）；能力审计第四版与 D 类清零的产物同步（`30641769`、`a01633b7`、`55fbe999`）。
---

## 6. 工具与脚本

| 工具 / 目标 | 用途 |
| --- | --- |
| `go run ./tools/dshinv`（`make parity`） | 生成 `docs/PARITY.md`（状态取自各包 PARITY.md）；`-check` 就是 D22 的门槛（标 `done` 却列未移植项即失败），CI 必跑 |
| `go run ./tools/capaudit`（`make capaudit`，`make capaudit-warn` = `-warn-only`） | **能力面对照**：DSH 包 vs Go 实现，按能力项（entry/subpath/export/export-type/service/event/remote/tool/config/command/skill）配对；门槛面出现「仅 DSH 有」即退出 1。DSH 源码**自动发现**（`-dsh` > `$DSH`/`$DSH_SRC` > 同级 clone > `node_modules` 所在 workspace 根 > `~/.cache/*/src/dsh`），找不到时列候选并退出 2；Remote 面还需 `frontend/node_modules`；产出 `docs/CAPABILITY-AUDIT.md`，重跑逐字节相同（`5364a8a5`） |
| `go run ./tools/wireaudit`（`make wire-audit`，`make wire-audit-strict`） | 线协议审计：DSH Typert 描述符 vs Go 网关注册；拦截项非 0 即失败、提示项只在 `-strict` 下失败；产出 `docs/WIRE-AUDIT.md` |
| `go run ./tools/wireaudit -matrix` | 导出「两边都有」的 Remote 方法清单（JSON），供 `tools/e2e/remote-matrix.mjs` 消费——审计与运行时矩阵**同源**，不会漂移（D37） |
| `tools/dshgolden/*.mjs` | 用 `frontend/node_modules` 里已发布的 DSH npm 包生成 golden（pi-ai、turndown、会话格式、xterm、typert、config-schema 等） |
| `tools/dshrecord` | 记录宿主 HTTP/WS 帧的代理（首屏参考轨迹由它录制） |
| `bash tools/e2e/boot-trace.sh` + `python3 tools/e2e/compare-boot.py`（`make e2e-boot`） | 首屏逐字节轨迹比对：空 home 起 ZeoKeel 录一遍首屏，与 `testdata/dsh/boot-empty-home.ndjson` 比对；响应体字段有任何差异即非零退出（键序/schema uid/D26 entry 顺序单列） |
| `tools/e2e/drive.mjs` + `compare.py` | Playwright 驱动前端，比对 Go 与 DSH 参考轨迹（早期做法，现由下面的旅程/首屏目标承担） |
| `tools/e2e/journey-first-run.mjs`（`make e2e-first-run`） | 真实浏览器旅程第一段：空 HOME 起宿主，走首屏→工作区→会话输入→远程登录面→交付路由→插件/设置页，60 条断言，失败非零退出 |
| `tools/e2e/journey-chat.mjs`（`make e2e-chat`） | 真实浏览器旅程第二段：发送 prompt → 用户消息上屏 → 助手文本逐块 → 工具卡片（真读工作区文件）→ 收尾回答，43 条断言；模型往返由 `tools/e2e/messages-mock.mjs`（只绑 127.0.0.1）承担，不触外网 |
| `make e2e-journey` | 上两段的组合目标（`e2e-first-run` + `e2e-chat`） |
| `tools/e2e/capabilities.mjs`（`make e2e-capabilities`） | **能力冒烟**：真实 web profile + 令牌登录直呼 `/api`（一元 + `/api/remote.mux` 流），把 13 组能力（会话/模型设置/工具/子代理/作业/计划待办/定时/团队/工作流/MCP/文档附件/插件/交付）端到端跑一遍（实测 110 PASS / 0 FAIL / 1 KNOWN_GAP，唯一 gap 是 DSH 产品面本无 `session/delete`），失败非零退出；假 Messages 端点承担模型往返，不触外网 |
| `tools/e2e/dsh-reads-zeokeel-session.sh` | 用已发布的 DSH 以 `DSH_HOME=<ZeoKeel home>` 启动并读回 ZeoKeel 写的会话（无 DSH 时 exit 0） |
| `tools/e2e/interop.sh`（`make e2e-interop`） | **互通终验**：上一条 + 反向（`dsh headless` 经本地假 Messages 端点 `tools/e2e/fake-messages-server.py` 落盘会话，ZeoKeel 读回且事件逐值相等）+ 三种编码（zstd 双向、明文 `.jsonl` 双向、两种 `encodingMismatch` 两边逐字相同）；失败非零退出，证据与已知限制见 [INTEROP.md](INTEROP.md) |
| `.github/workflows/windows-parity.yml` + `make windows-parity` | workflow 在 Windows runner（windows-latest）上真跑 4 个包的 `//go:build windows` 测试（`win32-process`、`sandbox-windows-acl`、`tool-pwsh`、`ssh-helper-runtime`，共 25 条），只做验证、不产出发布资产（D32）；`make windows-parity` 是同一批包的**本地半边**（`GOOS=windows` 交叉 vet + 交叉编译），真机证据仍只来自那个 workflow |
| `make ssh-helper` | 交叉编译 `apps/ssh-helper` 四平台制品并生成 `bin/ssh-helper/SHA256SUMS`（D10 的分发方式） |
| `make frontend` | 用 `npm ci` 装锁定的 DSH 发布包，再由 `tools/dshfrontend` 收集进 `frontend/dist`（前端产物不入库，D17） |
| `internal/gatewaytest` | Remote 方法 e2e 测试支架 |
| `DSH_SRC=<dsh 源码> python3 tools/ready.py` | 列出"依赖都已移植"的未开始包（判断依据：Go 目录下是否已有 PARITY.md），用来分派下一波 |
| `tools/desktop-probe/smoke.sh`（`make e2e-desktop`） | **桌面壳冒烟门槛**：Xvfb 里真跑 `bin/zeokeel-desktop`，断言首屏 DOM（`elements>500`、`bigBoxes>10`）、WebKit console 无异常、`/api/remote.mux` 拿到 101 且一帧进一帧回、窗口截图非纯白；证据落 `.local/desktop-probe/<tag>/`。每次先跑自检（正确/缺陷两个对照源必须一绿一红），`--break-gzip` 是端到端正向对照（门槛必须失败）。无 X/无 GTK 时打印原因并 exit 0（`--require` 可改成失败）。判读口径见 [DESKTOP.md](DESKTOP.md) §8 |
| `make build` / `make package-linux` / `make package-cross` / `make version` | 零 cgo 静态构建、Linux 包（tar.gz + deb）、darwin/windows 交叉布局、版本单一事实来源（`apps/desktop/version.go`） |
| `tools/e2e/remote-matrix.mjs`（`make e2e-remote-matrix`） | **Remote 方法运行时对照**：方法清单由上面的 `-matrix` 产出，ZeoKeel 与已发布 DSH 两个真实 web profile 各调一次最小合法请求，比 `{ok, code, body-shape-hash}`（形状骨架哈希 + 抹掉环境字面量的错误文案）；产出 [REMOTE-MATRIX.md](REMOTE-MATRIX.md)（288 方法：279 一致 / 0 仅状态码 / 0 不一致 / 2 两侧同样无应答 / 7 已解释） |
| `tools/e2e/tool-matrix.mjs`（`make e2e-tool-matrix`） | **工具面运行时对照**：两侧各起真实 web profile，回环假 Messages 端点截下模型请求体里的 `tools` 数组，6 种模式逐字段比对（名称与顺序、description、input_schema、分批、注入、结果 meta、`tool_choice`）；产出 [TOOL-MATRIX.md](TOOL-MATRIX.md)。内置比对器自检 5/5，换成 0.2.2-rc.5 参照会报 7 条并 exit 1 |
| `tools/privacy/egress-check.sh`（`make privacy`） | **出站零违规门槛**：`unshare -nm` + dummy 路由 + 不可达 DNS + 200 ms `ss` 采样，跑首屏与一轮对话（本地 mock），断言除回环外零连接零监听；自带负例自检（故意连 `192.0.2.1` 必须被抓到）。口径与逐条出站清单见 [PRIVACY.md](PRIVACY.md) |
| `tools/perf/baseline.sh`（`bash tools/perf/baseline.sh`，**不是 make 目标**） | **性能基线**：冷启动/首屏/内存/会话读写/搜索/单轮/构建产物一把跑出（脚本 + JSON + 表），并给已发布 DSH 的同项对照；产物落 `.local/perf/<UTC 时间戳>/results.json`，口径见 [PERFORMANCE.md](PERFORMANCE.md)（同时给墙钟与 schedstat CPU 时间，D36） |
| `tools/desktop-probe/`（`smoke.sh`、`wscheck.py`、`assert-report.py`、`break-gzip.py`） | 桌面探针：WebKitGTK 控制台探针 + Chromium 对照 + Xvfb 起壳截图；`--break-gzip` 复现白屏缺陷做**正向对照**（门槛必须失败）。根因、证据与版本要求见 [DESKTOP.md](DESKTOP.md)，判读口径见其 §8 |
| `go test ./tools/capaudit` | capaudit 自身的测试：临时目录里造一对最小 DSH/Go 包，覆盖每个能力的正例、必须**不**计数的反例（HTTP 头 `.set`、流 `.on('close')`、嵌套 Config 字段）与「无法判定」路径 |

### 6.1 门禁：`make verify` / `make verify-full`

`make help` 列出全部目标与一行说明（说明与目标同在 `Makefile`，不存在"文档里有、Makefile 里没有"的目标）。
交接后按提交大小选一档：

| 命令 | 覆盖 | 前置 | 耗时（4 核，编译缓存已热） |
| --- | --- | --- | --- |
| `make verify` | `gofmt`（目录 = `apps cmd internal packages third_party tools`，与 CI 的 static job 同一清单）+ `go vet -tags purego` + `parity`（重生成 `docs/PARITY.md`）+ `wire-audit` + `capaudit` | `frontend/node_modules`（`make frontend`）；`parity`/`capaudit` 需要 `DSH=<dir>` | **实测 50–80 s**（4 核、缓存热；冷缓存 2–3 min） |
| `make verify-full` | `verify` 的全部 + `vet-gtk3`（桌面壳口径，`-tags gtk3` + cgo）+ `cross-vet`（darwin/windows）+ `test`（`-tags purego`）+ `race-hot`（热点包 `-race`） | 上面全部 + GTK3/WebKitGTK 开发包；`gtk3` 与 `-race` 只在测试期开 cgo | **实测合计 10–15 min** |

单步耗时（同一台机器实测）：`gofmt` 5–15 s、`vet`（purego）15–45 s、`parity` ≈ 5 s、`parity-check` ≈ 1 s、
`wire-audit` 3–10 s、`capaudit` ≈ 5 s、`vet-gtk3` ≈ 46 s、`cross-vet` 1 min 50 s、`test`（purego）≈ 5 min、
`race-hot` 数分钟。
所有 `make -n` 只打印命令、不执行（`Makefile` 顶部的 `$(shell …)` 只做 `sed`/`git describe`/`git log` 读取）；
`verify`/`verify-full` 全程只读或幂等重生成文档，不改业务代码、不起浏览器、不触外网。

### 6.2 全部 make 目标（42 个；`make help` 是唯一事实来源）

`make docs-targets` 会双向校验：文档里写的每个 `make <目标>` 都真实存在，且每个真实目标都有 `make help` 说明。

| 分组 | 目标 |
| --- | --- |
| 构建 | `all`（= `build`）、`build`、`build-desktop`、`desktop`（兼容旧名）、`cli`（兼容旧名）、`frontend`、`icons`、`clean`、`distclean` |
| 打包发布 | `package-linux`、`package-cross`、`release-notes`、`version`、`ssh-helper` |
| 质量门禁 | `verify`、`verify-full`、`gofmt`、`vet`、`vet-gtk3`、`test`、`race`、`race-hot`、`cross-vet`、`windows-parity` |
| 对照与审计 | `parity`、`parity-check`、`wire-audit`、`wire-audit-strict`、`capaudit`、`capaudit-warn` |
| 端到端 | `e2e-boot`、`e2e-journey`、`e2e-first-run`、`e2e-chat`、`e2e-capabilities`、`e2e-interop`、`e2e-remote-matrix`、`e2e-tool-matrix`、`e2e-desktop` |
| 隐私与文档 | `privacy`、`docs-targets` |
| 其他 | `help` |

---

## 7. 已定决策（接手者直接照做，不要再问所有者）

下列事项已由负责人预先决定。确有新情况推翻其前提时，按"最接近 DSH 行为、最不泄露用户数据"的原则自行决定，并写进本节与对应 PARITY.md。

| # | 事项 | 决定 |
| --- | --- | --- |
| D1 | 行为对齐的总原则 | 与 DSH 不同的地方只允许两类：Go 语言无法表达（写进 PARITY 偏差）、本文 §0 的产品决定（数据根、遥测、品牌、插件模型）。其余一律照 DSH。 |
| D2 | 预设行引用本构建未包含的包 | 仅对"按本文明确不做的包"（experimental/*、vendor/im、动态 Cordis、插件市场）跳过该行并记偏差；其他任何原因都按 DSH 把预设标为 broken。 |
| D3 | 预设内置技能目录 | 原样内嵌 npm `@deepseek-ai/dsh-agent-preset/skills`（带 LICENSE），物化到 `os.UserCacheDir()/zeokeel/agent-preset/<ver>-<sha12>/`，`!!js` 求值器把 `createRequire(...).resolve('@deepseek-ai/dsh-agent-preset/package.json')` 解析到那里。 |
| D4 | experimental/*、vendor/im、typert/generator、apps/plugin-market-generator、apps/desktop-publisher | **2026-12-04 修订（用户："不仅是核心功能，而是所有功能对齐"）**：DSH 0.2.3 安装包随附、在插件管理里可开启的 20 个 `OPTIONAL_BUNDLES`（`dsh-official-bundles/src/bundles.ts`）及其依赖的全部 experimental 包**必须移植**，功能与 DSH 一致。**同日晚已完成**（见 §1「可选 bundle 全量移植」）：20 个 bundle 全部落地，各 bundle 包带发布 patch 校验与真实 Loader 组合测试；`cua-macos`/`cua-windows` 的宿主半边已移植，真实原生 helper 属 B 类。**2026-12-04 第二次修订（用户："补齐，和 dsh 能力和接口，还有包完全一致，但要适合 golang 的特性"）**：上面这份"仍不做"清单重新逐条裁定，结果见 [PACKAGE-COVERAGE.md](PACKAGE-COVERAGE.md)：① **browser-use\*（runtime + 两个 MCP provider + stagehand-native）、computer-use-cua-driver-\*、environment\*、hooks\*、webhook\*、llm-mock 全部移植**，其中依赖 Node/原生 npm SDK 的底层（浏览器驱动、桌面输入截图、执行环境 daemon）改用 **Go 原生实现替换**（`internal/browsermcp` 的 CDP+MCP 服务端、X11/Windows 原生输入截图、`apps/environment-daemon` 自解压制品），宿主契约与 DSH 一致、替换差异逐条写进各包 PARITY 偏差。② **IM（Satori）家族 9 包经所有者明确「不做」**，理由与三个 Go 侧障碍写在 PACKAGE-COVERAGE §4。③ 其余 16 包属"形态不存在"或"需要 JS 求值器/构建期工具"，逐包给了 Go 侧等价物与**用户可见后果**（PACKAGE-COVERAGE §3）。 |
| D5 | 动态 Cordis 插件（extensions/cordis-host-runner） | 不移植运行器，只实现 Remote 面并返回空清单/不支持。 |
| D6 | 插件管理（boot/plugin-manager）与插件市场 | 列出编译进来的行，支持启用/停用/改配置；**安装、卸载由 plugin-manager 返回 DSH 的"不支持"错误形状**（Go 单二进制没有 npm 安装运行时代码的路径）。**2026-12-04 随 D4 修订更新**：`boot/plugin-market` 的市场服务（自定义索引读取、详情、搜索、`plugin_market` 工具）已按 DSH 移植并随 `plugin-market-bundle` 挂载；`ui-plugin-market` 前端半边原样来自发布产物。 |
| D7 | 连接器外部 CLI（lark-cli、wecom-cli、tmeet） | v1 只使用用户 PATH 与 DSH 约定的 binDir 中已存在的 CLI，缺失时给出 DSH 原文的安装指引；不自动下载、不随包附带。 |
| D8 | terminal-bash 终端查询应答 | 移植一个最小的纯 Go DSR/DA 应答器，去掉"无终端仿真器"偏差。沙箱模式围栏：在 session 侧加一个提交前否决点（core/session 内实现，不动内核），恢复 DSH 语义。**（2026-12-03 已完成）** 应答器在 `terminal_protocol.go`，协议时序在 `session_protocol.go`；回复字节以已发布 `@xterm/headless` 6.0.0 录制的 `testdata/xterm-queries.json` 为准（`tools/dshgolden/terminal-queries.mjs`）。 |
| D9 | PTC 的 Node 版本 | 生产保持 DSH 的 engines 范围（`^24.22.3 || >=26.13.1`），不满足即按 DSH 报 PTC 不可用；测试中可放宽。不随包附带 Node。 |
| D10 | ssh 远端 helper | 已确认（2026-12-03）：**DSH 不下载 helper**——`SshConnection` 只取部署方安装好的 `helper` 绝对路径 + `helperHash`，helper 在 `hello` 里上报自身摘要，不一致即拒绝连接。因此不触发"内嵌上传"分支：客户端照抄该契约，分发侧由 `make ssh-helper` 交叉编译 linux/darwin × amd64/arm64 的 `apps/ssh-helper` 并生成 `bin/ssh-helper/SHA256SUMS`，部署时把对应制品传到远端固定路径并在 ssh 行填 `helper`/`helperHash`。细节见 `packages/ssh/ssh/PARITY.md`。 |
| D11 | message-feedback 顺序、exit_plan_mode 依赖、compaction 摘要错误 | 全部照 DSH：同会话 FIFO；按 DSH 声明可选注入；DSH 若向上传播中止则返回 error。 |
| D12 | 预设表/配置对象顺序 | **已完成（2026-12-05）**：`third_party/include` 的 YAML mapping 读成有序 `session-format` 对象、`stringify` 按成员序回写；`third_party/loader` 携带有序配置对象并在 schema 校验后按输入序复原（不改 schemastery 排序）；`permission-presets` 的自定义排序已删除，表序取自配置声明序。证据：`TestConfigKeepsItsYAMLMemberOrderThroughTheLoader`、`TestGoldenBaseWebApp`、`TestFoldBreaksBundleTies`。剩余：entry 行自身选项键仍按 `sortKeys` 序写出（§5.3）。 |
| D13 | M2 端到端用真实模型 | 仅当环境变量 `DEEPSEEK_API_KEY` 存在时运行（`-tags live` 或 `t.Skip`）；key 不落盘、不打印、不提交。没有 key 时用假 LLM + 录制回放。 |
| D14 | 平台优先级 | Linux 先行（开发机）；macOS、Windows 通过 GitHub Actions CI 真实运行沙箱与子进程测试，阶段 1 内建好 CI。 |
| D15 | 品牌与环境变量（M6） | 非 home 类 `DSH_*` 环境变量统一改为 `ZEOKEEL_*`，不再读取 `DSH_*`；文案用覆盖层替换，不改 DSH 前端包。 |
| D16 | 自动更新 | 更新源为 GitHub Releases（zeokeel/zeokeel）；不访问 DeepSeek 的更新服务。 |
| D17 | 前端产物 | 不入库；由 `make frontend` 从锁定的 npm 版本构建（现状）。 |
| D18 | 内核改动 | 在 zeokeel-kernel 开 PR；需要发布时打下一个 patch tag（v0.1.x）并升级 ZeoKeel。**打 tag/推送内核前仍须所有者确认一次**（不能代替所有者授权）。 |
| D19 | 推送 | 只推 zeokeel/zeokeel 的 master（或交接分支）；禁止 force push，除非所有者明确要求。 |
| D20 | wave 3h 未提交代码 | 已整体提交到交接分支 `wip/wave-3h`（见 §2）。接手者在该分支上修好审计问题、通过 §4 门槛后合并（fast-forward）进 master 并删除该分支。 |
| D21 | CI | GitHub Actions：Linux（**非 root** 用户运行一遍权限类用例，安装真实 ripgrep、bubblewrap、Node 24.22.3+，DSH 互通/golden 测试设为必跑，缺依赖即失败而不是跳过）；macOS/Windows 不占用 runner，改为在 Linux 上交叉编译 + 交叉 vet（见 D24），Seatbelt/ACL 的真实执行放到 D14 的后续安排里用 Linux 可做的等价验证（profile 逐字符比对）加上跨平台交叉测试覆盖。 |
| D22 | PARITY 状态校验 | `tools/dshinv` 增加检查：PARITY.md 标 done 但"未移植"列表非空即报错；CI 里运行。 |
| D23 | 本机 ripgrep | 开发机若 `rg` 不是真 ripgrep，安装官方 ripgrep 并让测试通过 `ZEOKEEL_RG`/PATH 找到它；不要把包装脚本当 rg。（2026-12-03 已在本机 `apt-get install ripgrep`，`tool-fs-search` 的 `TestIntegration*` 现已真实执行并通过。） |
| D24 | **禁止 cgo；CI 只用 Linux** | 产品代码一律 `CGO_ENABLED=0` + `-tags purego` 构建与测试；唯一例外是 `-race` 的测试插桩（竞态检测器必须链接 TSAN）。CI 只用 Linux runner：macOS/Windows 用交叉编译与交叉 vet（`GOOS=… CGO_ENABLED=0 -tags purego`）在 Linux 上验证；macOS 签名/公证也在 Linux 上用 HTTP notary 工具完成。`apps/desktop` 的 GTK/WebKit 构建属发布流程的桌面打包步骤，不进 CI。参见 `.github/workflows/ci.yml`。 |
| D25 | terminal-controller 的 `Drain` 与真实 PTY 测试同步 | 接受 Go 必需的两处偏离（2026-12-03）：① `Drain` 在 join provider 队列之外，用 `OutputPending` 探针做**有界 100 ms** 的“已收到未应用”等待——Go 的 reader goroutine 可在 read 与入队之间被抢占，DSH 的事件循环不会；无探针的 provider 保持 DSH 原语义。② 真实 PTY 的 e2e 改为按 shell prompt（受控 `PS1` marker）同步，而不是“看到输出文本就输入”——shell 分行 write + 行规程回显会把输入插进上一行中间，DSH 在面向命令的路径正是用 readiness 避开它；断言一条不减。 |
| D26 | 首屏启动图的 entry 顺序 | 接受与 DSH 的顺序差异并记录（2026-12-03）：DSH 的 entry 顺序来自其 Loader 异步 ESM import 的到达序（连 `inject` 依赖都不遵守），Go 的 Loader 按树序同步起行，无法复刻；且无行声明 `dsh.client.external`，顺序不承载模块图语义。其余字段（release/commit、每行 config 与成员序、url、rev、bootstrap batch）已逐字节一致，`apps/cli/web_boot_graph_test.go` 固化。 |
| D27 | M2 端到端与真实模型 | 按 D13 落地（2026-12-03）：默认旅程用脚本化 adapter（`packages/test-support/m2-journey`），真实模型旅程 `TestLiveM2Journey` 仅当 `DEEPSEEK_API_KEY` 存在时以 `-tags live` 运行，key 不落盘不打印；DSH 侧互通用**已发布 npm 包**（不是源码检出）以 `DSH_HOME` 读回 ZeoKeel 会话，写成可选脚本，不进 `go test ./...`。另外：DSH 默认 `compression=zstd`，未压缩的 `.jsonl` 会让 DSH 报 `encodingMismatch`，所以 ZeoKeel 的默认必须写 zstd（已有 `none` 变体做对照）。 |
| D28 | Remote 线形状的机器检查 | `make wire-audit`（`tools/wireaudit`）从 DSH 发布产物的 Typert 描述符读出参数顺序、线名与结果的 JSON Schema（描述符没写 schema 时读同一文件里对应的 zod 常量），与 Go 的 `gateway.Unary/Stream` 注册逐项配对；**拦截项**（结果/参数形状不同）非 0 即失败，**提示项**（多一个键/少一个可选键）只在 `make wire-audit-strict` 下失败。仅 DSH 有的 9 个方法全部属 D5 的动态 Cordis 运行器面（`dynamicCordisRunner/*`），因此「真缺口 0」是可复核的结论而不是口径侥幸（`25fa9e66`、`f28df915`；2026-12-04 可选 bundle 收口后 Go 注册 162 → 288）。 |
| D29 | 有序 JSON 的单一实现 | 任何需要保留 JS 属性序的 JSON 一律用 `packages/session/session-format` 的 `Value`/`*Object`/`ParseJSON`/`Stringify`（JS 语义：自有键序、`JSON.stringify` 的数字与转义规则、`-0`→`0`、非有限→`null`、`undefined` 成员省略），**不再新造第二层实现**；`session-snapshot` 的 `normalize.ts`/`identity.ts` 已整体跑在它上面并与 DSH 逐字节对齐。适用范围：loader 的配置对象（D12）、`deepseek-llm-api-extensions` 的 `cloneJSON`（影响请求字节）、`permission-presets` 的表序。**迁移已完成（2026-12-05）**：适用范围三项全部落地 —— `deepseek-llm-api-extensions` 的
`cloneJSON`（`TestPreparedFieldSerializesLikeJSStringify` 与 node 逐字节对拍）、loader 的配置对象
（D12，`TestConfigKeepsItsYAMLMemberOrderThroughTheLoader`）、`permission-presets` 的表序
（`TestFoldBreaksBundleTies` 等）；没有新增第二套实现，`session-format` 只新增了
`Members`（读有序对象/Go map 的统一入口）。 |
| D30 | 插件配置"过期回声"的判定 | 用**结构性**判据，不用内容相等：`loader.EntryTree.Seq` 是单调序列（每条已提交的树内变更在提交钩子返回后 +1，且只能在那之后 +1），随交付链下传（`TreeCarrier.UpdateConfig(config, seq)`、`EntryTree.Mount`、`EntryGroup.UpdateAt`）；`Entry.SaveConfig` 返回写入推进到的序列，include 记 `writeSeq`——"快照早于我的最后一次本地写入"才丢弃（`staleConfigLocked`），否则照常应用。理由：内容比较会把 A→B→A 的合法回滚判成回声（`Application:overridden`）。另：提交钩子拿到的报告必须是**自带快照**（活 map 一旦逃出 loader 锁就是 `-race` 数据竞争）（`4668ad38`、`eadc0a9f`、`eb3490c9`）。 |
| D31 | Linux user-systemd scope 沙箱壳 | 按 DSH 的形态实现，**不接受"环境不具备"作为跳过理由**：`__subprocess-scope-bootstrap` 隐藏子命令（argv 定位 launch-request → 清 `FD_CLOEXEC`/`O_NONBLOCK` → `syscall.Exec`，失败写 `startup-error.json` 并 exit 127）+ `linux-scope-selector` 的四种探测触发状态机（first / scope-not-started / new-listener / launcher-changed）+ `SystemdScopeOwner`（`systemctl kill --kill-who=all`、TasksCurrent 轮询退避、空 range `systemctl stop` 回收、establishment 期 direct 兜底、host-exit KILL）。默认 Linux spawn/terminal 路径按 launch 判定走 `systemd-run --user --scope --quiet --collect`；只有真没有 user manager 的宿主才走 DSH 的 fallback 并以"环境不支持"skip（`5ca36e33`，D 类最后一条缺口）。 |
| D32 | Windows runner 改为**验证面**（D24 的修订，不是推翻） | 新增 `.github/workflows/windows-parity.yml`：在 windows-latest 上真跑 4 个包的 `//go:build windows` 测试（ACL 授权形状、Job/ConPTY、CRT 描述符、pwsh 的 argv/编码/退出码、helper SEA 语义，共 25 条）。**不产出发布资产，不改变 D24 的"发布产物一律在 Linux 上零 cgo 构建"**；顺序是 probe（探测 pwsh/go/OS build/管理员级别）→ vet → 逐包 test（断言指定测试名确实 PASS）→ Classify（缺能力时以 `ENVIRONMENT MISSING` 失败，与真实断言失败分标），不用 `continue-on-error`，四个包全跑完再汇总（`52d5a5be`）。 |
| D33 | 能力面审计的豁免规则 | `tools/capaudit` 只承认两类豁免：**(a)** DSH 自己标了 "not a service" 的引导值/访问器（`SERVICE_WALK_EXEMPTIONS`，照抄 DSH 的 `scripts/gen-cordis-catalog.ts`，它们是启动方注入值、`inject` 够不到，缺了不算缺口）；**(b)** 已定决策覆盖的**具体**能力项（`acceptedGaps`，逐条列出；新增的能力项**不会**自动落入豁免）。另有三条口径：`export` 面只报告不进门槛（Go 命名惯例不同）、DSH `internal/*` 事件单列不进门槛、某面存在无法解析的 Go 注册时该面所有「仅 DSH」降级为"无法判定"而不是缺口（`6fe7b790`、`bd6ed0b6`）。 |
| D34 | 门槛必须带**正向对照自检** | 每个"跑通了"的端到端门槛都要同时证伪自己：`make e2e-desktop` 每次先跑两个对照源（正确源必须 PASS、缺陷源必须四条全中并给出 `SyntaxError \u001f`），`--break-gzip` 是端到端正向对照（门槛必须失败）；`make privacy` 自带"故意连 `192.0.2.1` 必须被抓到"的负例；`make e2e-tool-matrix` 内置比对器自检 5/5（换成 0.2.2-rc.5 参照会报 7 条并 exit 1）。理由：白屏那次 `e2e-journey` 全绿却漏掉了壳代理的缺陷——只测"能起来"的门槛会给出假绿（`c7ac4824`、`bd25c59e`、`1d52f725`）。 |
| D35 | 桌面壳反向代理的**编码与升级透传** | 壳的代理**不转发**渲染器的 `Accept-Encoding`（让宿主回明文）、`content-encoding` 不进 withheld 表、`upgrade`/`connection` 不再被删、WebSocket 101 直接透传。理由：删了编码头又原样转发 gzip 体，页面第一个字节就 `SyntaxError`（白屏）；删 `upgrade` 会让 Go 的 `ReverseProxy` 在 `ModifyResponse` 之后才比较升级 token，WS 永远 502。回归：`TestShellDoesNotForwardTheRendererAcceptEncoding`、`TestShellTunnelsWebSocketUpgrades` 加 101 透传断言、探针自检——去掉修复即失败（`7c938a74`、`c7ac4824`）。 |
| D36 | 性能口径 | 只报**可复跑**的数字：`tools/perf/baseline.sh` 一把出脚本 + JSON + 表；每项同时给墙钟与 **schedstat CPU 时间**（不受并发负载影响，是更可比的口径），并记录每阶段的 loadavg；与 DSH 的同项对照必须同机、同配方、同一时段，差距大的项（如页缓存冷启动 10 s+）单列说明（`a26694cf`、[PERFORMANCE.md](PERFORMANCE.md)）。 |
| D37 | 运行时对照与静态审计**同源** | `docs/REMOTE-MATRIX.md` 的方法清单只能由 `tools/wireaudit -matrix` 产出（审计与矩阵同一次扫描），**不得手工维护**；`docs/TOOL-MATRIX.md` 必须同时跑"对齐版本"与"版本偏移对照"（0.2.3-alpha.3 vs 0.2.2-rc.5），偏移差异单列、不算 ZeoKeel 的账（`10c58949`、`1d52f725`）。 |
| D38 | `partial → done` 的判定（状态归一） | 一个包只有在**剩余项全部是 B/C/非宿主行为、A 类为 0**时才能升 `done`（D22 的补充）；B/C 每条必须写**用户可见后果**；A 类存在即保持 `partial`。本轮据此把只剩 B/C 的 7 个包升 `done`（partial 13→6，`0564256f`），随后六包 A 类补测清零、**partial 归零**（`84081399`）。 |
| D39 | office-kit 的容量组合必须**真引擎** | DSH `outputs.spec`/`provider.spec` 里"必须有引擎才成立"的容量与并发组合，必须在**真实 Kit 引擎**上测（入参拒绝、输出限额、截止时间、缺字体、并发转换），不接受"环境不具备"当理由（同 D31 口径）；编辑器（DSH `OpenDocument`）改判 C/D4——发布的 Kit CLI 只接受 `capabilities\|render\|convert\|recalculate`，且范围内没有消费者（`55fbe999`、[PARTIAL-CAPABILITY-AUDIT.md](PARTIAL-CAPABILITY-AUDIT.md) §2.2）。 |
| D40 | 本地语音识别（sensevoice） | **2026-12-04 所有者决定"语音识别不用做"**：不随包附带 ONNX/sherpa-onnx 原生运行时；`speech-to-text-sensevoice` 的宿主面（注册、模型准备、子进程协议）已移植，本地推理按 C 类不做，语音输入走云端 `deepseek-asr`。 |

## 8. 给执行代理的标准任务说明（复制后填包名）

```
先完整阅读 /data/zeokeel/docs/HANDOFF.md §0、§4 和 /data/zeokeel/docs/PORTING.md，并严格遵守。
你的包（DSH → Go，同路径）：<列表，按依赖顺序>。
重点验收：<例如：某 Remote 方法与 testdata/dsh/boot-empty-home.ndjson 逐字节一致 / 真实沙箱下的行为>。
规则：不改 go.mod/go.sum；不提交、不推送；不运行 DSH 源码检出里的脚本；不访问外部服务；
只改自己的包，必须改别人的包时最小改动并在报告中列出。
完成标准：§4 的门槛在你的包和你改过的包上全绿；go test -tags gtk3 ./apps/cli/ 通过。
报告（≤600 字）：每包状态、给使用者的 Go API 摘要、偏差、范围外改动、测试结果、需要决策的问题。
```
