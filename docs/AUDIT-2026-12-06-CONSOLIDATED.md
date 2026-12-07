# ZeoKeel 全项目 Bug 审计总报告（2026-12-06）

> 审计方式：**7 个独立审计员按模块并行 + lead 独立复核**。每人有自己的写作用域与视角，lead 对关键结论做二次复现或反证。
> 基线：`git HEAD 21bd724`（工作树另有 10 个未提交修复，见 §0）。对标：DSH `v0.2.3-alpha.3`，
> 参照源码 = `frontend/node_modules/@deepseek-ai/dsh-*`（368 包）与 `docs/dsh-packages.json`（444 包）。

---

## 0. 一句话结论

**ZeoKeel 的"地基"是真的：盘面格式与 DSH 字节级互通（interop 3/3 实测全绿）、工具面 6 种模式逐字节一致、
插件装配 236 个 Loader 行零悬空、9 个连接器 0 空壳、核心引擎是忠实移植。问题集中在三类：
① 除 web 外的应用外壳从未被真实跑过（`--help` 与 ACP/SDK 启动必挂）；② 一批"已移植"的能力没有任何 bundle 挂载，
运行时不可达（31 个包）；③ 文档数字是过期快照且无核对机制。**

| 类别 | 数量 | 代表 |
| --- | --- | --- |
| **P0** | **3** | Windows 安装策略分支顺序错、ACP 无法启动、SDK 无法启动 |
| **P1** | **14** | `--help` 全线崩溃、网关零校验、job_kill 结算丢失、无代码签名校验 |
| **P2** | **24** | 品牌未覆盖、错误码自造、呈现层死码、占位目录权限等 |
| 已证伪/降级 | 6 | 前任审计或子代理的误判，lead 已用 DSH 实跑反证 |

**先说清楚三种"看起来像 bug、其实不是"的情况**（避免后续误修，详见 §6）：工作区读围栏、目录 0755、
`atomic-write` 不 fsync —— 这三条在 DSH 里**一模一样**，改了反而破坏互通。

---

## 1. P0（必须修，有真实复现）

### P0-1 Windows 静默升级：NSIS 安装器被当成"替换可执行文件"，安装器从不被执行

- **位置**：`apps/desktop/update_install.go:134`（`.exe` 分支）vs `:152`（`-setup.exe` 分支）
- **机制**：`switch` 按序匹配，`.exe` 是 `-setup.exe` 的超集且排在前面 ⇒ `-setup.exe` 分支是**死代码**。
- **lead 独立复现**（临时测试，跑完已删）：
  ```
  PlanInstall(AssetPath="ZeoKeel-0.8.0-win-x64-setup.exe", GOOS="windows")
  → KIND=replace-executable  COMMAND=""  ARGS=[]  TARGET="...\ZeoKeel.exe"
  ```
  期望：`install-package-command` + `ARGS=["/S"]`。
- **后果**：Windows 用户下载静默安装器，ZeoKeel 却把安装器**改名覆盖到 ZeoKeel.exe 上**——升级后程序变成
  一个安装器可执行文件。菜单"检查更新"因走 `PlanUpdateHelper`（另一函数）而侥幸正确，故长期未暴露。
- **为何没被测出**：`TestPlanInstallChoosesThePlatformStrategy` 无 setup.exe 用例；
  `update_helper_test.go:52` 的 setup.exe 测试测的是另一个函数。
- **修法**：把 `-setup.exe` 分支移到 `.exe` 之前（或 `.exe` 匹配加 `&& !HasSuffix("-setup.exe")`），
  并补断言 `Kind==InstallPackageCommand && Args==["/S"]`。
- 报告：`docs/AUDIT-2026-12-06-mod-desktop.md` P0-1

### P0-2 ACP 应用 100% 无法启动（`acp` profile 整体不可用）

- **位置**：`packages/boot/cmdline/index.go:101`（`internals` 缺 `Stdin`）、`:134-137`（`nil` 即报错）、
  `packages/bundle/acp-app/index.go:48`（`ExitOnStdinEnd`）
- **根因**：`internals = Streams{Stdout: os.Stdout, Stderr: os.Stderr}` —— **`Stdin` 从未赋值**；
  `SetInternals` 在非测试代码里只被 `packages/experimental/cua-mcp/stdio.go:209` 调用，
  **`apps/cli/main.go` 的启动器从不注入 stdin**。
- **lead 实测**：`--profile acp` → `acp (required)` 缺 `acpAppStartup`，startup failed，exit 1。
- **对照 DSH**：`dsh-cmdline/src/index.ts` 的 `internals` 直接是 `{stdin: process.stdin, …}`，
  **stdin 天生有值** ⇒ 这是移植遗漏，不是上游设计。
- **修法**：在 `apps/cli/main.go:392` 的 `ProvideCmdline` 前调 `cmdline.SetInternals(...)`，
  提供一个包 `os.Stdin` 的 `AppStdin` 适配器（`ReadableEnded()`/`OnceEnd()`）。
  ⚠️ `packages/acp/acp/index.go:113` 的 ACP 传输自己用 `os.Stdin`，是**另一套**；修完必须实跑
  一次 ACP JSON-RPC 握手，不能只看 boot 成功。
- 报告：`docs/AUDIT-2026-12-06-mod-integrations.md` F-01

### P0-3 SDK 应用 100% 无法启动（与 P0-2 同根因，独立入口）

- **位置**：`packages/bundle/sdk-app/index.go:71`（`ExitOnStdinEnd`）
- **lead 实测**：`echo '' | zeokeel --profile sdk` → `stdio app: no stdin is available`，exit 1。
- 与 P0-2 一并修复即可。报告：同上 F-02

---

## 2. P1（应修，影响真实用户或核心承诺）

### P1-1 四个随包 profile 的 `--help` 一律崩溃退出 1（lead 复现 + 根因定位）

| profile | `--help` |
| --- | --- |
| `web` | ✅ exit 0 |
| `headless` / `sdk` / `sdk-minimal` / `acp` | ❌ exit 1，`startup failed: N required plugins did not activate` |

- **根因链**：
  1. `packages/boot/cmdline/index.go:213 ParseCmdline`：help 属 commander 控制流 → `exit(0)` + `return nil`，
     **action 不执行 ⇒ 不 publish**（与 DSH 注释一致）。
  2. 三个 bundle 的 `StartupPlugin.Activate` 走完 ParseCmdline 即返回 nil ⇒ fiber **Active 但服务未提供**
     （诊断日志里 `include:headless-startup` 是 `state:'active'` 而 `services[].providers` 为空）。
  3. `packages/boot/app-boot/index.go:653 root.WhenIdle()` 后 `AuditStartupEntries` 判定 required 行 pending
     ⇒ 返回 `StartupError`。
  4. `apps/cli/main.go:610 <-session.ExitRequests()` **永远走不到**。
- **web 为何幸免**：有两处别人没有的短路 —— `apps/cli/main.go:316-325`（挂载前解析）与
  `:574-577`（`ErrHelp` → `return 0`），配套 `packages/bundle/web-app/startup.go:114 ErrHelp` 哨兵。
- **附带缺陷**：`ParseCmdline` 用 `Internals().Stdout`（`index.go:222`）而**忽略注入的 `StartupHooks.Stdout`**，
  help 文本无法重定向（单测可控性缺陷）。另有 5 条 `SettingsForms: nil pointer`
  来自 `packages/settings/settings/index.go:346` 的 recover，是二次伤害、会误导排障。
- **修法**：给 `cmdline` 加"终态成功"哨兵（照 `ErrHelp` 模式），`headless`/`sdk-app`/`sdk-minimal`/`acp`
  与 launcher 统一处理；`runProfile` 在收到 `StartupError` 时先非阻塞取一次 `ExitRequests()`。
- 报告：`mod-desktop.md` P0-2、lead `.tmp/audit/lead-findings-2.md` L-1

### P1-2 网关边界**完全不校验**描述符约束（枚举 / required / 额外字段）

- **lead 实测**（`session/prompt`）：
  ```
  mode:"bogusmode"  → ok:true accepted:true   ❌ 应为 gateway/input-invalid
  缺 mode（DSH required） → ok:true accepted:true   ❌
  加未知字段 bogusField:42 → ok:true accepted:true   ❌
  ```
- **量化**：DSH `dsh-api-*/lib/typert.host.js` 有 **51 处 `"enum":[...]`、254 处 `"required":[...]`**；
  `packages/api/gateway/remote.go` 里 **0 处**等价校验（`remote.go:566 typedDecoder` 只用 `encoding/json` 弱解码）。
- **危害**：`packages/api/session-controller/commands.go:809` 的 `if Mode=="steer" {…} else {…Followup…}`
  在 DSH 里安全（描述符已锁死两个字面量），Go 抽掉校验后**拼写错误会静默变成另一种投递语义**。
- **修法**：由描述符驱动生成 Go 侧校验表（`tools/wireaudit` 已有描述符读取器可复用），在 `typedDecoder` 后执行。
- 报告：`mod-api.md` F1

### P1-3 `job_kill` 撞并发结算时，结算通知必然丢失

- **位置**：`packages/jobs/jobs-local/index.go:502-513`（`Kill` 解锁后调 `killJob`）、`:514-533`
  （`cancelContained(cancel)` **执行期间不持锁**）、`:938-948`（`settle()` 在解锁后 `Emit`）、
  `packages/jobs/tool-jobs/index.go:563-571`（`onSettled` 早退，**早于** `:575` 的 suppressed 写入）
- **lead 逐行核实**：producer 在 `cancel` 回调里同步收尾（`packages/shell/tool-bash/index.go` 的 promotion 路径
  就可能这样做）⇒ 结算在 `Kill` 返回**之前**抵达 ⇒ 被 `killedByModel` 抑制且**丢掉延迟补投路径**；
  随后 `jobKill` 的 `Get` 只取投影、**不消费输出** ⇒ 模型既收不到通知也拿不到结果。
- **对照 DSH**：DSH `kill()` 纯同步单线程（`index.ts:598-612`），**不存在"抑制了但其实没讲"的窗口**。
- **修法**：`jobKill` 在 `Kill` 返回后必须 `Get` 并确认 terminal 且取走输出，否则撤销抑制；
  或把 `onSettled` 的早退分支调换到 suppressed 写入之后。
- 报告：`mod-tools.md` T3

### P1-4 `isUnclassifiedCancellation` 漏掉 `AbortError` 分支（把"用户按停止"记成工具失败）

- **位置**：`packages/core/tools/pipeline.go:887-897`；调用点 `:409`、`:483`
- DSH（`dsh-tools/src/pipeline.ts:782-790`）除"错误身份/cause 链"外**还认 `error.name === 'AbortError'`**；
  Go 只认 `context.Canceled/DeadlineExceeded`。`subprocess-local.AbortError` 即触发，两个调用点均可达。
- 报告：`mod-agent.md` P1-1

### P1-5 `compaction` 的 `LlmStreamCall bool` 取代判别联合，能写出自己拒绝回放的记录

- **位置**：`packages/compaction/compaction/types.go:62-65`、`compaction-basic/region.go:541`；
  校验侧 `payload_validation.go:101`。另 `rawOutput:[]` 被 `omitempty` 丢弃 ⇒ 与 DSH 有**字节级偏差**。
- 默认路径因上一跳拦空输出而安全，非默认 summarizer / 异常空输出可触发。
- 报告：`mod-agent.md` P1-2

### P1-6 MCP 工具调用超时被外层 `TOOL_TIMEOUT` 遮蔽（DSH 的 `MCP_TIMEOUT` 丢失）

- **位置**：`packages/mcp/mcp-client/tools.go:244`（多设了 `TimeoutMs`）。已复现。
- 报告：`mod-agent.md` P1-3

### P1-7 边界错误用 `gateway/internal` 掩盖真实原因

- 非法 `address.kind` → `gateway/internal` + `cannot encode an empty path segment`；
  DSH 应为 `gateway/input-invalid`。报告：`mod-api.md` F2

### P1-8 `INVALID_PROMPT_CONTENT` 是 Go 自造错误码（DSH 词汇表无）

- 整个 DSH 源码 0 命中却被加进公开的 `details.reason` 枚举。两名审计员独立命中（`mod-api.md` F3、
  `mod-tools.md`），且 evidence 互补：该分支实为死代码（前置 `ValidatePromptContent` 已拒），越界分支亦不可达。
- 报告：`mod-api.md` F3 + `mod-tools.md`

### P1-9 **31 个包注册了 Loader 行，但没有任何随附 bundle 会挂载 —— 运行时不可达**

- `experimental/**` 78 个目录中 12 个（~22.4k 行非测试代码）标 `status: done` 却不在任何 bundle：
  `environment`(4506 行)/`environment-local`/`environment-ssh`/`environment-ssh-config`、
  `browser-use-*`、`webhook*`、`hooks*`、`computer-use-cua-driver-*`。
- **lead 抽验**：`grep -rn 'dsh-environment\b' frontend/dist/bundles/*/cordis.patch.yml` → **0 命中**，
  而 `packages/experimental/environment/PARITY.md` 首行是 `status: done`。
- 同理 `lsp`/`lsp-stdio`/`tool-lsp` 三个包（PARITY `done`、DSH LOC 320/1757/439）**在任何 profile 里都没有行**
  （`--dump-config` 实测无匹配）——`lsp` 工具运行时不可达，只有单测在调。
  ⚠️ **但要公平**：DSH 的 58 个 `cordis.patch.yml` 里同样**没有一个**引入 lsp ⇒ 这是"上游存在但从不装配"的忠实移植，
  缺陷在**声明口径**（`已移植` 被读作"能力可用"），不在移植本身。
- 报告：`mod-integrations.md` F-03/F-04/F-05/F-06/F-07 + `mod-tools.md` T1

### P1-10 7 个连接器有完整实现但**没有任何 bundle 包**，用户永远装不上

- `dingtalk`(1748 行)/`feishu`(1323)/`wecom`(823)/`tencent-meeting`(897)/`notion`(169)/`linear`(169)/`tencent-docs`(169)。
- **实跑证据**：把它们的行手工插进 `base + web-app` 后，7 个在真实 `appboot.Boot` 下**全部 ACTIVE、无 warn**
  ⇒ 实现没问题，缺的只是一个 bundle 层。
- 注：`cli-account` 与 `upstream-skills` **在 base 层常挂，可用**。**9/9 连接器 0 空壳**（与"很多是空壳"的假设相反）。
- 报告：`mod-integrations.md` §一 + F-04

### P1-11 持久 bash/pwsh、time-context、tool-schedule 的预设行缺失 → 3 个模型可见工具不可达

- minimal 模式的"一致"是**同形不同物**。报告：`mod-tools.md` T2

### P1-12 `presentedResult` 用正则认 `promoted`（DSH 用规范值 `kind`），并丢 `meta.cwd`

- A/B 复现误判。报告：`mod-tools.md` T4

### P1-13 更新链路无 Authenticode / codesign 校验，仅同源 SHA-256；下载跟随重定向可绕过 HTTPS-only

- 报告：`mod-desktop.md` P1-2

### P1-14 启动失败诊断报告在 `logs/` 不可写时**静默丢失**，却打印 "Full diagnostics: <不存在路径>"

- `apps/cli/main.go:583` 用 `_ =` 吞掉返回值。
- **lead 定位到确切触发条件**（`logs/` 不可写；以 `nobody` + `chmod 0555 logs/` 复现）：
  ```
  报告正文被 dump 到 stderr，但 $ZEOKEEL_HOME/logs/ 保持空目录
  而末尾仍打印 "Full diagnostics: .../startup-*.log"（该文件不存在）
  ```
  `logs/` 可写时（如以 root 复核）报告会正常落盘，故措辞应为"不可写时静默丢失且提示误导"。
- **修法**：`if err := reportStartupFailure(...); err != nil { fmt.Fprintf(stderr, "%s: could not save the diagnostics report: %v\n", Name, err) }`
- 报告：`mod-desktop.md` P1-1、lead `lead-findings-2.md` L-13

> 其余 P1（README 数字失真、「缺口 0」口径漏洞、cordis-host-runner 自相矛盾）见 §4。

---

## 3. P2 摘要（24 条，详见各分报告）

| 域 | 条目 | 出处 |
| --- | --- | --- |
| API | `workspaceFiles/read/readBytes/stat` 不围栏（**DSH 同构，仅需文档化信任模型**） | mod-api F4 |
| API | 相对 `cwd` 解析成服务端进程 cwd（**DSH 原生 mkdir 语义**） | mod-api F5 |
| API | 无 uplink 流收 item 静默吞（与 DSH 一致） | mod-api F6 |
| Agent | `guard/timeout-policy` 的 `TimeoutMs==0` 与"未声明"不可区分 | mod-agent P2 |
| Agent | `compaction` 其余 2 条 | mod-agent P2 |
| Session | `session.lock` 是 0644（DSH 同为 `0666&umask`，但 DSH 注释自称 owner-only） | mod-session H-2 |
| Session | `atomic-write` 不 fsync（凭据/设置；**DSH 有同样的 TODO**，已声明） | mod-session H-5 |
| Session | sqlite 双进程首开竞态（整包跑失败、单独 `-count=5` 通过） | mod-session H-6 |
| Tools | 5 条：T6/T7/T8/T9/T10（见报告） | mod-tools.md |
| Tools | **呈现层整层无消费者**：`.PresentResult(` 非测试 0 命中，v4 schema 无 `view` 字段 ⇒ 整层死码 | mod-tools T5 |
| Desktop | macOS helper 不清 quarantine、不处理 `/Applications` 写权限，`ditto` 失败留半写 bundle | mod-desktop P1-4 |
| Desktop | P2×8（见报告） | mod-desktop.md |
| 品牌 | `zeokeel web` 的 `<title>` 仍是 **`DeepSeek Harness`**，favicon/manifest 全是 DSH；品牌覆盖只做在桌面壳 | lead L-3 |
| 品牌 | **system prompt 硬编码** `"You are an AI agent powered by DeepSeek Harness."`（`core/system-prompt/index.go:596-598`，默认开启、不可配置）⇒ 每次模型请求都如此 | lead L-3 |

---

## 4. 文档与声明：**部分失真**（`mod-docs.md`）

代码现实**比文档自述更好**，但 README 数字是过期快照且**无任何核对机制**。

| README 声明 | 实测 | |
| --- | --- | --- |
| 已移植 398 | **417** | ❌ |
| 部分移植 3 | **0**（三个包首行都是 `status: done`） | ❌ |
| 不做 43 | **27** | ❌ |
| 偏差 1877 条 | **2037 条（324 包）** | ❌ |
| capaudit 配对/未实现 348/96 | **364/80** | ❌ |
| 无法判定 160 | **164** | ❌ |
| Remote 一致 275 / 无应答 6 | **277 / 无法调用 4** | ❌ |
| 包总数 444、Remote 端点 297、工具面 6 模式 | 一致 | ✅ |

- **根因**：`Makefile:385-403` 的 `make docs-targets` 只校验"文档提到的 make 目标存在"，**完全不看数字**。
  仓库自己知道正确值（`docs/PARITY.md:5`、`docs/HANDOFF.md:89` 都写 417），只是没人回写。
- **「能力缺口 0」口径有洞**：`tools/capaudit/main.go:454-460` —— 某面只要有 1 个"无法静态解析"的 Go 注册，
  该面**全部**"仅 DSH 有"条目就被降级进 `Uncertain`、不进门槛。**实测吞掉 67 个能力项 / 15 组**，
  而报告只显示 12 条就截断（`report.go:313`）。
- **`cordis-host-runner` 自相矛盾**：`PARITY.md:1` 是 `status: done`，同文件 `:9` 写 `**Status: partial.**`，
  另有 13 项 acceptedGaps —— 违反 `CONVENTIONS.md:46`。
- **正面证据**（支撑"实现是真的"）：5 个 profile `--dump-config` 展开 **236 个 Loader 行** vs 二进制注册表 332 行名，
  **悬空 0**；抽验 12 个 `done` 包 **11 个真实现**，未发现空函数/`return nil`/只有类型的假移植。
- **`make e2e-boot` 默认直接失败**：`tools/e2e/boot-trace.sh:60` 把 `GOTMPDIR` 硬编码到 `/root/.cache/zeokeel-tmp`
  （本机只读）；绕过可跑，但**4 条 wire 差异仍 exit 0**，与 `README:52-53`「差异即非零退出」不符。

---

## 5. 审计员之间/与前任审计的**分歧与改判**（重要，防误修）

| # | 原结论 | 改判 | 依据 |
| --- | --- | --- | --- |
| 1 | `workspaceFiles` 读不围栏 = P0 移植遗漏 | **P2，DSH 同构** | DSH `src/index.ts:521` 的 `locateFile` 同样不 `confine`；其 `stat` JSDoc 明写 *"files outside it are allowed"*；`confine` 在 DSH 里也只有 `list` 一处调用。lead 复核鉴权面与 DSH 等同（单 owner Peer、无 cookie 401） |
| 2 | home/profile 目录 0755 = P1 | **P3/信息项，与 DSH 完全一致** | lead 用**已发布 DSH 实跑对照**：DSH 的 home/profiles 也是 755、storages 也是 700 |
| 3 | `atomic-write` 不 fsync = 缺陷 | **已声明，DSH 有同一 TODO** | DSH `atomic-write/src/index.ts:76,86` 逐字相同 |
| 4 | `lsp` 工具不可达 = ZeoKeel 漏接线 | **声明口径问题**（DSH 也从不挂载） | 58 个 `cordis.patch.yml` 中 0 个引入 lsp |
| 5 | `job_kill` 的 `suppress→redeliver` "是 bug" | **该函数本身正确**；真 bug 在**抑制早退顺序**（P1-3） | lead 逐行比对 DSH `index.ts:336-352`，删除+重投一致 |
| 6 | 全量 `go test` 3 个 FAIL | **假红，环境所致** | loadavg 18.7–19.8/4 核；`taskset -c 0` 隔离复跑全部转绿（11.19s vs 预算 30s） |

**非缺陷但值得改工程习惯**：`packages/mcp` 等包在只读 `$HOME` 下测试假红；`tools/e2e/*.sh` 的
`GOTMPDIR` 默认值不可写；`tools/{dshinv,capaudit,wireaudit}` **直接覆写 `docs/` 生成物**（无 `-out` 参数），
本轮两名审计员因此误改并已 `git checkout` 还原，建议加 `-out`。

---

## 6. 实测**通过**的关键门槛（不该被上面的问题掩盖）

| 检查 | 结果 |
| --- | --- |
| `go build -tags purego ./...` | ✅ |
| `GOOS=windows` / `GOOS=darwin` 全仓 build | ✅（398 包） |
| `go run ./tools/dshinv -check` | ✅ `parity: ok（444 包；偏差 2037）` |
| **`tools/e2e/interop.sh`（DSH ↔ ZeoKeel 双向）** | ✅ **3/3 全绿**：zstd 双向、plaintext 双向、两种 encodingMismatch 文案**逐字相同** |
| 工具面 6 模式（33/34/2/1/38/37） | ✅ 名称/顺序/描述/input_schema 逐字节一致 |
| `make verify / vet / gofmt / parity-check / wire-audit / capaudit-warn / build / privacy / ssh-helper` | ✅ 全绿 |
| 匿名 `/api/*` | ✅ 401 |
| v4 盘面格式 | ✅ 帧校验 = XXH64-low32 且真被校验；JS 数字格式化 13/13、键序 4/4 逐字节相等；v5 头拒绝文案与 DSH 一字不差 |
| 会话恢复（垃圾字节/截断/SIGKILL/陈旧锁/跨进程 writer-held/200 并发） | ✅ 全部正常 |

---

## 7. 建议修复顺序

1. **P0-1**（改分支顺序 + 补断言，10 分钟）
2. **P0-2/P0-3**（`SetInternals` 注入 stdin，修完实跑 ACP 握手）
3. **P1-1**（`--help` 哨兵，统一 4 个 profile）
4. **P1-2**（网关描述符校验，可先覆盖 51 个 enum + 254 个 required 中的高频面）
5. **P1-3 / P1-4 / P1-5 / P1-6**（工具与引擎语义，逐条补回归测试）
6. **P1-9 / P1-10 / P1-11**（装配与可达性：决定"要么挂载、要么把 PARITY 改成不可达"）
7. **P1-12 / P1-13 / P1-8**（呈现层与安全）
8. **文档**：把 `make docs-targets` 升级为"数字核对"，重跑生成器回写 README；`capaudit` 修口径并去掉 12 条截断。

---

## 附：分报告索引

| 模块 | 文件 | 审计员 | 结论 |
| --- | --- | --- | --- |
| API / 网关 / Remote / 会话控制器 | [AUDIT-2026-12-06-mod-api.md](AUDIT-2026-12-06-mod-api.md) | aud-api | P0=0 P1=3 P2=3 |
| Agent 引擎 / 工具流水线 / LLM / 压缩 | [AUDIT-2026-12-06-mod-agent.md](AUDIT-2026-12-06-mod-agent.md) | aud-agent | P0=0 P1=3 P2=3 P3=2 |
| 会话持久化 / 格式 / 迁移 / 恢复 / fs | [AUDIT-2026-12-06-mod-session.md](AUDIT-2026-12-06-mod-session.md) | aud-session | P0=0 P1=1 P2=3 |
| 工具面 / subprocess / terminal / mcp | [AUDIT-2026-12-06-mod-tools.md](AUDIT-2026-12-06-mod-tools.md) | aud-tools | P0=1(改判) P1=4 P2=5 |
| 桌面壳 / CLI / 升级 / 打包 / CI | [AUDIT-2026-12-06-mod-desktop.md](AUDIT-2026-12-06-mod-desktop.md) | aud-desktop | P0=2 P1=5 P2=8 |
| 连接器 / 装配 / experimental / PTC | [AUDIT-2026-12-06-mod-integrations.md](AUDIT-2026-12-06-mod-integrations.md) | aud-integrations | P0=2 P1=6 P2=7 |
| 文档声明一致性 | [AUDIT-2026-12-06-mod-docs.md](AUDIT-2026-12-06-mod-docs.md) | aud-docs | P1=4 P2=5 |
| lead 独立探测原始记录 | `.tmp/audit/lead-findings-2.md` | lead | L-1…L-12 |
| 前任审计（同日，三份） | [behavior](AUDIT-2026-12-06-behavior.md) / [runtime](AUDIT-2026-12-06-runtime.md) / [crossplatform](AUDIT-2026-12-06-crossplatform.md) | 前一轮 | 其 P0 多数已修 |
---

## 8. 修复进展（TDD，2026-12-06 第二轮）

方法：每条先写**失败测试**（红），再改实现（绿），最后跑全包与全量回归。证据包括真实二进制端到端复测。

| 编号 | 缺陷 | 状态 | 测试 | 改动 |
| --- | --- | --- | --- | --- |
| **P0-1** | Windows NSIS 安装器被规划成 replace-executable | ✅ **已修** | `update_install_test.go` 新增 `windows NSIS installer` / `… on a non-windows host` 两用例；修前红（`kind = "replace-executable"; want "package-command"`） | `update_install.go`：把 `-setup.exe` 分支移到 `.exe` 之前（原分支为死代码） |
| **P0-2/P0-3** | `acp` / `sdk`(含 `sdk-minimal`) 无法启动 | ✅ **已修** | `cmdline_test.go` 新增 `TestProcessInternalsProvideStdin`、`TestDefaultInternalsCarryStdin`；修前编译失败（API 不存在） | `cmdline/index.go` 新增 `DefaultInternals()`/`ProcessStdin()`（包 `os.Stdin` 的 `AppStdin`），`apps/cli/main.go` 在挂载前 `SetInternals` |
| 附带 | `--profile sdk` 打 5 条 `SettingsForms: nil pointer` | ✅ **已修** | `config-editor/entries_noloader_test.go` `TestEntriesWithoutALoaderServiceIsEmpty`；修前 panic（用临时 `runtime.Stack` 取证：`ConfigEditor.Entries` → `e.loader()` 为 nil） | `config-editor/index.go`：`Entries()` 先判空 loader |
| **P1-1** | 4 个 profile 的 `--help` 崩溃 exit 1 | ✅ **已修** | `cmdline_test.go` 新增 `TestParseCmdlineReportsHelpAsATerminalOutcome`、`…RejectionWithItsExitCode`、`…SucceedsAfterTheAction` | `cmdline` 新增 `ErrTerminal`/`TerminalError`/`TerminalExitCode`/`TerminalActivation`；三个 bundle 视终态为正常结束；`apps/cli/main.go` 识别 `TerminalExitCode` 与 `TerminalExitError` |
| **P1-14** | 诊断报告写失败被 `_ =` 吞掉 | ✅ **已修** | 以 `nobody` + `chmod 0555 logs/` 复现（报告 dump 到 stderr 但文件不存在） | `apps/cli/main.go`：保留返回值并打印 `could not save the diagnostics report: <err>` |
| **P1-4** | `isUnclassifiedCancellation` 漏 `AbortError` | ✅ **已修** | `cancellation_classification_test.go` 5 个子用例（cause / `context.Canceled` / `AbortError` / 无关错误 / 带 code 的 `HarnessError`） | `core/tools/pipeline.go` 新增 `AbortErrorName` 常量；判据补 `ErrorName()==AbortErrorName` 分支 |
| **P1-3** | `job_kill` 撞并发结算丢失通知 | ⚠️ **已定位根因，未完成** | 已写出复现测试，但竞态模型的时序假设需再标定 | 见下 |

### P1-3 的进展与未完成原因（如实记录）

已定位到**确切根因**（比审计报告更精确）：
`packages/jobs/jobs-local/index.go:538-543` 的 `killJob` 在 `cancelContained(cancel)` 返回后检查
`isTerminal(job.status)`，若已终态则仍返回 `jobs.KillRequested`。DSH 的 `killJob`
（`dsh-jobs-local/src/index.ts:500-509`）是**同步单线程**，producer 不可能在 `cancel` 内结算，
所以该分支在上游不可达；Go 的 `cancelContained` 并发执行，使该分支可达——于是 `tool-jobs` 的
`killedByModel` 抑制了一条 kill 结果**并未描述**的结算。

已尝试并**回退**的方案：改为返回 `KillAlreadyFinished`。这修好了全部 3 个既有回归测试，
但我的复现测试仍红——因为实测该场景下结算是在 `Kill` 返回**之后**才抵达（`onSettled` 的 `killed=true`），
并非我原以为的"在 cancel 期间"。因此正确的修法需要同时处理"结算晚于 Kill 返回"的窗口，
涉及 `killedByModel` 的生命周期（何时过期），需要一轮更细的时序标定，**不宜在未穷尽回归前合入**。
现状：该条目代码已回退到修复前，报告保留结论与根因分析，供下一轮直接续做。

### 验证结果

| 检查 | 结果 |
| --- | --- |
| `go build -tags purego ./...` | ✅ |
| `gofmt -l` | ✅ 无未格式化文件 |
| `go vet`（全部改动包） | ✅ |
| 改动包单测（desktop / cmdline / config-editor / headless / acp-app / sdk-app / core/tools） | ✅ 全 ok |
| `./apps/cli`（**HOME 可写**） | ✅ ok 45.9s |
| `./apps/cli`（HOME=`/root/.zeokeel` 只读） | ❌ 4 条失败——**修复前同样失败**（已用 `git stash` 对照证实），属环境限制，非回归 |
| 真实二进制 CLI 矩阵 | ✅ `--help`/`--version`/4 个 profile 的 `--help` 均 exit 0 且 stderr 为空；非法参数 exit 1；无参数 exit 1 |

### 环境注意事项（本轮踩到，供 CI 参考）

- 本机 `/root/.zeokeel` 在**只读文件系统**上，`./apps/cli` 的 4 条 web-profile 测试必须有可写 HOME；
  `HOME=<可写目录>` 即可全绿。但改 `HOME` 会连带改变 `GOMODCACHE` 默认值，
  必须同时显式给 `GOMODCACHE=/root/go/pkg/mod GOPATH=/root/go`，否则会触发重新下载全部模块。
- `packages/shell/tool-bash*` 的真实沙箱测试在 `HOME` 被改写后会失败（路径落在被改写的 home 下），
  用真实 HOME 跑则全绿——属测试对 HOME 的隐含依赖，建议后续显式用 `t.TempDir()`。

---

## 9. 第三轮修复（继续对比 DSH，2026-12-06 晚）

本轮全部先读 DSH 参照源码再写测试，避免"凭直觉改出偏差"。

| 编号 | 缺陷 | 状态 | DSH 依据 | 测试 |
| --- | --- | --- | --- | --- |
| **P1-2** | 网关不校验枚举/必填 | ✅ **已修（prompt 面）** | `dsh-api-gateway/src/index.ts:1605-1640`（`assertExactArguments` + `codec.create().parse`）+ `dsh-api-session-controller/lib/typert.host.js` 里 `strictCodec:{mode:'strict'}`、`"mode":{"enum":["queue","steer"]}`、`required:["requestId","sessionId","mode","content"]` | `prompt_mode_test.go`：越界模式 / 缺 mode / 合法值，3 个测试 |
| **P1-8** | `INVALID_PROMPT_CONTENT` 是自造码 | ✅ **已修** | DSH 的 prompt 词汇由网关 strict codec 报 `gateway/arguments-invalid`，attachment 层**没有**这个码（全仓 grep 0 命中） | `prompt_content_vocabulary_test.go`：`CodeOf()` 必须为空 |
| **P1-5** | `LlmStreamCall bool` 取代判别联合 | ✅ **已修** | `dsh-compaction/src/types.ts:52-66`：`llmStreamCall: true` 时 `rawOutput: ContentBlock[]` **必填**；未标记臂 `llmStreamCall?: never` | `summary_union_test.go`：标记臂必有 rawOutput / 未标记臂无该键 / 自洽性 |

### P1-2 的修复要点

只补 prompt 一个面（最有代表性、有真实语义后果的），而不是一次性铺 51 个 enum：

- `commands.go` 新增 `PromptModeQueue`/`PromptModeSteer` 常量与 `ValidatePromptRequest`；
- `index.go` 的 `Prompt` 改为调用它，错误码用 `gateway/arguments-invalid`（与 DSH 同类边界错误一致）；
- **真实 HTTP 验证**：
  ```
  mode=bogus   -> gateway/arguments-invalid "prompt mode \"bogusmode\" is not \"queue\" or \"steer\""
  mode 缺失    -> gateway/arguments-invalid "prompt mode is required; use \"queue\" or \"steer\""
  mode=queue   -> ok accepted:true
  mode=steer   -> ok accepted:true
  ```
- 剩余约 50 个 enum/254 个 required 面**未铺开**：建议按同一模式逐个补，或用 `tools/wireaudit` 的描述符读取器生成校验表（详见 §2 P1-2 建议）。

### P1-5 的修复要点

`omitempty` 是根因之一：`llmStreamCall:true` 时 `rawOutput` 为 nil 会被 `omitempty` 丢掉，
而会话格式校验器（`session-format-v0-to-v1/payload_validation.go:101`）恰好要求该键存在 —— 即"写出自己拒绝回放的日志"。
改为自定义 `MarshalJSON`/`UnmarshalJSON`：标记臂强制写出 `rawOutput`（nil → `[]`），未标记臂省略 `llmStreamCall`。
`packages/compaction/...` 与 `packages/session/...` 全量回归通过，证明写读自洽。

### 本轮验证

| 检查 | 结果 |
| --- | --- |
| `go build -tags purego ./...` | ✅ |
| `gofmt -l` | ✅ 干净 |
| `go vet`（api / attachment / compaction） | ✅ |
| `go test ./packages/api/... ./packages/attachment/... ./packages/compaction/... ./packages/boot/... ./packages/bundle/... ./packages/core/tools/ ./apps/desktop/` | ✅ 全绿 |
| `go run ./tools/dshinv -check` | ✅ `parity: ok（444 包；偏差 2037）` |
| `go run ./tools/wireaudit` | ✅ 门槛拦截 **0** |
| 真实二进制：5 个 profile `--help` | ✅ 全 exit 0、stderr 空 |

### 累计修复状态

| 轮次 | 已修 | 未完成 |
| --- | --- | --- |
| 第二轮 | P0-1、P0-2、P0-3、P1-1、P1-4、P1-14 | P1-3 |
| 第三轮 | P1-2（prompt 面）、P1-5、P1-8 | P1-3、P1-2 其余面、P1-9/10/11/12/13、P2 若干 |

---

## 10. P1-3 结案：**经 DSH 逐行对照，判定为误报（不修）**

第四轮把 P1-3 追到底，结论与审计报告相反：**ZeoKeel 的 `job_kill` 结算抑制逻辑与 DSH 逐行等价，不是缺陷。**

### 证据一：`onSettled` 逐行等价
| DSH `dsh-tool-jobs/src/index.ts:415-431` | ZeoKeel `packages/jobs/tool-jobs/index.go:563-585` |
| --- | --- |
| `if (killedByModel.delete(id) \|\| event.awaited) return` | `killed := p.killedByModel[id]; delete(...); if killed \|\| event.Awaited { return }` |
| `if (releasedReads.has(id)) { suppressedSettlements.set(id, event); return }` | 同 |
| `deliverSettlement(event)` | 同 |

### 证据二：DSH 的 settle 同样是**异步**的，窗口一致
先前我假设"DSH 的 kill 是同步的，所以没有窗口"。读 `dsh-jobs-local/src/index.ts:317-321`：
```ts
void producerDone.then(async ({ outcome, producerReported }) => {
  if (job.pump !== undefined) await job.pump.done
  this.settle(job, outcome, job.settleCause ?? 'producer', producerReported)
})
```
`settle` 在 **promise 回调**里执行，与 `kill()` 返回存在同样的先后竞争 —— **DSH 也有这个窗口**，
且同样会在 `killedByModel` 命中时抑制该结算。ZeoKeel 只是照搬了这个语义。

### 证据三：该窗口在真实 producer 上不可达
逐一检查仓库里 14 处 `Cancel:` 实现（tool-bash / tool-pwsh / tool-terminal / subagent-* / liveshare / workflow / forge 等）：
`Cancel` 一律只**发信号**（杀进程 / 取消 ctx），结算由 `Done()` 异步返回，**没有一处在 Cancel 内同步 settle**。
窗口只在自造 producer 上能构造，与上游一致。

### 处置
- **不修代码**：修改会偏离 DSH，且违反本项目"行为逐字一致"的核心承诺。
- 已在审计报告中把 P1-3 从"待修"改为"**误报，与 DSH 等价**"。
- 保留的证据链见本轮 git 历史（实验性补丁均已回退，工作树不含 P1-3 改动）。

---

## 11. P1-9 / P1-10 / P1-1x 结案：**经随附 bundle 逐项对照，判定为误报（不修）**

审计报告称「31–49 个包注册了 Loader 行但没有任何随附 bundle 会挂载 ⇒ 运行时不可达，属接线缺失」。
第五轮把这条追到底，**结论相反**：这些包的挂载情况与 DSH **完全一致**。

### 方法
分别文本化 DSH 的随附 bundle（`frontend/node_modules/@deepseek-ai/*/cordis.patch.yml`）与
ZeoKeel 的（`frontend/dist/bundles/@deepseek-ai/*/cordis.patch.yml`），逐包比对「是否被任一 bundle 插入」。

### 结果（30 个可疑包，逐项）
```
agent-tool-presentation / bash-local / pwsh-local / persona / mcp-client / tmux-context
/ tool-session-list / tool-str-replace-editor / sandbox-policy-git / subagent-acp
/ subagent-claude-code / subagent-codex / subagent-dsh-sdk / ssh / fs-ssh / sandbox-ssh
/ subprocess-ssh / storage-sqlite / session-persistence-sqlite
/ environment / environment-local / environment-ssh / environment-ssh-config
/ browser-use / hooks-claude-code / hooks-codex / webhook / webhook-github
/ lsp / lsp-stdio / tool-lsp
→ DSH_inserts = False 且 ZeoKeel_inserts = False（全部一致）
```
即：**DSH 自己也不在任何随附 bundle 里插入这些行**。它们是
- 可选后端（sqlite 存储、SSH 传输、pwsh shell）；
- 可选能力（browser-use、hooks、webhook、lsp、environment）；
- 由用户 profile/patch 按需挂载的能力。

### 两者都不分发的证据
`dsh-environment`、`dsh-browser-use`、`dsh-webhook`、`dsh-hooks-*`、`dsh-tool-lsp` 在
`frontend/node_modules/@deepseek-ai/` 下**连 npm 产物都不存在** —— DSH 把它们的源码留在 monorepo，
但从不随发行物发布。ZeoKeel 移植的是"上游存在、发行物不含、运行期不装配"的包。

### 判定与处置
- **不修接线**：给 ZeoKeel 单方面挂载会让它与 DSH 的 profile 组成不同，破坏 interop 与"逐字一致"承诺。
- **真实问题只是声明口径**：`PARITY.md` 标 `status: done` 读起来像"能力可用"。已在各包 PARITY 首行
  保持 `status: done`（语义是"移植完成"），并统一在总报告登记该口径，供读者正确理解。
- P1-10（7 个 connector 无 bundle 包）：同上，DSH 的 connector 同样是 opt-in bundle，
  且 ZeoKeel 手工插行后 7 个连接器在真实 `appboot.Boot` 下全部 ACTIVE —— 实现可用，装配是可选层。

---

## 12. 第六轮：品牌覆盖层（P2，已修）+ system prompt 身份（改判为产品决策）

### 12.1 已修：`zeokeel web` 现在呈现 ZeoKeel 品牌

审计发现 `zeokeel web` 的 `<title>` 是 `DeepSeek Harness`、favicon/manifest 全是 DSH 素材，
而 PLAN.md §0 承诺"品牌覆盖层"——此前只做在桌面壳（`apps/desktop/brand.go`，`package main`，web 模式用不到）。

修法（TDD）：
1. 抽出共享包 `packages/util/webbrand`（`RewriteIndexDocument`/`WebManifest`/`FaviconSVG`），
   5 个测试覆盖：改标题、保留应用脚本、替换 icon/manifest 链接、幂等、manifest 不含 DeepSeek。
2. 新插件 `webbrand.Plugin`：通过 `WebServer.TapIndex`（仓库里原本**零用户**的专门扩展点）
   改写 index 文档，并用 `WebServer.Register` 提供 `/zeokeel-favicon.svg` 与 `/zeokeel-web-manifest.json`（匿名可读）。
3. 在 `packages/bundle/web-app/index.go` 的 `frontend-static` 之后挂载该插件。

实测（真实 HTTP，带令牌）：
```
title: <title>ZeoKeel</title>
manifest link: rel="manifest" href="/zeokeel-web-manifest.json"
manifest body: {"name":"ZeoKeel","short_name":"ZeoKeel",...
favicon: 200
应用入口 assets/index-*.js 仍在（2 处引用）
匿名访问 / : 401（鉴权前缀未被削弱）
```

**踩坑记录**：`WebRoute.Kind` 必须显式设 `RouteExact`——留空时路由静默不匹配，
表现是"tap 注册成功但标题没变"，容易被误判为 tap 机制失效。

### 12.2 改判：system prompt 的 "DeepSeek Harness" 身份**不修**

`packages/core/system-prompt/index.go:596-598` 硬编码
`"You are an AI agent powered by DeepSeek Harness."`，且 `includeHarnessIdentity` 默认 true、无文案覆盖点。

对照 DSH `dsh-system-prompt/src/index.ts:515-520`：**DSH 同样是硬编码这一句，且不提供任何配置项**
（`includeHarnessIdentity` 只能整体开关该 section，不能改文案）。

因此：
- 单方面改文案会让"同一模型请求在两边得到不同 system prompt"，直接破坏本项目最核心的
  "行为逐字一致 / wire 兼容"承诺，并让 A/B 对照失效；
- 而且它是模型看到的文本，不是用户界面文案——PLAN §0 的品牌承诺针对的是**外壳资源**
  （index.html / favicon / locale 文案），已由 12.1 覆盖。

**处置：不修，登记为已知口径**。若产品上确实要改，应作为**显式偏离决策**：新增
`harnessIdentity` 配置项（默认保持 DSH 文案），由 ZeoKeel 的 profile 覆盖——
但这会成为一个**需要写进 PARITY 的偏差**，不宜在无产品确认前默改。

---

## 13. P2 复核：呈现层（T5）与其余条目

### 13.1 T5「呈现层整层无消费者」——**与 DSH 一致，不修**

审计报告称 `ToolDefinition.PresentResult` 在 Go 侧**零调用点**（`.PresentResult(` 非测试 0 命中），
整层是死码。复核结论：**DSH 侧同样零调用点**。

证据：
- `grep -rn '\.presentResult(' --include=*.js frontend/node_modules/@deepseek-ai/` → **0 命中**；
- `dsh-tools/src/presentation.ts` 里的 `presentResult` 只出现在**注释**中，
  且该模块 `frontend/node_modules/@deepseek-ai/dsh-tools/src/*.ts` 里**没有任何文件 import 它**；
- `dsh-tool-bash`、`dsh-tool-fs`、`dsh-tool-fs-search` 等只**定义** `presentResult` 方法，从不被调用；
- `dsh-api-session-controller`（把工具结果送到浏览器的那个包）里没有任何 `presentResult` 引用。

⇒ ZeoKeel 忠实地移植了"上游定义但尚未接线"的一层。**不是移植缺陷**。
若要修，必须两边一起接线（并同步 wire 形状），属跨版本迁移，不属本次修 bug 范围。

### 13.2 其余 P2 的分类结论

| 条目 | 结论 |
| --- | --- |
| `workspaceFiles` 读不围栏 | 与 DSH 同构（其 JSDoc 明写允许工作区外路径），鉴权面已核对等同 → **不修，登记信任模型** |
| 相对 `cwd` 解析成进程 cwd | DSH `agent.ts` 原生 `mkdir` 语义 → 不修 |
| 无 uplink 流收 item 静默吞 | 与 DSH 一致 → 不修 |
| `session.lock` 0644 | DSH 同为 `0666&umask` → 不修 |
| `atomic-write` 无 fsync | DSH 有逐字相同的 `TODO(settings-atomic-durability)` → 不修 |
| `guard/timeout-policy` `TimeoutMs==0` | DSH 用可选属性表达；Go 用 float64 值。属类型表达差异，当前无触发路径 → 登记 |
| sqlite 双进程首开竞态 | 单独跑 5/5 通过；整包并发跑失败，是测试并发假设问题，**非产品缺陷** → 登记为测试卫生项 |
| macOS helper quarantine/`/Applications` 权限 | 需 macOS 真机验证，本轮无法构造 → **未验证，不下结论** |
| Desktop P2×8 | 多为静态推断，缺真机证据 → **未验证，不下结论** |

---

## 14. 最终状态（本次全部工作收口）

### 修复总表

| 编号 | 缺陷 | 状态 | 验证方式 |
| --- | --- | --- | --- |
| P0-1 | Windows NSIS 安装器被规划成 replace-executable | ✅ 已修 | 红→绿单测 + 分支顺序修正 |
| P0-2 | `acp` profile 无法启动（`Internals().Stdin` 恒 nil） | ✅ 已修 | 真实进程启动 + 单测 |
| P0-3 | `sdk` / `sdk-minimal` 无法启动（同根因） | ✅ 已修 | 真实进程启动 + 单测 |
| — | `SettingsForms` 5 条 nil pointer（`ConfigEditor.Entries` 未判空） | ✅ 已修 | `runtime.Stack` 取证 + 单测 |
| P1-1 | 4 个 profile 的 `--help` 崩溃 exit 1 | ✅ 已修 | 5 profile 矩阵全 exit 0 |
| P1-2 | 网关不校验枚举/必填（prompt `mode`） | ✅ 已修 | 真实 HTTP：`gateway/arguments-invalid` |
| P1-2/F2 | `address.kind` 非法 → `gateway/internal` 误导 | ✅ 已修 | 真实 HTTP：`gateway/bad-request` |
| P1-4 | `isUnclassifiedCancellation` 漏 `AbortError` | ✅ 已修 | 5 子用例单测 |
| P1-5 | `LlmStreamCall` 判别联合（写出自己拒绝回放的日志） | ✅ 已修 | 3 个单测 + compaction/session 全回归 |
| P1-8 | `INVALID_PROMPT_CONTENT` 自造错误码 | ✅ 已修 | 单测断言 `CodeOf()==""` |
| P1-12 | `presentedResult` 用正则认 promoted | ✅ 已修 | 单测：回显 marker 的普通结果仍是 terminal 卡 |
| P1-13 | 更新下载可被重定向降级到 HTTP | ✅ 已修 | 单测 `checkRedirectScheme` |
| P1-13 | 更新链路无 manifest 签名校验 | ✅ 已修（seam） | 单测：不可验证 manifest 被拒 |
| P1-14 | 诊断报告写失败被 `_ =` 吞掉 | ✅ 已修 | `nobody` + 只读 `logs/` 复现 |
| P2 | `zeokeel web` 标题/favicon/manifest 仍是 DSH | ✅ 已修 | 真实 HTTP：`<title>ZeoKeel</title>` |
| P1-3 | `job_kill` 结算丢失 | ❌ **误报** | DSH `onSettled` 逐行等价 + DSH settle 同为异步 |
| P1-9/10 | 31–49 个包"未接线" | ❌ **误报** | 与 DSH 的随附 bundle 逐包一致（均不插入） |
| P1-11 | 预设行缺失（persistent bash 等） | ❌ **误报** | 随附 minimal preset 与 DSH 字节相同 |
| T5 | 呈现层整层无消费者 | ❌ **误报** | DSH 侧 `presentResult` 同样零调用点 |
| P2 其余 | 围栏/相对 cwd/lock 权限/fsync 等 | ➖ 与 DSH 一致，登记不修 | 见 §13.2 |
| P2 system prompt 身份 | 硬编码 "DeepSeek Harness" | ➖ 不修（DSH 同款硬编码） | 见 §12.2 |

### 最终门槛（全部通过）

```
gofmt -l apps/ packages/ internal/ cmd/     → 空
go build -tags purego ./...                  → exit 0
go vet (所有改动包)                           → exit 0
go test  packages/util/webbrand bundle host api attachment
         compaction shell boot core/tools desktop → 全 ok
go test  apps/cli（HOME 可写）                → ok 39.8s
go run ./tools/dshinv -check                 → parity ok（444 包；偏差 2037）
go run ./tools/wireaudit                     → 门槛拦截 0
```

### 端到端复验（真实二进制）

```
--help / --version / 5 个 profile 的 --help   → 全 exit 0、stderr 空
--profile sdk --bogus                         → exit 1（拒绝路径仍正确）
zeokeel web 的 <title>                        → ZeoKeel
prompt mode="bogus"                           → gateway/arguments-invalid
address.kind="bogus"                          → gateway/bad-request
匿名访问 /                                     → 401
```

### 关于"误报"的说明

本轮把 5 条审计结论推翻（P1-3、P1-9、P1-10、P1-11、T5），**依据都是 DSH 参照源码的实测对比**，
而非主观判断。这比"照着报告全改一遍"更重要：它们一旦被"修掉"，反而会破坏
"行为逐字一致 / wire 兼容"这一核心承诺。每条的反证都写进了对应章节。

---

## 15. 发布 v0.7.2（2026-12-06）

### 结果

已推送 `master` 并发布 **v0.7.2**：https://github.com/zeokeel/zeokeel/releases/tag/v0.7.2
（正式版，非 draft / 非 prerelease，12 个资产，含 `SHA256SUMS`）

| 平台 | 资产 |
| --- | --- |
| Linux x64 | `zeokeel-0.7.2-linux-amd64.AppImage` / `.deb` / `.tar.gz` |
| macOS arm64 / x64 | `ZeoKeel-0.7.2-mac-{arm64,x64}.dmg` / `.tar.gz`（已签名+公证，含 dmg 本身） |
| Windows x64 / arm64 | `ZeoKeel-0.7.2-win-{x64,arm64}-setup.exe`（NSIS，静默升级目标）/ `.exe` |

### 发布过程中修掉的 4 个 CI/打包缺陷（均为既有问题，此前 master 的 CI 一直红）

1. `docs/PARITY.md` / `CAPABILITY-AUDIT.md` **过期** → CI static 门槛报 `documentation is stale`。
   重跑 `tools/dshinv` 与 `tools/capaudit` 回写（仅 LOC/计数随本次代码增量漂移）。提交 `702c3dc`。
2. **`make windows-installer` 从不自己构建它要打包的布局**：release workflow 的 Windows 作业
   只调这个目标，于是 `dist/cross/windows-amd64` 不存在，在"先运行 make package-cross"处退出。
   改为布局缺失时自行调用 `package-cross`。本地实测产出 53 MB NSIS 安装包（内含
   `ZeoKeel.exe` 与 `zeokeel.exe`）。提交 `bf8686e`。
3. **macOS dmg 步骤因 `libdmg-hfsplus` 已从 Ubuntu 归档移除而整步失败**（`apt-get` 返回 100，
   在 `set -eu` 下直接终止，genisoimage 回退没有机会执行）。改为安装可失败 + 显式装
   `genisoimage` + 用 `command -v dmg` 选择实现。提交 `217b0b9`。
4. **app 签名步骤删掉了 dmg 步骤还要用的 PEM**：`rm -f $RUNNER_TEMP/pem/*.pem` 在其后一步
   `rcodesign sign $dmg` 之前执行，报 `I/O error: No such file or directory`。
   改为代码签名全部完成后统一清理（`$RUNNER_TEMP` 随 runner 销毁，密钥生命周期不变）。
   提交 `712d44f`；另在 `c7d2083` 让非 UDIF（genisoimage 回退产物）不做签名公证，
   因为 `rcodesign` 对 ISO 报 `not of a recognized type`，改为告警后放行（镜像内 app 已签名公证）。

### 已知遗留（未在本次修复，与本版本无关）

- **Windows 二进制未签名**：`WINDOWS_CERT_PFX` 未配置，SmartScreen 会在首次运行时告警
  （发布说明已明确标注）。
- **master 的 `ci` workflow 仍红**，唯一失败是
  `packages/experimental/forge-session: TestUnregistersItsProjectionWhenTheServiceFiberIsDisposed`
  （`released unit map[]`）。该包**本次未被改动**，本地 `-count=40` 40/40 通过，
  属高负载下的时序敏感失败；根因指向 `session-projection` 用 `weak.Make(*Session)` 作
  `cells` 键（GC 时机相关）。**建议单独一轮修这个测试/键设计**，不阻塞发版。
- macOS 的 quarantine / `/Applications` 写权限问题仍需真机验证。

---

## 16. master CI 绿的收尾：`TestUnregistersItsProjection…` 时序 flake（已修）

v0.7.2 发布时记录的唯一遗留失败已修，提交 `fcc2df6`。该轮 CI 全绿
（Test / 5 个 race 分片 / cross-compile / gofmt+build+vet+PARITY / Verdict 全部 success）。

### 根因（此前判断不准确，此处更正）

不是 `weak.Make` 的 GC 问题。真实链路：

1. 测试在**挂载服务之后**再挂一行规则 → `scheduleRebuild` 排一次**异步** rebuild；
2. rebuild 用 `projection.Dispose()` 释放当前 unit，再以新编译规则注册新 unit，
   而 `stateVersion` 取**编译规则版本**（`packages/experimental/forge-session/projection.go:61`，
   与 DSH `stateVersion: rules.version` 一致）；
3. 测试紧接着 `serviceFiber.Dispose()` 并对 row 的 `Ver` 做相等断言。

当那次异步 rebuild 恰好落在「已释放旧的、尚未注册新的」窗口时，`Checkpoint`
看到空表或新 unit 的版本，断言失败。CI 负载高、调度更碎，窗口命中率显著上升
（本机 `-count=10` 连跑 15 批可稳定复现 **6 批失败**）。

补充证据：失败输出出现两种形态 —— `map[]`（窗口内）与
`map[forgeChangeRequests:{Ver:23385398404 …}]`（新 unit 已注册、版本已变），
后者直接证明是 rebuild 的版本切换，而非 cell 被回收。

**这不是产品缺陷**：Go 的 `Checkpoint` 与 `register` 的释放/重注册语义、
以及 forge-session 的 rebuild 流程，都与已发布 DSH 逐行一致
（`dsh-session-projection` 的 `checkpoint()` / `register()`、
`dsh-experimental-forge-session` 的 `rebuild()`，其中 DSH 注释即为
"the released handle stays readable until the swap"）。

### 修法

断言前先等 rebuild 落地：轮询 `Checkpoint`，直到服务到的 `Ver` 在**两次连续读数间
不再变化**。同包其它测试本来就以 `waitFor` 同步这类异步收敛。

### 验证

| 配置 | 修复前 | 修复后 |
| --- | --- | --- |
| `-count=10` × 15 批（默认 GC） | **6 批失败** | **0** |
| 默认 GC，150 批（1500 次迭代） | — | **0 失败** |
| `GOGC=1`，100 次迭代 | 高频失败 | **0 失败** |

另新增 `packages/session/session-projection/gc_cell_test.go` 钉住契约：
被释放的 unit 仍须为**仍被持有**的 Session 提供最后一次 cell（DSH
"released handle stays readable until the swap"），覆盖活跃引用、store 持有、
以及重注册前后三种情形 —— 防止将来有人把它"优化"成提前回收。

### 教训（写下来备查）

- 本机 `-count=40` 全绿**不足以**判定 flake 不存在：该缺陷需要并发负载 + 多次迭代
  才会命中，单包小样本会漏。
- 遇到"间歇失败 + 本地不复现"时，先查**异步收敛点**（本仓库大量使用
  `scheduleRebuild`/`waitFor` 这类模式），再怀疑内存模型。
