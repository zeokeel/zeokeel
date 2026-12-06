# 工具面审计（模块 D：tool surface）

> 审计员：`aud-tools`（session `59581e81-d359-40a3-aead-e8dd0f77b9d6`），共享任务 `task-4`。
> 时间：2026-12-06（北京时间）。被测工作区：`/data/zeokeel`，HEAD `21bd724` + 工作区 10 个未提交修改。
> 参照金标准：`frontend/node_modules/@deepseek-ai/dsh-*`（`@deepseek-ai/dsh` **0.2.3-alpha.3**）。
> 未修改任何产品源码；所有探针测试都是临时文件，跑完即删（`git status` 已确认干净，见「方法」）。

---

## 结论摘要

**一句话**：模型能看到的 6 种预设模式工具面（33/34/2/1/38/37 个工具）确实与 DSH 逐字节一致，
但**工具面之外的三层全是洞**——`lsp` 工具在 26 个内嵌 bundle 里没有任何一行能挂上；持久 bash/pwsh、
`time-context`、`tool-schedule` 三个 DSH 预设行在 Go 侧根本没有；`job_kill` 的结算在真实竞态下**必然丢失**
（已用 1/1 复现）；`bash` 呈现器在 Go 侧拿不到规范值 `kind`，靠正则认 promoted（已 A/B 复现）。

| 严重度 | 条数 | 条目 |
| --- | ---: | --- |
| **P0** | **1** | T1 `lsp` 工具在任何 profile 里都不可达（26 个内嵌 bundle 零引用） |
| **P1** | **4** | T2 预设行缺失（persistent bash/pwsh、time-context、tool-schedule）→ 3 个 DSH 有模型可见的工具不可达；T3 `job_kill` 结算丢失（竞态）；T4 `presentedResult` 的 promoted 识别与 DSH 语义不等价；T5 工具呈现层在 Go 宿主里没有任何消费者（presenter/meta 全死码） |
| **P2** | **5** | T6 `AdmitPromptContent` 修复正确但不完整 + 新增 DSH 不存在的错误码；T7 `MakeReadOnly` 改 no-op 的方向对、但理由与对象不可变手段与 DSH 不一致；T8 `sourceLabel` 与 JS `new URL` 不等价；T9 `list_agents` 用「活着的会话」而不是「running 状态」算 running/inactive；T10 `rows_test` 用宽松正则做「逐字节钉死」，已漂移且测试仍绿 |

**先修哪个**：T3（真丢数据/丢通知）→ T5（整层呈现死码，决定了 T4 到底有没有现实后果）→ T1/T2（可达性）。
其余为一致性/健壮性。

**逐条核实过的既有登记项**（不重复报已修）：

| 既有登记 | 结论 |
| --- | --- |
| web_search 多查询首因丢失 | **已修，现与 DSH 等价**（详见「核对过且一致」W1） |
| sourceLabel 判定比 DSH 宽松 | **仍存在**，且方向要说清：Go 现在**多余回退**（`//example.com/x` 得 `//example.com/x`，DSH 抛错→回退同一串），真正分歧在 `mailto:`（详见 T8） |
| repeat-tool-reminder 的 UTF-16 截断 | 不在本审计作用域（guard），未复核 |
| tool-bash presentedResult 用正则认 promoted | **仍存在**（T4），并新增了同根因的 `meta.cwd` 缺口 |
| jobs suppressedSettlements 结算丢失 | **仍存在，已真实复现**（T3，换了更窄但 1/1 命中的触发点） |
| prompt 非法 content type 曾 panic（未提交修复） | 修复正确、无 panic，但**不完整**且新增了 DSH 没有的错误码（T6） |
| attachment-local MakeReadOnly Windows no-op（未提交修复） | 方向正确（DSH 在 Windows 也不置只读属性），但注释理由与 DSH 不同，且**可立即封装篡改的缺口在 POSIX 上就已存在**（T7） |

---

## 方法（可复现）

```bash
cd /data/zeokeel
export TMPDIR=/data/zeokeel/.tmp/gotmp GOTMPDIR=/data/zeokeel/.tmp/gotmp GOCACHE=/data/zeokeel/.gocache
go build -tags purego -o .tmp/zk ./cmd/zeokeel
# 工具面 6 模式运行时对照（真实宿主 + 假 Messages 端点），保留临时树以便 dump
ZEOKEEL_BIN=/data/zeokeel/.tmp/zk ZEOKEEL_E2E_TMP=/data/zeokeel/.tmp/audit/tm \
  KEEP=1 ZK_TOOL_MATRIX_MD=/dev/null node tools/e2e/tool-matrix.mjs
```

* `make e2e-tool-matrix` 复跑结果：**6 模式全部「无差异」**（default 33/33、plan 34/34、minimal 2/2、
  ptc 1/1、mcp 38/38、mcp-lazy 37/37），比对器自检 5/5，退出码 0。首轮 `dsh[global] × ptc` 取证超时
  （等待登录地址 190s），单独重跑 `ZK_TOOL_MATRIX_MODES=minimal,ptc` 后 1/1 一致——**非产品缺陷，是脚本取证抖动**。
* 工具面以外全部用**包内临时探针测试**取证（`zz_*.go`，跑完 `rm`），每条下面给出探针代码与真实输出。
* 跨平台结论全部是**静态审计 + `GOOS=windows` 交叉编译/读码**（本机 Linux，无 Windows/macOS 运行时）。

---

## T1（P0）`lsp` 工具在任何 profile 里都不可达：26 个内嵌 bundle 零引用

**位置**：`packages/lsp/tool-lsp/package.go:14`（注册名）、`packages/lsp/lsp-stdio/package.go:12`、
`apps/cli/plugins.go:188-190`（仅 `_` 导入），对照 `packages/bundle/base/rows.go:20-122`（102 行，无 lsp）
与 `packages/bundle/sdk-minimal/rows.go:21-56`（37 行，无 lsp）。

**DSH 对照**：`@deepseek-ai/dsh-tool-lsp`、`@deepseek-ai/dsh-lsp-stdio` 在 DSH 里同样是「装了但不默认挂」的
可选能力——**但** DSH 的 profile 组合器可以从 npm 依赖里自由增删行（`cordis.patch.yml` 是数据，任何一层都能
`insert`），而且 DSH 的 Web profile **有一份可用的预设 patch**（`frontend/dist/bundles/@deepseek-ai/dsh-web-app/presets/*.patch.yml`）
作为参照；ZeoKeel 的承诺相反：`apps/cli/plugins.go` 的导入是**编译期封盘**，行集只来自
`packages/bundle/{base,sdk-minimal,web-app,acp-app,headless,sdk-app}` 与内嵌的
`frontend/dist/bundles/**`。

**实际行为**：

```
$ grep -rn 'lsp' packages/bundle/ --include=*.go | wc -l
0
$ grep -rln 'dsh-tool-lsp\|dsh-lsp-stdio' frontend/dist/bundles/ | wc -l
0
```

即：`tool-lsp` 的 281+180+587 行实现、`lsp-stdio` 的 596+419+307 行实现，**只有包内单测在调用**。
模型在任何模式下都永远看不到 `lsp` 工具（6 模式 dump 里也确实没有）。

**差异**：这不是「DSH 有、Go 没移植」，而是「Go 移植了但没有接线」——`docs/PARITY.md:437-439` 三行都标
`已移植`，`docs/CAPABILITY-AUDIT.md:389-391` 把三个包都记成 `entry` 能力有信号，读者会理解为可用。

**复现**：上面的 `grep` 二连；或 `ZK_TOOL_MATRIX_MODES=default` 跑完后 dump 工具名，无 `lsp`。

**建议修法**：二选一，并**在文档里写清是哪一个**：
1. 在 `web-app`/`base` 的 bundle patch 里加一行 `{ID: "lsp-stdio", Name: "@deepseek-ai/dsh-lsp-stdio", config: {servers: [...]}}`
   并把它放进某个预设（DSH 的做法是 `experimental-terminal-bundle` 之类的可选 bundle），或
2. 在 `docs/PARITY.md`/`CAPABILITY-AUDIT.md` 明确标注「已移植但默认不挂载（无内嵌预设引用）」，并把
   `tool-lsp` 从任何「可用能力」计数里剔除。

**已声明/未声明偏差**：**未声明**（三处文档都按「已移植/有信号」渲染，与可达性事实不符）。
> 与 `docs/AUDIT-2026-12-06-mod-docs.md:138` 的结论不冲突：那份证明的是「真实现」，本份证明的是「不可达」。两条都对。

---

## T2（P1）DSH 预设里的 4 个模型可见工具行在 Go 侧没有对应 bundle 行

**位置**：`packages/bundle/base/rows.go:20-122`、`packages/bundle/sdk-minimal/rows.go:21-56`；
`frontend/dist/bundles/@deepseek-ai/dsh-web-app/presets/{standard,ptc,minimal,cordis}.patch.yml`（内嵌产物）。

**DSH 对照**（内嵌产物原文，即 DSH 自己会挂的东西）：

| DSH 预设行 | 提供什么 | ZeoKeel 有没有 |
| --- | --- | --- |
| `persistent-bash` / `persistent-pwsh`（`minimal.patch.yml:47`、`:66`，`sdk-minimal/cordis.patch.yml:144-147`、`:158-161`） | 模型可见的**持久 `bash`/`pwsh` 工具** | 实现有（`packages/shell/tool-bash-persistent`、`tool-pwsh-persistent`），**但全仓只有 `sdk-minimal/rows.go:54-55` 一行引用，且该 bundle 从 CLI 不可达**（`grep -rn '"@deepseek-ai/dsh-tool-bash-persistent"' --include=*.go` 除自身 `package.go` 外只有这一处） |
| `time-context`（`cordis/ptc/standard.patch.yml:22/:19/:19`） | 给每一轮注入**当前时间**的 runtime context | **Go 侧零实现**（`grep -rn 'timeContext\|TimeContext' --include=*.go packages/` 只命中 session-format 的 schema 类型名） |
| `tool-schedule`（`ptc/standard/cordis.patch.yml:39`） | 模型可见的 `schedule_create/edit/list/view` | 实现有（`packages/schedule/tool-schedule`，882 行 + 4 工具），**没有任何 bundle 行引用** |

**实际行为**：`minimal` 模式实测 2 个工具（`bash`、`read_image`），参照 DSH 也是 2 个——**逐字节一致**。
所以「minimal 工具面一致」这句话是真的，但它一致在**一个不是 DSH 那个 minimal 的组合上**：
DSH 的 minimal 预设是「持久 bash + 极简 fs」的形态（`persistent-shell` group + `persona complete:true`），
ZeoKeel 交付的是「非持久 bash + read_image」。工具名同为 `bash`，**schema 与行为都不同**
（DSH 那个 `bash` 只有 `command` 一个必填参数、描述是 7 行多行串；Go 的非持久 `bash` 有
`description`/`timeout_ms`/`workdir`/`run_in_background`/`sandbox_permissions`）。

**探针（证明持久 bash 的 schema 本身是对的，只是没人挂）**——临时测试，输出：

```
PROBESCHEMA {"name":"bash",
 "description":"Run commands in a persistent bash shell. State, including the current directory and exported environment variables, persists across calls for this agent.",
 "input_schema":{"type":"object","properties":{"command":{"type":"string","description":"The bash command to run. Relative path is preferred in the command."}},"required":["command"]}}
```

与 `frontend/node_modules/@deepseek-ai/dsh-tool-bash-persistent/src/index.ts:30` 的
`DEFAULT_DESCRIPTION` 和 `:419-429` 的 parameters **逐字节一致**（Go 侧同串在
`packages/shell/tool-bash-persistent/index.go:51`）。也就是：**搬对了，没接线**。

**复现**：
```bash
grep -rn '"@deepseek-ai/dsh-tool-bash-persistent"' --include=*.go packages/ apps/ | grep -v _test
grep -rn 'tool-schedule' --include=*.go packages/bundle/
grep -rn 'timeContext\|"time-context"' --include=*.go packages/
node .tmp/audit/tools/dump.mjs .tmp/audit/tm/tool-matrix-*/ minimal   # → zeokeel-minimal 2: bash read_image
```

**建议修法**：把 `frontend/dist/bundles/@deepseek-ai/dsh-web-app/presets/*.patch.yml` 的真实预设行
接进 Go 的 profile 组合（`packages/boot/app-boot` 已经能读 bundle 的 `patch` 列表，见
`app_boot_test.go:194-223` 的多 patch 层用例），至少补齐 `persistent-bash`、`tool-schedule`；
`time-context` 需要先把 Go 实现写出来。补齐前，`make e2e-tool-matrix` 的「minimal/ptc 无差异」是
**同形不同物**的一致，不宜当作「预设已对齐」的证据。

**已声明/未声明偏差**：**未声明**（TOOL-MATRIX 只声明「同模式工具面逐字节一致」，没有声明「同预设组合」；
`docs/TOOL-MATRIX.md:41` 的 `minimal` 行读者会自然理解为「DSH 的 minimal」）。

---

## T3（P1）`job_kill` 撞上并发结算时，结算通知**必然丢失**（`killedByModel` 与 `suppressedSettlements` 的组合缺口）

**位置**：`packages/jobs/tool-jobs/index.go:728-780`（`jobKill`）、`:746-756`（`killedByModel` 置位）、
`:563-579`（`onSettled` 早退）、`:575-578`（`suppressedSettlements` 写入）、
`packages/jobs/jobs-local/index.go:533-556`（`killJob` 的终态分支）；对照 DSH
`frontend/node_modules/@deepseek-ai/dsh-tool-jobs/src/index.ts:598-612`（`kill` 同步、单线程）、
`:417-429`（`onSettled`）。

**DSH 对照**：DSH 的 `job_kill` 是**纯同步**的：

```ts
const result = jobs.kill(id, exec.agent?.id, args.reason)
if (result === 'requested') killedByModel.add(id)
```

`kill(id)` 返回 `'requested'` 的**同时**就决定了这一刻没有结算；结算事件只可能由 producer 稍后发来，
那时 `killedByModel` 命中、被有意抑制（因为 `job_kill` 的返回值已经把它讲清楚了）。DSH 的下游
（`deliverSettlement`）是同步 `owner.inject()`/`owner.followup()`。**DSH 没有「抑制了但其实没讲」的窗口**。

**实际行为**：Go 的 `LocalJobRegistry.Kill`（`jobs-local/index.go:502-513`）先
`c.mu.Unlock()`（`:511`）再 `killJob`，而 `killJob` 在 `cancelContained(cancel, reason)`（`:537`）
**期间完全不放锁**——producer 的 `Cancel` 回调可以在这个窗口里让 job 走完 `settle()`。`settle()` 里的
`c.hub.Emit(EventSettled)` 在 `c.mu.Unlock()` 之后（`:945-946`），于是：

1. `jobKill` 的 `p.jobs.Kill(...)` 返回 `KillRequested`（`:748`）→ 置位 `killedByModel[id] = true`（`:753`）；
2. 结算事件随后到达 `onSettled`（`:563`）→ `killed` 为真 → **直接 return，什么都不投递**（`:567-571`）；
3. 更糟：此时若 `releasedReads[id] != nil`，`onSettled` **连 `suppressedSettlements` 都不写**
   （`:567` 早于 `:575`），所以「延迟补投」路径也没了；且 `jobKill` 随后的
   `p.jobs.Get(id, caller)`（`:771`）只返回投影、**不消费输出**，模型拿到的 `job` 里没有那份最终结果。

与 DSH 的唯一区别是「谁在多线程里赢」，而 Go 这边 `cancel` 回调里写 `p.settle(...)` 是**完全正常的
producer 写法**（`packages/shell/tool-bash/index.go` 的 promotion 路径就可能在 cancel 期间收尾）。

**复现**（临时测试，**第 0 次尝试即失败**，不是靠刷次数）：

```go
p := newProducer(producerOptions{
    owner: owner,
    cancel: func(p *producer, reason string) error {
        p.settle(completed("done", "result"))   // producer 在 kill 期间收尾
        return nil
    },
})
id := w.start(p)
w.call("job_kill", map[string]any{"job_id": id}, owner)
w.awaitSettled(id)
injected, followed := owner.counts()
if injected+followed == 0 { t.Fatalf("settlement dropped: no notice (injected=%d followed=%d)", ...) }
```

```
--- FAIL: TestAuditProbeJobKillRaceLosesSettlement
    zz_audit_probe_test.go:30: attempt 0: settlement was dropped: no notice delivered (injected=0 followed=0)
```

**差异**：DSH 里 `killedByModel` 只会抑制「`job_kill` 结果里已经写明的那一次结算」；Go 里它还会
抑制「`job_kill` 结果其实没写、且 `job_output` 也读不到的那一次结算」。后者是**静默丢通知**。

**建议修法**：让「谁讲清楚了」变成**条件判断**而不是布尔标记：
- 最小改：`jobKill` 在 `result == KillRequested` 后**再 `Get` 一次**，只有 `view.Status` 仍是
  `running|stopping`（即真的只是请求了、还没结束）才 `killedByModel[id] = true`；已经是终态则**不置位**，
  让 `onSettled` 正常投递（DSH 的 `result === 'requested'` 天然等价于这个条件）。
- 或者把 `killedByModel` 改成记录「结算需要由谁消化」的窄结构（`{requestedAtSeq}`），在 `commit()` 里清零。
- 加一条回归：producer 在 `cancel` 回调里同步结算 ⇒ 必须有通知或必须有 `test`（有测试名）覆盖的明确抑制。

**已声明/未声明偏差**：**未声明**（`packages/jobs/tool-jobs/PARITY.md` 未提这处状态机差异；
`docs/AUDIT` 前几轮只登记了更宽的 `suppressedSettlements` 差异，没定位到这个 1/1 命中的窗口）。

---

## T4（P1）`bash` 的 `presentedResult` 在 Go 侧**拿不到规范值**，promoted 靠正则认；同时丢了 `meta.cwd`

**位置**：`packages/shell/tool-bash/index.go:238-255`（`presentBashResult` + `promotedMarker`）、
`:650`（`PresentResult: presentBashResult`）、`packages/core/tools/contracts.go:88`（`PresentResult` 签名）、
`packages/core/tools/contracts.go:107-115`（`ToolResult` 只有 `Content/IsError/Meta`）、
`packages/core/tools/schema.go:504-513`（适配层把 args 解成类型化值、**result 原样透传**）。

**DSH 对照**（`frontend/node_modules/@deepseek-ai/dsh-tool-bash/src/index.ts:160-176`）：

```ts
const isPromoted = (result as { value?: { kind?: unknown } }).value?.kind === 'promoted'
```

即 DSH 的 `presentBashResult` 第二参数是**带 `value` 的完整结果**（`:518` 还按 `value.kind === 'promoted'`
分支）；Go 的 presenter 只能看到渲染后的 text + `IsError` + `Meta`。

**实际行为**（临时探针 A/B，输出原文）：

```
A promoted-content card = generic
B foreground-same-text card = generic     # 命令只是 printf 了那串标记
```

同一探针还把管线真实结果打出来，证明**规范值确实存在但被 presenter 丢掉了**：

```
PROBE pipeline result: value={"kind":"foreground","cwd":"/data/zeokeel/packages/shell/tool-bash","exitCode":0,
 "signal":"","timedOut":false,"aborted":false,"timeoutMs":120000,
 "stdout":{"text":"out\n[still running after 5ms; moved to background job j-1]", ...}, ...}
 meta={"cwd":"/data/zeokeel/packages/shell/tool-bash"}
```

**差异**（三条，同一根因）：

1. **误判**：真正的 foreground 调用，若它的 stdout 恰好以
   `[still running after <n>ms; moved to background job <id>]` 结尾（模型 `echo` 了这句话、或文件里就是这串），
   Go 会把它当 promoted 渲染成**通用卡片**、丢掉 exit pill；DSH 按 `value.kind` 判，**不存在这个误判**。
2. **漏判**：promoted 的渲染文本唯一由 `RenderPromoted`（`render.go:114-123`）产生，故反向不漏判——
   但这是**巧合保证**的，任何一次文案微调（例如将来把 `ms` 改成 `s`）都会让 promoted 静默退回 terminal 卡片。
3. **`meta.cwd` 缺失**：`presentBashCall` 的注释说「foreground cwd is passed through for the bridge to
   resolve」，但 `presentBashResult` 产出的 `TerminalResultView`（`index.go:250` 处
   `tools.TerminalResultView{Output, ExitCode, Signal}`）**不带 cwd**，而上游确实给
   `bash` 发了 `meta={"cwd":...}`（见上面 PROBE 输出）。DSH 的 terminal card 从 call 侧就带 `cwd`
   （`index.ts:157`），结果侧只是替换 exit 信息。

**复现**：把上面两个探针贴回 `packages/shell/tool-bash/`，`go test -tags purego -run '^TestP$' -v ./packages/shell/tool-bash/`。

**建议修法**：`tools.ToolResult`（`contracts.go:107-115`）增加 `Value json.RawMessage`——管线在
`pipeline.go:730-738` 组装 `ToolExecutionResult` 时**已经有** `value`（`contracts.go:304-308`），
只是 `materializeFinalResult` 之后没进 presenter 参数，`schema.go:504-513` 的适配层原样透传；`presentBashResult` 改成读
`value.kind`，删掉 `promotedMarker` 正则。若不想动公共契约，退一步：给 `bash` 的
`Output.PresentationMeta`（`schema.go:356`）加一个 `kind` 字段并在 presenter 里读 `result.Meta`——
**但那样 `meta` 会进 durable log**（见 T5 的 schema 证据），代价更大，不推荐。

**已声明/未声明偏差**：**已声明偏差**（`index.go:242-243` 明确写了「Go presenter 只能拿到 content 与
meta，所以用正则」）。**但声明里有一句是错的**：「presentation meta (cwd)」——presenter **读不到 cwd**，
因为 `presentBashResult` 根本没看 `result.Meta`。这半句属于**未声明的行为差距**。

---

## T5（P1）工具呈现层（`PresentCall`/`PresentResult`/`ToolExecutionResult.Value`）在 Go 宿主里**没有任何消费者**

**位置**：`packages/core/tools/presentation.go:1-6`（声明用途）、`packages/core/tools/contracts.go:85-92`；
消费侧证据：`packages/core/tools/batch.go:353-368`（唯一把结果写进会话日志的地方）、
`packages/session/session-format/v4events/schema_gen.go:3485-3491`（`tool/result.data` 的字段集）、
`packages/interaction/action-cards/*`（唯一「卡片」实现，只做审批/提问，与 tool 无关）。

**DSH 对照**：DSH 的 `presentCall`/`presentResult` 由 `@deepseek-ai/dsh-agent-tool-presentation`
在**每一步**把视图写进 `tool/call`/`tool/result` 的 `meta`，Web 前端据此渲染终端卡片/搜索卡片
（`docs/TOOL-MATRIX.md:80-95` 段落的说明也是这个口径）。

**实际行为**：

```
$ grep -rn '\.PresentResult(' --include=*.go packages/ apps/ | grep -v _test | wc -l
0
$ grep -rn '\.PresentCall('  --include=*.go packages/ apps/ | grep -v _test | grep -v 'PresentCall:' | wc -l
0
```

而 `tool/result.data` 的持久化结构（`schema_gen.go:3488`）只有 `error/message/meta/step/turn`，
`meta` 的来源是 `tool.Output.PresentationMeta`（`pipeline.go:713-716`）——**与 `PresentResult` 无关**。
也就是说：

- `PresentResult` 的返回值在运行时**被丢弃**（`batch.go:353-368` 只取 `result.Content/IsError/Meta`）；
- `ToolResultView`（`terminal`/`generic`/`search`/`web` 四种卡片）**永远到不了前端**；
- `docs/TOOL-MATRIX.md` 里「presenter/meta」一节用 `meta` 当替身是对的，但它同时给了读者
  「presenter 一致就代表卡片一致」的错觉。

**差异**：这是本模块最大的一处**未接线**：所有为呈现层写的代码（`tool-fs` 5 个 presenter、
`tool-fs-search` 2 个、`tool-web` 2 个、`tool-bash`/`tool-pwsh`、`tool-schedule`、`tool-todo`、
`tool-agent-team`、`tool-subagent*`、`tool-session-control`、`tool-str-replace-editor`、
`plugin-market/tools` 等，共 `grep -l ToolCallView\|ToolResultView` 24 个文件）**在宿主里全是死码**。

**复现**：上面两条 `grep` 计数为 0；或任意跑一轮工具调用后看会话日志里 `tool/result` 的 `data` 键集。

**建议修法**：决定方向并写进文档——
1. **接线**：给 `tool/result.data` 增加 `view`（与 DSH 对位），在 `batchSettlement.commit`
   （`batch.go:353`）与 `ToolBatchInput` 里带上 `PresentResult` 的输出；`tool/call` 同理带 `PresentCall`。
   注意 v4 schema 是**冻结的字节兼容格式**（`schema_gen.go` 由 schema 节点生成），加字段要走 schema 版本流程。
2. **裁掉**：如果本期不打算做卡片，就把 24 个 presenter 声明成明确的「暂不消费」并在
   `docs/PARITY.md` 里把「presenter 已对齐」降级为「已实现、未消费」，同时把 T4 一并降级（因为误判
   在无消费者时无现实后果）。

**已声明/未声明偏差**：**未声明**。`docs/TOOL-MATRIX.md:80-88` 明确写「presenter/meta：不在这里」
但把它描述成「两者在两侧都只被声明、没有运行时消费者」——**这句话对 DSH 是错的**（DSH 有
`agent-tool-presentation`），因此该段属于**对参照的错误描述**，会误导后续修复。

---

## T6（P2）`AdmitPromptContent` 的未提交修复：panic 真修掉了，但**不完整**，而且新增了 DSH 不存在的错误码

**位置**：`packages/attachment/attachment/index.go:191-215`（修复后的 switch）、`:202-204`（image 越界分支）、
`:208-213`（`default` 分支）、`packages/attachment/attachment/error.go:26`（码入白名单）、`:50-55`（构造函数）、
`packages/api/session-controller/commands.go:88-104`（`ValidatePromptContent`，另一处未提交修复）、
`packages/api/session-controller/index.go:625-627`（前置调用点）。

**DSH 对照**（`frontend/node_modules/@deepseek-ai/dsh-attachment/src/index.ts:151-156`）：

```ts
return content.map((part) => {
  if (part.type === 'text') return { type: 'text', text: part.text }
  if (part.type === 'file') return { type: 'file', attachment: part.attachment }
  if ('attachment' in part) return { type: 'image', attachment: part.attachment }
  return { type: 'image', attachment: refs[next++] as ImageAttachmentRef }
})
```

**核实 1：是否覆盖全部非法类型？** —— 是，**但保护范围比看上去窄**。

```
PROBE unknown type err = unknown prompt content type "video"
PROBE isAttachmentError=true isImageAdmissionError=false code="INVALID_PROMPT_CONTENT"
PROBE empty file part -> [{file  <nil> <nil>}] err=<nil>
```

不 panic 了（原 `default` 直接 `refs[next]` 越界）。但注意 DSH 的 `AttachmentAdmissionPart`
（`dsh-attachment/src/types.ts:115-118`）是**闭合联合**：`string` 类型在 TS 里根本无法表示 `"video"`，
所以 DSH 这一分支**不可能被触发**——它是「`'attachment' in part` 有 TS 的判别后剩余分支」这一
**语言层面的穷尽性**，不是运行时防御。Go 把它变成了**运行时校验**，这才是 panic 被"修"掉的本质：
Go 的类型系统没帮上忙（`AttachmentAdmissionPart.Type` 是 `string`，见 `index.go:161` 入参）。

**核实 2：image 分支的 refs 索引与上传顺序假设成立吗？** —— **成立**，两条构造点都保序：

- 第一遍收集 `encoded = append(encoded, ...)` 按 `content` 原序（`index.go:163-178`），
  `AdmitEncodedImages(store, encoded)` 逐个 `SaveImage` 后 `append`（`index.go:127-141` `SaveImagesDefault` 循环）；
- 第二遍 `case part.Type == PartImage:` 只在 `part.Image == nil` 时取 `refs[next++]`，
  `part.Image != nil` 的分支（`:197`）不消耗 `next` —— 两个分支**互斥且不相交**，与 DSH 的
  `'attachment' in part` 判别等价。
- prompt 路径的构造点 `stagedAttachmentPart`（`commands_types.go:224-234`）只有三种产出：
  `{Type:image, Image:staged.Image}`、`{Type:file, File:staged.File}`、以及**兜底 `{Type:file}`（File 为 nil）**；
  前两者都走 `part.Image != nil` / `part.Type == file` 分支，不触 `next`。subagent 路径
  （`subagent/index.go:455-465`）只产生 text/image-with-data。**结论：越界分支在现有两条路径上不可达**，
  是防御性代码，正确但不缺一不可。

**核实 3：错误码 `INVALID_PROMPT_CONTENT` 进 wire 白名单了吗？** —— 进了
（`error.go:26` 在 `attachmentErrorCodes`，`CodeOf`/`IsAttachmentError` 都会认，见 `error.go:70-89`）。

**核实 4：消息文案与 DSH 一致吗？** —— **不一致，而且没法一致**：DSH 没有这个错误码，也没有这条文案
（`grep -rn "INVALID_PROMPT_CONTENT" frontend/node_modules/@deepseek-ai/` → 0 命中；
`dsh-attachment/src/error.ts:13-33` 的 18 个码里没有它）。

**差异（三条）**：

1. **同一个坏输入、两种错误身份**：`session/prompt` 路径被 `ValidatePromptContent` 先拦成
   `gateway/bad-request` + `"unknown prompt content type %q"`（`index.go:625-627`）；而
   `AdmitPromptContent` 里同一句话会被映射成 `session/attachment-invalid` + `reason:"INVALID_PROMPT_CONTENT"`
   （`commands.go:771-776`）。DSH 对坏 `part.type` 的**唯一**表现是 JSON 反序列化/判别失败 ⇒
   `gateway/internal` 一类的服务器错误（TS 闭合联合，wire 层没有这个词汇）。现在的两处修复各自
   引入了**DSH 没有的客户端错误身份**。
2. **`ValidatePromptContent` 的文案是 Go 的**：`unknown prompt content type %q`（`commands.go:97`），
   DSH 无对应串。它替换掉了原本会走的 `hasPromptContent` 空内容拒绝路径
   （DSH `dsh-api-session-controller/src/index.ts:439-441`），破坏了「先判空再判类型」的 DSH 顺序
   （DSH 对非空未知 part 会直奔 `admitPromptContent`）。
3. **`{Type: file}` 空兜底**（`commands_types.go:233`）产出 `AttachmentAdmissionPart{Type:file, File:nil}`
   → `AdmittedPromptContentPart{Type:file, File:nil}` → `admissionToBlocks` 里被 `if part.File != nil`
   静默丢掉（`commands_types.go:251-254`）。DSH 的 `staged(...)` 若返回 undefined 会抛
   `FILE_NOT_STAGED`（`commands.ts:619-628`），**不会产出空 file part**。这是一个「消息少一个附件、
   但调用成功」的静默降级。

**复现**：三条探针输出见上；空 file part 那条是
`AdmitPromptContent(store, []AttachmentAdmissionPart{{Type: PartFile}})`。

**建议修法**（与 `docs/AUDIT-2026-12-06-mod-api.md` 的 F3 结论一致，这里补工具侧视角）：
- `AdmitPromptContent` 的 `default` 分支改成**内部不变量违反**：返回 `fmt.Errorf`（非
  `AttachmentError`），避免把新码塞进 `details.reason` 公开枚举；
- 删掉 `ValidatePromptContent` 或把它降级为**只在测试里**用的断言——DSH 的顺序是「空内容 →
  `hasPromptContent` 拒绝 → 逐 part 处理」，Go 应保持这个顺序，让未知 type 走 attachment 层同一条路；
- `stagedAttachmentPart` 的空兜底（`:233`）改成返回错误/`FILE_NOT_STAGED`，不要产出 `File:nil` 的 part。

**已声明/未声明偏差**：**未声明**（修复是新引入的、未提交、文档里没有对应条目）。

---

## T7（P2）`MakeReadOnly` 的 Windows no-op：方向对，但**理由与手段**都跟 DSH 不一致；而"内容寻址对象可被改写"的缺口在 POSIX 上本来就存在

**位置**：`packages/util/fsmode/fsmode.go:46-60`（未提交修改后的 `MakeReadOnly`）、
`:29-44`（`Chmod`/`Restrict` 分流）、`packages/attachment/attachment-local/store.go:300`、`:435`（两个调用点）、
`:191`（目录 `Restrict(target, 0o700)`）。

**DSH 对照**：DSH **没有** `makeReadOnly` 这一步。`dsh-attachment-local` 的对象落盘是
「临时文件 → link 进内容寻址路径 → 校验 digest」，此后**不再 chmod**；Windows 上 Node 的
`chmod` 只切只读属性、会破坏后续 `unlink`，DSH 的做法是**根本不调用**（POSIX 侧也不调，
靠「对象名 = 内容摘要」+ 每次读校验保证完整性）。

> 说明：`dsh-attachment-local` 不在 `frontend/node_modules` 的 368 个包里，这一条依据的是
> `docs/PARITY.md` 对 `attachment-local` 的描述 + 本仓 `store.go` 的注释与 DSH 对 Windows
> chmod 的一贯规避（`dsh-subprocess-local/src/terminal.ts:204-216` 同款做法）。**属静态推断，标注为局限。**

**实际行为**：改动把 Windows 分支从 `os.Chmod(path, 0o444)` 改成 `return nil`。
`os.Chmod(0o444)` 在 Windows 上等于**置上 FILE_ATTRIBUTE_READONLY**，此后 `DeleteFile` /
`ReplaceFile` 返回 `ERROR_ACCESS_DENIED`——这是**真 P0**（升级/重装/清缓存都会踩），改掉是对的。

**差异（三条）**：

1. **理由写错了**。新注释说「the per-user directory already carries the access boundary, and the objects
   are verified byte for byte by digest」。但在 Windows 上 `Restrict(dir, 0o700)`
   （`store.go:191`）走的是 `Chmod`（`fsmode.go:29-36`）→ `ErrNoPOSIXMode` → `Restrict` 吞掉（`:38-44`），
   即**目录权限根本没被收窄**。所谓「per-user directory」在 Windows 上**没有被代码实现**，
   注释把一个未实现的性质当成既成事实。
2. **POSIX 上 0o400 也不是不可变**。`fsmode.go:58` 的 `os.Chmod(path, 0o400)` 对**属主无效**：
   属主随时 `chmod u+w` 再写。内容寻址对象的「只读」在 POSIX 同样是**提示**而非保证。
   真正的不可变要么靠 `chattr +i`（Linux，需特权）、要么靠目录不可写（POSIX 上是
   `0o500`/`0o700` 的目录 + `O_EXCL` 式 link），要么**在读路径上校验 digest**。
3. **篡改的后果是「被发现」而不是「不可能」**。读路径确实校验：`store.go:292-298` 在 link 命中已有对象时
   `digestFile(target)` 比对，不符报 `ATTACHMENT_CORRUPT`。所以恶意/意外改写**不会静默生效**，
   但会在读的时候变成**整条会话的附件读失败**（同摘要被污染 = 所有引用它的会话一起坏）。
   no-op 让「写入窗口」在 Windows 上比 POSIX 稍大（没有任何属性位挡一下），但**两者都不构成保证**。

**复现**：Linux 上 `chmod 400 f; chmod u+w f; echo x >> f` 成功（属主可改写）；
Windows 分支需 `GOOS=windows go vet ./packages/util/fsmode/`（本机只能静态确认编译通过）。

**建议修法**（与 DSH 对齐）：
- **删掉 `MakeReadOnly` 的两处调用**（`store.go:300`、`:435`），不保留「no-op on Windows」这个
  平台条件分支——它与 DSH 的「不调用」一致，且不给 POSIX 制造一致性假象。
- 把对象完整性放到**读路径**（已经做了 `digestFile`）与**写路径**（`os.Link` 的 `ErrExist` +
  digest 比对，也已经做了）；这两处才是 DSH 的保证点。
- 若确实想收紧 Windows 权限：用 `Restrict` 的 Windows 版本落地 **DACL**（`icacls "/inheritance:r"` 等价物，
  Go 侧走 `x/sys/windows` 的 `SetNamedSecurityInfo`），**不要**用只读属性。
- 注释改成「这里刻意不设只读属性：Windows 上它是删除屏障、POSIX 上对属主无效；完整性由 digest 校验保证
  （见 store.go 读路径）」，避免把不存在的目录边界写成前提。

**已声明/未声明偏差**：**未声明**（未提交改动，无对应文档条目；且注释本身陈述了未实现的性质）。

---

## T8（P2）`sourceLabel` 与 JS `new URL()` 不等价：`mailto:` 类产出空标签

**位置**：`packages/web/tool-web/search.go:87-99`。

**DSH 对照**（`frontend/node_modules/@deepseek-ai/dsh-tool-web/src/search.ts:68-77`）：

```ts
try { return new URL(url).hostname } catch { return url }
```

**实际行为**（真跑，Go 侧包内探针 + Node 侧同输入）：

| 输入 | DSH (`new URL().hostname`) | Go `sourceLabel` | 一致? |
| --- | --- | --- | --- |
| `https://example.com/x` | `example.com` | `example.com` | ✅ |
| `//example.com/x` | **抛 TypeError → 回退 `//example.com/x`** | `//example.com/x`（Go parse 不报错，scheme 为空 → 回退） | ✅ 结果同、路径不同 |
| `example.com/x` | **抛 TypeError → 回退原串** | 原串（scheme 为空 → 回退） | ✅ 结果同 |
| `mailto:a@b` | `""`（不抛） | `""`（`Hostname()` 为空） | ✅ |
| `foo:bar` | `""` | `""` | ✅ |

即：**5 个样本全一致**。原登记的「宽松」在结果层面**看不出来**——Go 的 `scheme == ""` 回退恰好覆盖了
JS 抛错的那两类。仍存在的差异只在**判定依据**：

- JS 允许但 hostname 为空的 scheme（`mailto:`, `foo:`, `file:`…）→ DSH 产出 `""`，Go 同样产出 `""`；
- Go 的 `url.Parse` 对 `"://x"`、`"http://[::1"` 等畸形串的接受/拒绝集合与 WHATWG URL 不同，
  会出现「DSH 抛→回退原串 / Go 解析成功→产出空 hostname」的 **`""` vs 原串** 分歧。

**复现**：本报告的 Go 探针 + `node -e "console.log(new URL('mailto:a@b').hostname)"`。畸形串样本可扩：
`"://x"`、`"http://a b/"`、`"\u0000"`。

**建议修法**：不要用 `net/url` 去模仿 WHATWG URL。最小对齐：把「回退」条件改成
**`parsed.Hostname() == ""` 也回退原串**——但这会把 `mailto:` 变回原串，与 DSH 相反。
正确做法：`switch` 在 `parsed.Opaque != ""`（`mailto:a@b` 这种）时返回 `""`，只有在
`err != nil` 或 `!strings.Contains(sourceURL, ":")` 时返回原串；或者直接引一个 WHATWG URL 解析
（Go 生态没有便宜的；考虑到影响只是**一个 UI 标签**，推荐**保留现状 + 在 PARITY 里登记为
「已知语义等价、判定机制不同」**，并补一组样本测试把表格钉住）。

**已声明/未声明偏差**：**已声明偏差**（`search.go:92-95` 注释写明「DSH 的 `new URL()` 对相对串抛错」，
方向说对了）。**但登记的严重度偏高**：样本显示 5/5 结果一致，属于「机制不同、效果等价」，可降为文档级。

---

## T9（P2）`list_agents` 把「会话还活着」当成 `running`，DSH 读的是 Agent 的 turn 状态

**位置**：`packages/subagent/subagent/list_children.go:139-142`（`activity := "inactive"; if _, live := sessions.Get(...); live {...}`）、
`packages/subagent/tool-subagent-control/list_agents.go:143`。

**DSH 对照**（`frontend/node_modules/@deepseek-ai/dsh-tool-subagent-control/src/list-agents.ts:21-24, :101`）：

```ts
function statusOf(agents, id) { return agents.get(id)?.status === 'running' ? 'running' : 'inactive' }
```

DSH 读的是**内存 Agent 注册表里那个 Agent 的 `status`**（见工具描述：「running means it is working;
inactive means no turn is executing」）。

**实际行为**：Go 的 `ListDescendants` 判据是 `sessions.Get(current.entry.ID)` 是否命中——即
**会话是否被加载/存活**，而不是**它此刻有没有在跑 turn**。一个已加载但空闲的会话会被报成
`running`，与工具描述直接矛盾（`list_agents.go:83-84` 的文案与 DSH 逐字节一致，行为却不一致）。
根侧 `list_agents.go:143` 走 `statusOf(agents, root.ID())`，**根用的是 `agents` 状态**——于是
**父子两条路径用了两套判据**，同一棵树里 `running` 的含义取决于层级。

**复现**：起两棵子代理，让叶子空闲但会话已加载，调 `list_agents` → 叶子显示 `[running]`。
（本条为读码确认；`subagent` 的完整运行时本机不好构造，故不附探针输出。）

**建议修法**：`ListDescendants` 的 activity 改读 `cordis.Get(ctx, coreagent.Key)` 的
`status == running`，与 DSH 的 `statusOf` 同源；或把这个判据提到 `ListEntry` 之外、由
`list_agents.go` 统一用 `statusOf`（与根一致），让 `ListDescendants` 只报告结构。

**已声明/未声明偏差**：**未声明**（`packages/subagent/subagent/PARITY.md` 未提）。

---

## T10（P2）`rows_test` 用宽松正则"钉死"bundle 行，实际已漂移且测试仍绿

**位置**：`packages/bundle/base/rows_test.go:27-42`、`packages/bundle/sdk-minimal/rows_test.go:27-42`
（两处同构，正则 `-\s*id:\s*'?...\s*\n\s*name:\s*'...'`）。

**实际行为**：`go test -tags purego ./packages/bundle/base/` → **ok**。但同一份数据与**参照版**
`frontend/node_modules/@deepseek-ai/dsh-base/cordis.patch.yml` 对比：

```
$ diff <(grep -E '^\s+- id: ' $P | ...) <(grep -oE 'ID: "[a-z0-9-]+"' packages/bundle/base/rows.go | ...)
24a25 > deepseek-auth            # Go 有、参照版无（参照版此处是别的包）
31d31 < tool-working-directory   # 参照版有、Go 无
32a33 > agent-preset-registry
39a41 > cli-account
56a59 > upstream-skills
93,94c96,97
< tool-executor-native / tool-executor-ptc   # 参照版
> tool-registry-native / tool-registry-ptc   # Go
```

而**按行 id 序列**比：`diff <(参照版 rows) <(Go Rows)` → **exit 0，完全一致**（102 行对 102 行）。
说明：**Go 的 `Rows` 是对着 `frontend/node_modules/@deepseek-ai/dsh-base` 生成的，那份是
0.2.3-alpha.3 的另一份发布**（与本机 `dsh[global]` 0.2.2-rc.5 的 base patch 差 8 处）。

问题是 `rows_test.go:32` 的正则**不带 `disabled` 行**，所以它只校验 `id`/`name`，**不校验**
「同 id 同 name 是否真的无条件启用」。而实际差异恰好落在**行为开关**上：

| 行 | 参照版（0.2.3-alpha.3） | `dsh[global]`（0.2.2-rc.5） | Go 侧实际行为 |
| --- | --- | --- | --- |
| `agent-preset-registry` | `disabled: true`（`patch.yml:176-178`） | 无该行 | base **无条件挂载** |
| `tool-registry-ptc` | `disabled: true`（`:541`） | 同名 + disabled | `app-boot/index.go:189` 把它列为 **requiredStartupEntryIds** → 必须激活 |
| `tool-fs` 的 `applyPatch` | 未设（默认按 `edit`） | `applyPatch: false` | 工具面实测 `default` 模式 **有** `apply_patch`（与参照版一致），但语义来自「未设」而不是「显式 false」 |

**差异**：`base/rows.go` 只保留了 `ID`/`Name` 两个字段（`rows.go:18-22`），**丢掉了 DSH 行上的
`disabled`/`config`**——而 `packages/bundle/base/PARITY.md` 已声明「patch 仍以 YAML 形式给宿主读
（`apps/cli`/app-boot 读原始 `cordis.patch.yml`）」，所以那条路径不受影响。**真正的风险是：
`Rows` 的"钉死测试"给了「Go 数据 == 参照」的错觉，但它连 `disabled` 都看不见**，一旦有人按
`Rows` 去生成组合（PARITY 里正好写「Go 工具和测试可以枚举它」），就会把 3 个本该 disabled 的行挂上。

**复现**：上面的两条 `diff`；`grep -n 'disabled' packages/bundle/base/rows.go` → 0 命中。

**建议修法**：`Row` 增加 `Disabled any`（保留 `!!js` 原文）与 `Config`，测试改成**顺序 + 逐字段**
比对（含 `disabled` 与 `config` 的键集）；或在 `PARITY.md` 里明确「`Rows` 只是 id/name 名录，
**不承载行为**」，并让 `TestRowsHaveUniqueIDsAndNames` 改名以避免误读。

**已声明/未声明偏差**：**已声明不足**（PARITY.md 说明了「不承载 config」，但测试名与断言都在暗示
「与发布 patch 一致」，而且实测已与 `dsh[global]` 不同源）。

---

## 核对过且一致（抽样清单）

每条都真跑或真读，未记差异：

| # | 项 | 证据 |
| --- | --- | --- |
| W1 | **web_search 多查询首因链路**（原登记的 P2） | `search.go:320-345` 用**无 cause** 的 `context.WithCancel` + `firstFailure` 互斥写入 + `wait.Wait()` 后返回 `firstFailure`，与 DSH `search.ts:278-293`（`AbortController` + `firstFailure` + `allSettled`）**逐语义一致**；探针：`runSearchQueries(3 queries, 1 bad)` → `err = provider exploded: primary cause (is context.Canceled: false)`。**已修** |
| W2 | 6 模式工具面（名称/顺序/description/input_schema/defer_loading/键序/分批/tool_addition/tool_choice/结果 meta） | `make e2e-tool-matrix`：default 33/33、plan 34/34、minimal 2/2、ptc 1/1、mcp 38/38、mcp-lazy 37/37，**全部「无差异」**，比对器自检 5/5 |
| W3 | `list_agents` 的 description 与 output schema | `list_agents.go:80-113` 与 `list-agents.ts:47-80` 逐字节一致（含 5 值 `status` 枚举与 `additionalProperties:false`）；渲染串 `describeListAgents`（`:65-74`）与 `:80-87` 的模板逐字节一致 |
| W4 | `bash` 的 description / 参数校验 / 渲染文案 | `index.go:196-219`（description）、`:169-187`（`ValidateBashArgs` 三条 `ToolArgsError`）与 `dsh-tool-bash/src/index.ts:103-124` 逐字节一致；`render.go:60-110` 的 marker 顺序（sandbox→timeout→stopped→signal→exit）与 `render.ts:77-81` 一致 |
| W5 | `tool-bash` promoted 的渲染文本 | `render.go:114-123` 与 `dsh-tool-bash/src/render.ts:77-81` 逐字节一致（`[still running after Nms; moved to background job ID]`，`jsNumber` 与模板字面量同格式） |
| W6 | 持久 bash 的 schema | 探针 `PROBESCHEMA` 输出与 `dsh-tool-bash-persistent/src/index.ts:30,419-429` 逐字节一致（`command` 单参数、无 `description`/`required` 之外字段） |
| W7 | `job_output` 的 `timeout_ms` 校验与文案 | `index.go:582-588`（`math.IsNaN/IsInf/<=0` + `json.Marshal` 引号）与 DSH 同构；`job_output` 默认 30s / 上限 600s（`index.go:800-801`）与 DSH `waitDefault/waitCap` 一致 |
| W8 | Windows 信号交付语义 | `subprocess-local/terminal.go:400-419` 与 `dsh-subprocess-local/src/terminal.ts:200-216` **逐句一致**（SIGINT → 写 `\x03`；SIGTSTP/SIGHUP → 同一句 `signal %s is unsupported on Windows; only SIGINT, SIGTERM, and SIGKILL are available`；SIGKILL 到 shell 本身 → 同句拒绝） |
| W9 | POSIX 进程组信号 | `spawn_unix.go:50-65`（`syscall.Kill(-pid, …)` + signal-0 探测 + `classifyGroupProbe`）与 DSH 的 detached-PGID 做法一致 |
| W10 | Windows kill-on-close Job | `win32-process/process_windows.go:126-144`（`CreateJobObject` + `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` + `AssignProcessToJobObject` `:241`）、`subprocess-local/windows_job_windows.go:38-52`（Terminate→`TerminateJob`）、`:109-114`（`TerminateForHostExit`）→ 进程树清理与 DSH 的「Job 拥有整棵子树」等价 |
| W11 | attachment 错误码白名单 | `attachment/error.go:12-38` 的 18 个 DSH 码**逐字一致**（顺序也一致），修复只**新增**了 `INVALID_PROMPT_CONTENT`（见 T6） |
| W12 | `AdmitPromptContent` 的 image/refs 配对 | 见 T6「核实 2」，两条构造点都保序，与 DSH `refs[next++]` 等价 |
| W13 | `lsp-stdio` 的配置校验文案 | `index.go:187` 的 `"lsp-stdio: servers must contain at least one server"` 与 DSH 同串；`Inject = [fs, lsp, subprocess]`（`:38`）与 DSH 一致 |
| W14 | 持久 bash 的并发序列化 | `index.go:711-741` 的 `ownerQueue.serialized` 与 `dsh-tool-bash-persistent/src/index.ts:405-416` 的 `prior.then(operation, operation)` 逐语义一致（含 finally 清理） |

---

## 局限

1. **本机只有 Linux**。T7 的 Windows 结论、T10 的 `!!js` 行、W8/W10 的 Windows 细节全部是
   **读码 + `GOOS=windows` 交叉编译**得出，没有 Windows 运行时验证；POSIX 上的 `chmod 400` 可改
   写性是实跑确认的。
2. **`dsh-attachment-local` 不在 `frontend/node_modules` 的 368 个包里**，T7 的「DSH 不做 makeReadOnly」
   依据的是本仓注释、DSH 对 Windows chmod 的一贯规避，以及 `docs/PARITY.md` 的描述，属**推断**。
3. **T1/T2 依赖一个带大量 `!!js` 与 `config` 的 YAML 组合**。我没有构造「完整 web profile +
   预设 patch 全挂」的运行树（`packages/boot/app-boot` 的 `requiredStartupEntryIds` 要求
   `tool-registry-ptc` 等行必须激活），所以**没有**给出「照 DSH 预设全挂之后能挂上几个」的实测数字；
   只给出了「当前 26 个内嵌 bundle 零引用」这一强证据。
4. **T5 的结论建立在 `grep` 上**：我用「`.PresentResult(` / `.PresentCall(` 在非测试代码里 0 命中」
   证明无消费者。若存在通过函数值间接调用（例如把 `definition.PresentResult` 存进 map 再调用），
   grep 会漏；但我同时核对了唯一的结果落盘点（`batch.go:353-368`）与 v4 schema 的字段集，
   两处都不含 view，故结论成立。
5. **T3 的复现依赖 `producer` 在 `cancel` 回调里同步结算**这一写法（本仓测试夹具
   `newProducer` 天然支持）。生产中「bash promotion 的 cancel 期间收尾」是否同样命中，我只做了读码推断，
   没有抓到真实 bash 进程的现场。
6. **T9 未跑探针**：`subagent` 的深层运行时本机不易构造，结论为读码。
7. **未覆盖**：`workflow`、`team`（`team_task_*` 仅经 dump 确认 schema 一致）、`document/*`、
   `deliverables/*`、`plan/*`（除 `exit_plan_mode` 的 tool_addition 一致性已由 TOOL-MATRIX 覆盖）、
   `mcp-client` 的握手/超时/复位细节、`lsp-stdio` 的 JSON-RPC 翻译。这些受本轮时间限制未逐条审计，
   **不代表没有问题**。
---

## 附：取证脚本清单（复现用，全部在仓库外或 `.tmp/`，已删除临时测试）

| 用途 | 位置 | 说明 |
| --- | --- | --- |
| 工具面 6 模式 dump | `.tmp/audit/tools/dump.mjs`（本报告作者自建，非产品文件） | 读 `bodies-<label>-<mode>.json` 首条请求的 `tools[]` 名字 |
| 工具面全量对照 | `tools/e2e/tool-matrix.mjs`（产品内脚本） | `ZK_TOOL_MATRIX_MODES`、`KEEP=1`、`ZK_TOOL_MATRIX_MD` |
| T3 jobs 竞态 | 临时 `packages/jobs/tool-jobs/zz_audit_probe_test.go`（已删） | 复用 `harness_test.go` 的 `setup`/`newProducer`/`world.call` |
| T4 bash presenter A/B | 临时 `packages/shell/tool-bash/zz_p_test.go`（已删） | 复用 `harness_test.go` 的 `foregroundOnly`/`definition`/`mustArgs` |
| T4 规范值可见性 | 临时 `packages/shell/tool-bash/zz_audit_probe_test.go`（已删） | `tryCall` 打 `result.Value`/`result.Meta` |
| T6 附件越界 | 临时 `packages/attachment/attachment/zz_audit_probe_test.go`（已删） | 复用 `attachment_test.go` 的 `newFake()` |
| T8 sourceLabel | 临时 `packages/web/tool-web/zz_audit_probe_test.go`（已删） | 包内直接调 `sourceLabel`；Node 侧 `new URL` 对照 |
| W1 首因链路 | 临时 `packages/web/tool-web/zz_audit_probe_test.go`（已删） | 注册一个「一个查询报错、其余查询等取消」的 provider 后调 `runSearchQueries` |
| T2/T9 预设挂载 | 临时 `packages/schedule/tool-schedule/zz_audit_probe_test.go`（已删） | `tools+systemPrompt` 已挂、`schedule` 未挂时 `Activate` 返回 nil 且 fiber 停在 `pending` |

`git status --short | grep zz` 在交付前为空。
