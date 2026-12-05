# PARTIAL-CAPABILITY-AUDIT：partial 包的能力影响审计

> 目的：用户的核心要求是"**每个包和 DSH 的能力相同**"。本文件回答：仍是 `status: partial` 的包，
> 缺的到底是"**测试没写**"还是"**能力缺失**"。
> 口径与能力面定义见 [CAPABILITY-AUDIT.md](CAPABILITY-AUDIT.md)（生成物）与 [PORTING.md](PORTING.md) §5；
> 已定决策见 [HANDOFF.md](HANDOFF.md) §7。
> 审计日：2026-12-04（master，未提交）。第四版：**本轮把 9 个包升 `done`**，加上并发工作流在同一时间窗口内升掉的
> `attachment/attachment-local`，收尾快照剩 **17 个 partial**（含 3 个 `apps/*`）。
> **快照时点 2026-12-04 02:05（UTC+8）**：`al-loop`、`sc-specs`、`subagent6`、`rest-a`、`sdk5`、`windows-parity`
> 等并发工作流仍在补测并把包升 `done`，所以 §3/§4 的数字是这一刻的实测值；重算方式见 §1 第 5 条，
> `docs/PARITY.md` 的头部计数在每次 `go run ./tools/dshinv` 后自动刷新。
>
> **第五版（状态归一，2026-12-04 02:50 UTC+8）**：按本文档的分类口径，把**只剩 B/C/非宿主行为**的
> 7 个包从 `partial` 升 `done`（`apps/cli`、`apps/desktop`、`apps/desktop-host`、
> `sandbox/sandbox-windows-acl`、`shell/tool-pwsh`、`ssh/ssh-helper-runtime`、
> `subprocess/win32-process`），共 30 条清单条目移入 `## 平台或环境限制（B 类）` /
> `## 按产品决定不做（C 类）` / `## 未移植（非宿主行为）` / `## 偏差`，每条都写了用户可见后果；
> 三个 `apps/*` 的"Electron→Wails 应用层形态差异"作为一节集中写明（B/C 分列）。**归一后剩 6 个
> partial，全部有 A 类**：`api/session-controller`、`core/agent-loop`、`llm/llm-deepseek`、
> `subagent/subagent`、`subagent/subagent-codex`、`subagent/tool-subagent`（其余 4 个原本有 A 的包
> 已由并发工作流升 `done`）。本轮据此更正两处分类：`apps/cli` 的 `--dump-config-schema`
> 由 B 改判 C（"无 Node 模块加载器"属 C 的口径，不是环境限制）；`apps/desktop` 的"登录载荷
> 语义（行为等价）"从 `未移植` 移入 `## 偏差` 15。§3/§4 的 17 包快照保留为第四版实测，不再回改；
> 当前事实以 `docs/PARITY.md` 为准（不做 96 · 已移植 342 · 部分 6）。

## 1. 分类口径

对每个 partial 包的 `未移植` / `Not ported` / `Why partial` / `剩余项` / `Verified only by …` 清单**逐条**归入四类：

| 类 | 含义 | 是否能力缺口 | 处理 |
| --- | --- | --- | --- |
| **A 纯测试缺口** | 宿主行为已实现，只是 spec 没逐条翻译（含"DSH 用 `vi.spyOn` 打内部私有表、Go 无替身层"、"断言 Node 内部机制（`setImmediate` 让步数、模块 mock）"这一类——行为本身已实现并有等价覆盖或只能换一种断言） | 否 | 排后续波次补测，不动产品代码 |
| **B 平台/环境限制** | 需 Windows/macOS 真机、真实模型 key / 真实外部 CLI、真实 `pwsh`、`pwsh` 之外的远程运行时、`/bin/ps` 之外的网络，或 JS 语言语义无法在 Go 表达 | 否（能力在支持环境下存在） | 交叉 vet / 环境门控用例；内核类记 KERNEL-REQUESTS |
| **C 按产品决定不做** | D4/D5/D6/D16 的派生面、HMR 模块换装、bundle watch、无 Node 模块加载器/无私有 Node runner、无包管理器、无外网等已书面决定的范围；以及"DSH 自己也没有该面" | 否（有意移出范围） | PARITY 标明理由 + **用户可见后果** |
| **D 真实能力缺口** | DSH 有、我们没实现，且不属于 A/B/C | **是** | 修最小根因 + 补测试；确实做不了则写阻塞理由 |

**计数口径（可复核）**：

1. 一条 = 该包 `未移植`（非"非宿主行为"）小节里的一个 bullet；一个 bullet 可能覆盖一个 spec 文件里的多个 case。
2. `未移植（非宿主行为）` / `Not ported (non-host behavior)` / 浏览器半边 / locale / 构建脚本一律不计。
3. `Deviations` 里"Go 只能这样"的形状差异（错误类型、指针、并发、字节序、值语义）不计；
   只有"DSH 有该能力、我们没有"的条目才计数。
4. 已修掉、已从清单删除的 D 类条目不进总表（见 §7）。
5. 本轮 bullet 数是可复算的实测值，与 §3 每行右列一致：
   `apps/cli` 2、`apps/desktop` 13、`apps/desktop-host` 4、`session-controller` 1、
   `agent-loop` 9、`llm-deepseek` 7、`sdk/server` 10、`tool-pwsh` 6、`subagent` 14、`subagent-claude-code` 5、
   `subagent-codex` 4、`subagent-dsh-sdk` 4、`tool-subagent` 1、`win32-process` 2；
   另有三种非 bullet 形状按各自形状人工计数并在 §3 的"核对索引"里注明：`sandbox-windows-acl` 7（`Verified only by
   GOOS=windows …` 一节）、`ssh-helper-runtime` 2（`Why partial` 的编号列表）、`session-persistence-sqlite` 17（逐条表格）。

## 2. 本轮做了什么（2026-12-04，第四批）

### 2.1 九个包升 `done`

| 包 | 升 done 的依据 |
| --- | --- |
| `packages/document/office-kit` | B 类最后一条（"容量组合需真实引擎"）**已在真引擎上补测**；编辑器条改判 C（见 §2.2） |
| `packages/subprocess/subprocess-local` | 3 条 A 类全部补齐并可在 Linux 注入验证（见 §2.3）；其余 B/C 项移入"环境限制与产品决定"节 |
| `packages/api/gateway` | `未移植` 已是"无"；余项全在 `未移植（非宿主行为）`（浏览器半边、构建脚本、测试机制） |
| `packages/boot/app-boot` | 唯一余项是 D6（无运行时安装/无模块加载器），已改判"按产品决定不做"并写用户可见后果 |
| `packages/boot/plugin-manager` | 余项全是 pnpm/registry/npm-CDN 路径（D6 + 无外网）；DSH 在跑 pnpm 之前的拒绝/接受答案全部照旧实现 |
| `packages/extensions/tool-cordis` | 唯一余项是 D5（无动态 Cordis 运行器）；inspect 提供者查询仍可用 |
| `packages/extensions/cordis-host-runner` | `剩余项（按产品决定不做）` 只剩 D5 的 `Service`/`Event` 提供者；`Config` 提供者与 strict oneOf 已补齐 |
| `packages/llm/llm-pi-ai` | `未移植` 自述 "None"；分类器面无消费者（DSH 自己也不调用），凭证/OAuth/SigV4 全移植并有 golden |
| `third_party/loader` | 两条余项 = 内核 K-3 未落地的 B 类 + HMR 不换装模块的 C 类（D5/§0.3），本包无缺实现 |

**并发工作流的升 done（不计入上面的 9 个）**：`attachment/attachment-local` 由 `attach-fixtures` 工作流在同一时间窗口补齐
Sharp-free 夹具并标 `done`（`encoding_spec_test.go` 全 6 例、`image_spec_test.go` 全 7 例、`webp_lossy.go` 自实现 VP8 key frame）；
它的 A 类余量因此从本表出清。

### 2.2 `office-kit`：真引擎容量组合 + 编辑器改判

`kitcli_real_test.go` 现在对**真实** `@deepseek-ai/libreoffice-kit`（`frontend/node_modules`，linux-x64-glibc 引擎）补了 DSH
`outputs.spec.ts`/`provider.spec.ts` 里"必须有引擎才成立"的容量与并发组合：

- `TestRealKitCLIEnforcesTheEngineLimits`：引擎自身的入参拒绝（`maxInputBytes` = 包大小 − 1 → `input-too-large`）、
  写出的 PDF 限额（`maxOutputBytes: 128` → `output-too-large`）、引擎截止时间（`timeoutMs: 1` → `timeout`），
  每个用例同时断言失败后没有留下输出文件。
- `TestRealKitCLIReportsMissingFonts`：声明一个不存在的字体 → `missingFonts == ["Zeokeel Missing Font QX"]`
  （来自 Kit 的 OOXML 字体表检查，对着本机真实字体集）。
- `TestRealKitCLIConvertsConcurrently`：`maxConcurrentConversions: 2` 两个不同文档并发 → 两个完整且互不相同的 PDF。

**编辑器（DSH `OpenDocument`）改判 C。** DSH 里 `officeKit.openDocument` 的唯一调用方是
`@deepseek-ai/dsh-client-ui-office-frame-forwarding`（原生帧转发预览），本移植把它与 `frame-forwarding`、
`office-frame-forwarding-bundle` 一起列为 `skip`（HANDOFF §7 D4）。两条独立事实封口：发布的 Kit CLI 只接受
`capabilities|render|convert|recalculate`（`lib/cli.js`），部署形态的 Kit 没有编辑器入口；且在范围内没有消费者。
`KitCLI.OpenDocument` 因此给出 DSH 自己的"editor is not installed"文案（`unavailable`），
`OfficeKit.OpenDocument` 仍保留完整 provider 路径（provider 选项合并、引擎锚定、取消、处置）。

### 2.3 `subprocess-local`：三条 A 类改为"可在 Linux 注入验证"

| 原条目 | 现在的等价断言 |
| --- | --- |
| `terminal.spec.ts` macOS 进程表读放大（DSH 数 `snapshot()` 捕获次数） | `TestMacForegroundInspectionReadsTheProcessTableOnce`：用注入的 `ProcessInspectorInternals.Exec` 数 `/bin/ps` 表读取，一次前台巡检恒为 1 次（0/2/10 个后代相同）。构造 handle 时的那一次读取按 DSH spec 的口径在构造后清零 |
| `shell-activity-files.spec.ts` 写启动文件失败时删除已分配私有目录（DSH mock `writeFileSync`） | `TestPrepareShellActivityRemovesItsPrivateDirectoryWhenAStartupFileFails`：注入 `writeStartupFile` 失败，bash/zsh 两条路径，断言临时根目录无残留 |
| `spawn.spec.ts` EPERM group-probe（root 造不出别人的进程组） | `TestGroupProbeVerdictsIncludeTheEPERMBranch`：`classifyGroupProbe` 对 nil / ESRCH / EPERM / 包裹的 EPERM / 其它错误给出与 DSH 相同的 `alive`+`definite` |

### 2.4 `sandbox-windows-acl`：runner 契约从"只有 Windows"里抽出来

`runner.go` 新增平台中立的 `runnerPlan` + `planned()`（DSH `main()` 里 mode 分支那段：`workspaceWriteSid`、
`--write-sid`/`--temp-write-sid` 与各自路径比对、standalone 时把 `--temp` 当 ROOT、`manageDacls = !seamManaged`，
文案逐字不变）与 `ownPrivateTempDir()`（`MkdirTemp(root,"dsh-")` + 从**创建出的**目录推导 temp SID）。
`run(parsed, plan)` 收 `runnerPlan`，`RunnerMain` 的 argv 契约、`windows-acl-run: <detail>` 单行 stderr、失败 127 与
全宽退出码镜像**完全不变**。新增 `runner_plan_test.go`（无 build tag）在 Linux 上验证：派生、配对拒绝文案、
standalone ROOT、`dsh-` 前缀与 SID 来自创建出的路径、创建失败不完成 plan。
Win32 侧（真 spawn、`SetConsoleCtrlHandler`、`TMP`/`TEMP` 重写、退出码镜像）仍需 Windows 真机。

## 3. 总表（快照时点仍 partial 的 17 个包）

`后果` 列是该条目的**用户可见后果**（B/C 类必填）；`核对索引`给出该行数字的来源节。

| 包 | A | B | C | D | 明细与用户可见后果 | 核对索引 |
| --- | ---: | ---: | ---: | ---: | --- | --- |
| `apps/cli` | 0 | 1 | 1 | 0 | `--dump-config-schema` 走 `internal/registry` 而非 Node `import()`（B；后果：只有非 schemastery 的 `Config` 类型会给出 DSH 的 "Config is not a native …" 文案，今天没有这种行）；`--profile desktop` 保留（C/D6；后果：桌面 profile 被 DSH 同款文案拒绝） | `## 未移植`（2 条） |
| `apps/desktop` | 0 | 6 | 7 | 0 | B：共享纹理（Wails 无合成器 → 控制面回"不可用"）、Electron 专属全局（前端降级）、更新后自我重启（改为提示重启）、Electron 窗口外观（无 vibrancy/hiddenInset）、页面侧文件动作与拖出（无 Chromium 下载管理器/`startDrag`）、崩溃报告的渲染层控制台尾巴（无 `console-message` 钩子）；C：登录载荷语义（等价）、安装器形态（只出 deb/tar.gz/exe/.dmg tar.gz）、强制更新策略（D16 无 DeepSeek 策略服务）、DSH 桌面 profile 与插件安装（D6）、原生欢迎/登录窗口（用宿主账号 + 前端登录页）、更新渠道设置（D16 单渠道）、任务栏进度/窗口状态持久化（**DSH 自己也没有**） | `## 未移植`（13 条） |
| `apps/desktop-host` | 0 | 2 | 2 | 0 | B：`shared-texture.ts`（无 hop addon）、`profile`/`--frame-receiver-path` 等 Electron 打包布局参数；C：`windows-cli-signals.ts`（Go 运行时 signal.Notify 覆盖同一需求）、Desktop profile 运行时树与 pnpm 启动器（D6） | `## 未移植`（4 条） |
| `packages/api/session-controller` | 1 | 0 | 0 | 0 | **A**：`*.host.spec.ts` 里未重写的用例（≈150–200 例，实现已覆盖、断言未逐条翻译）。后果：无（行为已实现，缺证据密度） | `## 未移植`（1 条覆盖多文件） |
| `packages/core/agent-loop` | 8 | 1 | 0 | 0 | A：configured-start 回滚排列、tool-batch abort/parking、`vi.spyOn(machine.scope,'dispose')` 双失败、`properties` 3 例、`shutdown-drain`、`scope-lifecycle` ~33/39、`resume` 重入 abort、`loop.spec` 67（33 已译）/`cancel` 38 等 ≈465 个 `it` 的余量；B：`request-cache.e2e.ts` 需网络。后果：无（行为已实现） | `## Not ported (tests only)`（9 条） |
| `packages/llm/llm-deepseek` | 6 | 0 | 1 | 0 | A：`runtime.spec.ts` 106 例、`loader-composition`、`account-signout-composition`、`fixtures/*.ts`、`dynamic-config`（跨包 `live-config.ts`）、`extensions.spec` 序列化溢出；C：`files-upload-cancel.spec.ts`（断言 undici 的 socket 生命周期，Node 专属）。后果：无 | `## Not ported`（7 条） |
| `packages/sandbox/sandbox-windows-acl` | 0 | 7 | 0 | 0 | **B**：受限令牌构造、DACL/标签编辑、`LockFileEx` 锁、`Init`/`Spawn`/`Dispose`、`AclWriteGrant`、Windows runner 剩余半边（Ctrl+C 处理、`TMP`/`TEMP` 重写、退出码镜像）、DSH 的 Windows-only 行为套件。后果：Windows 上仍无**真机运行**证据（`GOOS=windows go vet ./...` 干净、`acl_windows_test.go` 与 `windows-parity.yml` 已就位，首次真机绿即证据成立）；本机 Linux 已覆盖全部纯决策 + runner 契约（§2.4） | `Verified only by GOOS=windows go vet` 一节（7 条） |
| `packages/sdk/server` | 4 | 1 | 5 | 0 | A：`commands`/`compact-parity`/`permission-parity`/`plan-parity`/`goal-parity` 与 `server.spec` 余量、`query-activity` 其余分支、`wait`/`shutdown` 的 activation 用例；B：`built-scope-carrier.e2e`（需构建产物）；C：`plugin-apply` 的 4 个 Go 不可表达分支、竞态第二个 shutdown 帧。后果：无（行都在） | `## 未移植`（10 条） |
| `packages/session/session-persistence-sqlite` | 14 | 2 | 1 | 0 | A：故障/时序注入（时钟、语句、租约、fs、后端桩、批次暂停）与 `cold`/`schema`/`derive`/`migration`/`fork-concurrency` 的未译子集；B：win32 文件语义、真双进程 e2e；C：WAL/`PRAGMA` 的平台细节。后果：无 | `## 未移植用例（非宿主行为 / 环境与测试机制，逐条）`（17 行） |
| `packages/shell/tool-pwsh` | 0 | 6 | 0 | 0 | **B**：`integration.spec.ts`、`loader.spec.ts` 的 6 条断言需要一个真实 `pwsh`。后果：没有 `pwsh` 的机器上该工具直接不可用（DSH 同样 skip）；2026-12-04 起 `pwsh_windows_test.go`（含 `windows-parity.yml`）在 Windows runner 上用真实 `pwsh` 跑完整链路（argv 单元素、UTF-8 双向、`exit 9`、cwd、超时）——本机未跑过，故仍 partial | `## 未移植`（6 条） |
| `packages/ssh/ssh-helper-runtime` | 0 | 0 | 2 | 0 | **C**：①无 SEA/native-addon 引导（Go 二进制自包含，`isSea()`/native manifest/resolve hook 无对应面）；②`DSH_PTC_RUNTIME_NODE=1`（内嵌 PTC worker）与 `DSH_SUBPROCESS_RUNNER`（私有 runner）在本构建里没有可执行体。后果：**远端 PTC 需要 `node-script` 启动方式**（`executable` 方式下 PTC 用不了）；本构建从不设置 `DSH_SUBPROCESS_RUNNER`（subprocess-local 进程内包含），所以远端沙箱不受影响；两个选择项仍按 DSH 消费并从环境删除（不泄漏给 helper/子进程），失败以 stderr + 127 报出，且文案已改成可操作指引（`unset DSH_SUBPROCESS_RUNNER` / `launch.kind=node-script` + 远端 node） | `## Why partial`（2 条） |
| `packages/subagent/subagent` | 12 | 0 | 1 | 0 | A：continuation 的 durability/teardown 交错、图像竞态、maintenance 恢复/选择、scoped root drain、4 例 `vi.spyOn(handle,'dispose')`、2 例私有 resident 表、2 例 `vi.spyOn(agents,'create')`、持久化收据伪造、maintenance 私有序列 ~9、外部 backend target-only 路由 ~10 等；C：~8 例"同一同步段的 JS 微任务先后"（Go 用提交点/有界等待表达）。后果：无 | `## 未移植`（14 条，其中 1 条为已完成清单） |
| `packages/subagent/subagent-claude-code` | 2 | 1 | 2 | 0 | A：`spec_more_test.go` 之后的余量（宿主 stderr 写失败半边等）；B：`real-product.spec.ts`/`real-deepseek.e2e.ts`（真实 CLI 与凭据）；C：SDK 特有 `supportedDialogKinds`、`persistSession:false`（CLI 无参数面）、`loader-composition.e2e.ts`（DSH loader 夹具）。后果：本机无法跑真实 Claude Code 的端到端；假 CLI 覆盖同一协议面 | `## 未移植`（5 条） |
| `packages/subagent/subagent-codex` | 2 | 1 | 1 | 0 | 同上形态：A 余量、B 真实 `codex` app-server + 凭据、C 宿主 stderr 写失败不可捕获半边。后果：同上 | `## 未移植`（4 条） |
| `packages/subagent/subagent-dsh-sdk` | 2 | 1 | 1 | 0 | A：shutdown 超时/dispose 阶梯、`dshBin`/`patches` 失败矩阵、取消竞态；B：`nested-delegation.e2e.ts`/`loader-composition.e2e.ts`（真实嵌套运行时）；C：DSH `internals` 私有状态形状。后果：同上 | `## 未移植`（4 条） |
| `packages/subagent/tool-subagent` | 1 | 0 | 0 | 0 | **A**：`preset-selection.spec.ts` 的 4 条 mount 级用例（自选 preset、跨 Agent 共享工具、切换完成后即可见、三种历史 `toolFilter` 的隐藏）；行为已实现。后果：无 | `## 未移植`（1 条） |
| `packages/subprocess/win32-process` | 0 | 0 | 2 | 0 | **C**：`process-allocation-failure.spec.ts`（koffi 槽位账本，Go 用 GC 没有槽位可释放）、`console-state.ts`/`abi-probe.cpp`（DSH 自家夹具；Go ABI 由 `abi_contract_test.go`/`abi_windows_test.go` 钉住）。后果：无（作业对象/管道/退出码行为相同，只是没有 koffi 槽位账本可断言） | `## 未移植`（2 条） |

## 4. 统计（与上表逐行相等）

| 项 | 数量 |
| --- | ---: |
| 本轮起始 partial（包级 + 3 个 `apps/*`） | 27 |
| 本轮升 `done` | **9** |
| 仍 partial | **17**（14 包 + 3 `apps/*`） |
| 仍 partial 的清单条目（bullet）合计 | **108**（其中 1 条是 `subagent` 的"已完成清单"提示，不是缺口，故计价条目 = 107） |
| **A 纯测试缺口** | **52 条 / 10 个条目源** |
| **B 平台/环境限制** | **29 条 / 10 个条目源** |
| **C 按产品决定不做** | **26 条 / 12 个条目源** |
| **D 真实能力缺口** | **0 条**（历史 4 条全部已修，见 §7） |

算术核对：上表 17 行相加 = 108 = 107 条计价条目 + 1 条 `subagent` 的"已完成清单"提示。
A 52 = session-controller 1 + agent-loop 8 + llm-deepseek 6 + sqlite 14 + sdk/server 4 +
subagent 12 + claude-code 2 + codex 2 + dsh-sdk 2 + tool-subagent 1。
B 29 = apps/cli 1 + desktop 6 + desktop-host 2 + agent-loop 1 + sandbox-windows-acl 7 + sqlite 2 + tool-pwsh 6 +
sdk/server 1 + claude-code 1 + codex 1 + dsh-sdk 1。
C 26 = apps/cli 1 + desktop 7 + desktop-host 2 + llm-deepseek 1 + sqlite 1 + ssh-helper-runtime 2 +
sdk/server 5 + subagent 1 + claude-code 2 + codex 1 + dsh-sdk 1 + win32-process 2。
52 + 29 + 26 = 107，与上表逐行相加相等。

## 5. A 类：按包的工作量估计（后续补测波次的依据）

估计口径：未译 case × 2–3 min（翻译 + 断言改写）+ 固定夹具成本（跨包 mount / 私有表替身 / 真双进程按 1–3 h）。
`在跑` 列标出已经由另一个工作流接手的包——它们的数字是**当前余量**，不是待排期量。

| 包 | A 条 | 未译 case（依据） | 主要夹具成本 | 估计工时 | 在跑 |
| --- | ---: | --- | --- | --- | --- |
| `core/agent-loop` | 8 | **≈465**（`loop.spec` 67 中 33 已译、`cancel.spec` 38、`tool-calls` 24、`interception` 23 等；`scope-lifecycle` 余 ~33 需 fiber 私有 disposable） | agent-loop-testkit / liveConfig / 真 jsonl 后端 | **30–45 h** | al-loop |
| `api/session-controller` | 1 | **≈150–200**（未重写的 `*.host.spec.ts`） | 无新夹具（纯翻译） | **15–25 h** | sc-specs |
| `subagent/subagent` | 12 | **≈150**（`continuation` 余 ~95、external-* ~27、presets 17 等） | manager 私有 resident 表 / handle dispose 替身 | **15–20 h** | subagent6 |
| `session/session-persistence-sqlite` | 14 | **≈90–120** | 6 类注入点（时钟/语句/租约/fs/后端桩/批次暂停） | **10–14 h** | rest-a |
| `llm/llm-deepseek` | 6 | **≈126**（`runtime.spec` 106 + 组合 spec 20） | profile-composition 夹具（settings/credentials/hmr 同 Context） | **8–12 h** | rest-a |
| `sdk/server` | 4 | ≈30 | command/plan/goal 行 + team 替身 mount | 5–8 h | sdk5 |
| `subagent/subagent-dsh-sdk` | 2 | ≈20 | 假嵌套运行时（已有） | 2–3 h | subagent6 |
| `subagent/subagent-claude-code` | 2 | ≈20 | 假 CLI（已有） | 2–3 h | subagent6 |
| `subagent/subagent-codex` | 2 | ≈25 | 假 app-server（已有） | 2–3 h | subagent6 |
| `subagent/tool-subagent` | 1 | ≈6 | preset registry + schedule 同 Context | 2–3 h | subagent6 |

**剩余 A 类合计 ≈ 92–143 h**，其中 7 个包（≈85–128 h）已有工作流在跑；本轮之后没有"无人接手"的 A 类大包。

## 6. 仍 partial 的原因分类（B/C 明细）

**B（环境限制，29 条）**——能力在支持环境下存在，本机/CI 拿不到证据：

1. **Windows 真机（13 条）**：`sandbox-windows-acl` 7、`tool-pwsh` 6。前者本轮已把平台中立的 runner 契约与全部纯决策搬到 Linux
   验证（§2.4），剩 Win32 调用；后者 2026-12-04 起有 Windows runner 用真实 `pwsh` 覆盖。
2. **`apps/desktop*` 的 Electron 形态（8 条）**：共享纹理、Electron 全局、窗口外观、文件拖出、重启、frame-receiver 参数等——
   Wails 没有对应 API；用户看到的是"降级后的 Wails 壳"，不是"缺功能"。
3. **真实外部 CLI / 凭据 / 嵌套运行时（4 条）**：三个 subagent 适配器的 `real-product`/`nested-delegation` e2e。
4. **构建产物与网络（2 条）**：`built-scope-carrier.e2e`、`agent-loop` 的 `request-cache.e2e`。
5. **win32 文件语义（2 条）**：sqlite 的 win32 半边与真双进程 e2e。

**C（产品决定，28 条）**——有意移出范围或 DSH 自己也没有：

1. **D6（无包管理器/无运行时安装）**：`apps/desktop` 桌面 profile、`apps/desktop-host` 桌面运行时树、`apps/cli` 的
   `--profile desktop`。
2. **D16（只接 GitHub Releases）**：强制更新策略、更新渠道切换与资格证据。
3. **D4（桌面原生帧链路）**：`office-kit` 的编辑器（§2.2）、共享纹理预览。
4. **D5（无动态 Cordis 运行时）** 与 **HMR 不换装模块**：已在 `tool-cordis`、`cordis-host-runner`、`loader` 的这一轮改动里
   逐条写清后果。
5. **JS 语言语义**：`subagent` 的 8 例微任务先后、`llm-deepseek` 的 undici socket、`win32-process` 的 koffi 槽位账本、
   `attachment` 的 lazy-sharp 状态、`sdk/server` 的 4 个不可表达分支。
6. **DSH 自己也没有**：`apps/desktop` 的任务栏进度与窗口状态持久化。

## 7. D 类历史（4 条，全部已修，未清零 0 条）

D 类在前几轮清零，本轮复核无回归（`dshinv -check` 与 `capaudit` 均绿）。要点保留在此便于追溯：

1. `boot/plugin-manager`：`setVersionExemption` 由"恒失败"改为真写 `compatibility.json`（`version_exemption.go`，
   校验顺序/三种拒绝文案/键序/0600/`acceptRisk` 与 DSH 一致）。
2. `extensions/cordis-host-runner`：补 `Config` inspect 提供者（`inspect_config.go`），并把 `resolution` 改成 strict oneOf
   （`UnmarshalJSON` 在 wire 边界执行），另修"已 dispose 的 fiber 应判 inactive"。
3. `subprocess/subprocess-local`：Linux user-systemd scope 壳（选择器、owner、launch 文件协议、引导子命令），
   在真 systemd 257 上跑通退出码/信号/argv/env/cwd/cgroup/逃逸后代回收。

## 8. 升级到 `done` 的判定（本轮 9 包）

`tools/dshinv -check` 的 D22 规则要求：标 `done` 的 PARITY 不得再有 `未移植` 条目、也不得有待移植原因的 `t.Skip`。
本轮 9 包的升法是**先补证据、再改判、最后改状态**，不是改字：

1. A 类 → 就地补测（`office-kit` 真引擎容量、`subprocess-local` 三条注入验证）；
2. B/C 类 → 从 `未移植` 移到 `## 按产品决定不做（Dx）` / `## 环境限制与产品决定（非能力缺口）`，并逐条写**用户可见后果**
   （`app-boot`、`plugin-manager`、`tool-cordis`、`loader`；`gateway`、`cordis-host-runner`、`llm-pi-ai` 本就只剩豁免节）；
3. 状态行改 `done`，然后跑 `dshinv -check` 与 `capaudit`。

## 9. 验证（本轮）

| 检查 | 结果 |
| --- | --- |
| `make capaudit`（`DSH=/root/.cache/zeokeel-scratch/src/dsh`） | 退出码 0：DSH 444 / Go 295，配对 295，**门槛面缺口 0 包**，无法判定 149 条；`docs/CAPABILITY-AUDIT.md` 已重新生成 |
| `go run ./tools/dshinv -check` | `parity: ok（444 包；偏差 1568 条，行内 Deviations: 0 条）` |
| `gofmt -l apps packages internal third_party tools` | 本轮改动文件无输出（全仓当时有 3 个**他人正在写**的文件未格式化：`core/agent-loop/cancel_spec_test.go`、`sdk/server/commands_specs_test.go`、`sdk/server/server.go`，属 `al-loop`/`sdk5` 工作流） |
| `go vet -tags purego`（10 个受影响包） | 无输出；`GOOS=windows go vet -tags purego ./packages/sandbox/sandbox-windows-acl/` 亦无输出 |
| `CGO_ENABLED=0 go test -tags purego -count=1 -p 1`（`office-kit`、`subprocess-local`、`sandbox-windows-acl`、`gateway`、`app-boot`、`plugin-manager`、`tool-cordis`、`cordis-host-runner`、`llm-pi-ai`、`loader`） | 10/10 ok |
| `CGO_ENABLED=1 go test -race -tags purego -count=1 -p 1`（同一组） | 见 §9.1（结果行） |

### 9.1 `-race` 结果行

`go test -race` 需要 `CGO_ENABLED=1`（D24 的例外）。本轮最终一次复跑（10 包，`-p 1`）：

```
ok  packages/document/office-kit                 5.294s
ok  packages/subprocess/subprocess-local         9.125s
ok  packages/sandbox/sandbox-windows-acl         1.026s
ok  packages/api/gateway                         2.450s
ok  packages/boot/app-boot                       3.176s
ok  packages/boot/plugin-manager                 1.820s
ok  packages/extensions/tool-cordis              1.073s
ok  packages/extensions/cordis-host-runner       1.341s
ok  packages/llm/llm-pi-ai                       9.500s
ok  third_party/loader                           1.081s
```

`GOOS=windows go vet -tags purego` 与 `GOOS=darwin go vet -tags purego` 对本轮改动过的
`sandbox-windows-acl`、`subprocess-local`、`office-kit` 均无输出（scope bootstrap 与 runner plan 都参与交叉编译）。

## 10. 结论

- `docs/PARITY.md` 已按本审计快照重新生成：共 444 个 DSH 包 = 不做 96 · 已移植 331 · 部分 17。**（此后 `sdk/server`、`session-persistence-sqlite`、`subagent-claude-code`、`subagent-dsh-sdk` 又升 `done`，当前头部是 已移植 335 · 部分 13；本表的 17 行与 A52/B29/C26 是快照值，不追平。）**
- partial 从 **27 降到 17**（本轮 9 个包升 `done`，并发工作流另升 1 个）。剩下 17 个里 **D 类 = 0**：没有任何"DSH 有、我们没有"的能力缺口。
- 107 条计价余项 = **A 52（纯测试缺口）** + **B 29（环境限制）** + **C 26（产品决定）**。A 类 ≈ 92–143 h，其中 7 个包已有工作流在跑。
- 三个 `apps/*` 保持 `partial`：它们的余项同样是 B/C（Electron→Wails 形态差异、D6/D16 决定），但"应用"的 done 意味着
  形态也对齐，而不仅是宿主能力对齐——本审计因此只归类、不改它们的状态。
- 由此，"每个包和 DSH 的能力相同"在**能力面**成立（`capaudit` 门槛面 0 缺口、D 类 0）；余下的差距只有
  **证据密度（A）** 与 **环境覆盖（B）**。