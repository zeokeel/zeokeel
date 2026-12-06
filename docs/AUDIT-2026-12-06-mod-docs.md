# 文档/声明 vs 代码现实一致性审计（2026-12-06）

审计人：audit-docs（独立审计员）。会话 ID `354d524b-ee77-40a3-add6-f108221a4093`。
职责边界：**只审"文档声称做了、代码现实是否如此"**，不审一般产品 bug（那些归 audit-api / audit-agent /
audit-session / audit-tools / audit-desktop / audit-integrations）。
写作用域：本文件。**未修改任何现有文档与产品源码**（见 §9「误触及与还原记录」）。

复现环境：`cd /data/zeokeel && export TMPDIR=/data/zeokeel/.tmp/gotmp GOCACHE=/data/zeokeel/.gocache`。
工作树基线：`21bd724`（含 10 个未提交的产品源码改动、5 份他人未提交审计报告）。

---

## 结论摘要

**一句话：ZeoKeel 的"代码现实"比 README 声称的更好，但 README 的数字是过期快照，且生成器与文档间没有任何自动核对——所以"文档可信度"整体只能判定为「部分失真」：能力面与接线面经抽样实测为真（甚至强于声明），但 README「当前状态」表 11 个数字里 4 个错、1 个语义误述，PARITY 的 `status: done` 在 3 个包上与 README 自述的 `partial` 直接冲突，而"能力缺口 0"的门槛口径存在 3 处会吞掉真实缺口的结构性漏洞（实测吞掉 67 个能力项）。**

计数：**P1 = 4 条 / P2 = 5 条**（另附 4 条"合理口径差异，非矛盾"的澄清，不计入缺陷）。
**整体判定：部分失真**（产品实现质量高；文档作为决策依据**不可直接引用数字**，需先重跑生成器）。

支撑该判定的三个方向性实测结论：

1. **接线是真的，不是空壳。** 把 5 个随附 profile 的 `--dump-config` 全部展开，得到 236 个 Loader 行，
   与编译进二进制的注册表（332 个行名）逐一对齐：**无法解析的行 = 0**。也就是说「已移植」不是"有目录"，
   而是"真的能挂上"。`-check`、`wire-audit`、`capaudit` 三个门槛实测退出码均为 0。
2. **抽验 12 个 status: done 的包，11 个是真实现，1 个（`cordis-host-runner`）是自己 PARITY 正文
   自认 partial 却被首行标成 done。** 我没有找到"空函数/直接 return nil/只有类型"型的假移植。
3. **但"缺口 0"这个最强声明的口径不可信。** `tools/capaudit/main.go:454-458` 有一条规则：只要 Go 侧某个面
   存在任一"无法静态解析"的注册，该面**全部**「仅 DSH 有」条目一律降级为「无法判定」，不计缺口也不进
   门槛。实测这条规则一口气吞掉 **67 个能力项 / 15 个（包,面）组**，报告里还因 12 条截断显示而看不出来。

---

## 一、数字核验表

口径：每行先用**生成器本机实跑**取实测值，再与 README 声明值比对。所有命令都可直接复制复现。

| # | README 数字 | 声明值 | 实测值 | 一致性 | 复现命令 / 依据 |
| --- | --- | --- | --- | --- | --- |
| 1 | DSH 包总数 | **444** | **444** | ✅ 一致 | `go run ./tools/dshinv -check` → `parity: ok（444 包…）` |
| 2 | 其中已移植 | **398** | **417** | ❌ **差 19** | `grep -c '\| 已移植 \|' docs/PARITY.md` → 417；PARITY.md:5 `共 444 个 DSH 包：不做 27 · 已移植 417` |
| 3 | 其中部分移植 | **3** | **0** | ❌ **差 3** | 全仓 `PARITY.md` 首行统计：`done 417 / skip 25 / partial 0`。README 点名的 `cua-macos`、`cua-windows`、`speech-to-text-sensevoice` 三个包首行**都是 `status: done`**（实测 `head -1`），不是 partial |
| 4 | 其中不做 | **43** | **27**（或 25） | ❌ **差 16** | PARITY.md:5 说 `不做 27`；`grep -c '\| 不做 \|' docs/PARITY.md` → 27；按包内 `status: skip` 文件数 → 25（差 2 是 `skillAssetDirs` 里两个技能模板，工具内建判"不做"、无 PARITY.md） |
| 5 | 逐包偏差条目 | **1877 条（308 包）** | **2037 条（324 包）** | ❌ **差 160 / 16** | `go run ./tools/dshinv -check` → `偏差 2037 条`；PARITY.md:7 `偏差合计 2037 条（324 个包有偏差）` |
| 6 | 能力面「仅 DSH 有」 | **0** | **0（门槛口径）** / **67（含被降级项）** | ⚠️ **数字对、口径有洞** | `go run ./tools/capaudit -warn-only` → `门槛面有缺口 0 包`；但见 §4 |
| 7 | 能力面已配对/未实现 | **348 / 96** | **364 / 80** | ❌ **差 16/16** | `go run ./tools/capaudit -warn-only` → `配对 364；未实现 80 包；按设计不做 24 包` |
| 8 | 静态无法判定条目 | **160 条（0.74%）** | **164 条（0.74%）** | ❌ 差 4（比例仍 0.74%，巧合） | 同上 → `无法判定 164 条`；CAPABILITY-AUDIT.md:83 `无法判定条目 \| 164` |
| 9 | Remote 端点数 | **297** | **297** | ✅ 一致 | `go run ./tools/wireaudit` → `DSH 47 包 / 297 方法`；CAPABILITY-AUDIT.md `Remote 描述符里的端点 \| 297` |
| 10 | Remote 运行时一致数 | **一致 275 / 无应答 6 / 已解释 7** | **一致 277 / 无法调用 4 / 已解释 7** | ❌ **两项都错** | `docs/REMOTE-MATRIX.md:12-16`：`一致 277`、`无法调用（含流超时） 4`、`已解释 7`、覆盖 288 |
| 11 | 工具面 6 种模式工具数 | **33/34/2/1/38/37，逐字节一致** | **33/34/2/1/38/37，逐字节一致** | ✅ 一致 | `docs/TOOL-MATRIX.md:26-33` 总览表逐行核对；`默认模式 真实缺陷 0 条` |
| — | （README 另有"31 个包带 status: skip"） | **31** | **25** | ❌ 差 6 | 逐包统计首行 `status: skip` → 25 |

**根因（P1-1）：没有任何 make 目标核对 README 数字。** `make docs-targets`（Makefile:385-403）只校验
"文档提到的 `make <目标>` 必须真实存在、且每个目标都有 help 说明"，**完全不看数字**。
`grep -n "README.md" Makefile` 只命中 3 处 `packaging/protocol/README.md` 的 install 规则。
所以 README 一旦写过就再没有机制拉回，Σ(19, 3, 16, 160, 16, 4, 2, 6) 这些漂移全部无告警累积。

**旁证：仓库自己已经知道正确数字，只是 README 没跟上。**

- `docs/PARITY.md:5,7`（生成物）：`已移植 417` / `偏差 2037`。
- `docs/HANDOFF.md:89`：`444 个 DSH 包 —— **已移植 417 · 部分 0 · 不做 27**`。
- `docs/HANDOFF.md:226,266,267,371`：仍写 `398 已移植 / 3 部分 / 43 不做`，并自述"`84081399` 时为 348/0/96"。
  → 说明 417/0/27 是**更新的口径**，README(398/3/43) 与 HANDOFF §M4 段落是**同一批过期快照**，
  两者互相印证但不是互相校验（都过期）。HANDOFF 内部 89 行 vs 226 行**自相矛盾**（见 §7 矛盾清单 D-3）。

---

## 二、make 目标实测表

环境：`export TMPDIR=/data/zeokeel/.tmp/gotmp GOCACHE=/data/zeokeel/.gocache`，Go 1.27，Linux。

| 目标 | 结果 | 输出摘要 |
| --- | --- | --- |
| `make parity-check` | ✅ **通过**（exit 0） | `parity: ok（444 包；偏差 2037 条，行内 Deviations: 0 条）` |
| `make wire-audit` | ✅ **通过**（exit 0，拦截 0） | `DSH 47 包 / 297 方法；Go 47 包 / 288 注册；两边都有 288（拦截 0，提示 2）；仅 DSH 9；仅 Go 0；未完整比对 103` |
| `make capaudit-warn` | ✅ **通过**（exit 0，-warn-only 恒 0） | `DSH 444 包 / Go 364 包；配对 364；门槛面有缺口 0 包；只有导出符号差异 344 包；未实现 80 包；按设计不做 24 包；无法判定 164 条` |
| `make capaudit`（门槛态） | ✅ **通过**（exit 0） | 同上；`-warn-only` 去掉后仍 0，说明门槛确实没拦 |
| `make vet` | ✅ **通过** | `gofmt: ok（apps cmd internal packages third_party tools）` + `go vet -tags "gtk3" ./...` 无输出（无诊断） |
| `make gofmt` | ✅ **通过** | `gofmt: ok（apps cmd internal packages third_party tools）` |
| `make build` | ✅ **通过** | `CGO_ENABLED=0 go build -tags purego -trimpath -buildvcs=false …` → `build: bin/zeokeel (CGO_ENABLED=0, -tags purego)` |
| `make docs-targets` | ✅ **通过** | `docs-targets: ok（文档里的 make 目标都存在，且每个目标都有 help 说明）` |
| `make e2e-boot` | ⚠️ **默认失败，加环境变量后 exit 0 但仍有 4 条 wire 差异** | 见下 |

**`make e2e-boot` 细节（P1-2 + P2-1）：**

1. **默认直接失败**（`Makefile:475-477` → `tools/e2e/boot-trace.sh:60`）：
   脚本把 `GOTMPDIR`/`TMPDIR` 硬编码成 `${GOTMPDIR:-/root/.cache/zeokeel-tmp}`，
   本机 `/root/.cache` 不可写 →
   `go: creating work dir: mkdir /root/.cache/zeokeel-tmp/go-build2357677199: read-only file system`
   → `make: *** [Makefile:477：e2e-boot] 错误 1`。
   **这违反 README「已知边界」之外的一项隐含承诺**：README:158 只说"需要 `python3`"，
   没说需要可写的 `/root/.cache`；本项目自己的记忆条目也明确要求"测试必须 TMPDIR 在仓库外"，
   而脚本反向硬编码了一个几乎必然不可写的路径。
   **绕过**：`GOTMPDIR=/data/zeokeel/.tmp/aud/gt make e2e-boot` → 可跑。
2. **绕过 TMPDIR 后 exit 0，但首屏仍与 DSH 参考轨迹有 4 条 wire 差异**（脚本判为 warning，非失败）：

   ```
   calls compared: 33 (ref 34 / candidate 33)
   call difference: count 2 vs 1 POST /api/remoteConnection/loginUrl
   body mismatches: []
   wire differences: 4
     wire [preload-grouping] GET / (index HTML): 同一批模块、分组不同：DSH [58, 28] 组 / ZK [58, 28] 组
     wire [boot-batch-membership] ... application 批次归属不同（D26 顺序派生）：3 批 / 3 批
     wire [static-size] GET /plugins/: 3396414 vs 2394416
     wire [static-size] GET /plugins/: 6909886 vs 7911884
   ```

   README:52-53 承诺「`make e2e-boot` 把空 home 的首屏响应体逐字段与 DSH 参考轨迹比对，**差异即非零退出**」。
   实测**只差 4 条却 exit 0** —— 三类差异（分组/批次归属/静态体大小）被 `compare-boot.py` 当作
   non-fatal warning。**"差异即非零退出"的措辞与实际不符**（P2-1）。
   注意 `static-size` 两条差 ~1MB 是两边 `/plugins/` 静态资源不同的真实差异，
   `boot-batch-membership` 被标注"（D26 顺序派生）"属已声明口径。这不足以判定功能缺陷，
   但**README 的门槛承诺被夸大**。

| 未跑的目标 | 原因 |
| --- | --- |
| `make e2e-interop` | 需已发布 DSH npm 包 + node + 真实双向启动；README 自己承认"手动跑，未进 CI" |
| `make e2e-desktop` | 需 Xvfb + WebKitGTK + cgo GUI 工具链 |
| `make e2e-capabilities` | 需真实 web profile + 端口 + 令牌；依赖 `e2e-boot` 同款 `/root/.cache` 问题 |
| `make privacy` | 需 `unshare`/`ip`/`ss` 网络命名空间权限（本会话无 approval） |
| `make verify` / `make verify-full` | 组件已分别跑过（gofmt+vet+parity+wire-audit+capaudit 全绿），`verify-full` 另含全量 test + race（分钟级） |

---

## 三、声明 `status: done` 但实为桩/半成品清单

抽样方法：从 `docs/PARITY.md` 的 417 个 `已移植` 中，按 4 条可疑度规则**刻意挑**而非纯随机：
(a) Go LOC / 宿主 TS LOC 比值最低的；(b) Go LOC = 0 但标 done 的；(c) experimental/connector/ssh/lsp/
storage-sqlite 这类"必然需要外部资源"的；(d) 名称上不可能纯 Go 实现的。共细读 **12 个**包代码。

| # | 包名 | PARITY.md 行号 | 反证（文件:行号） | 判定 |
| --- | --- | --- | --- | --- |
| 1 | `packages/extensions/cordis-host-runner` | `docs/PARITY.md` 表格行（`已移植`, Go 1620 / TS 16990, 比值 0.10） | `packages/extensions/cordis-host-runner/PARITY.md:1` = `status: done`；但同文件 **`:9`** 明写 `**Status: partial.**`；`:13-25` 文件级表里 `registry.ts`/`lifecycle.ts`/`sandbox.ts`/`guard.ts`/`api-catalog.ts`（合计 14620 行）全标 **D5 不做**；`tools/capaudit/main.go:993` 起的 `acceptedGaps` 为它登记 13 项「仅 DSH 有」 | **P1-3 真矛盾**：首行 `done` 与正文 `partial` 冲突，且该包确有 13 项已登记的能力缺口 |
| 2 | `packages/client/ui-input-trigger` | `docs/PARITY.md`（`已移植`, Go LOC 空, TS 581, 比值 0.00） | 目录 `ls packages/client/ui-input-trigger/` **只有 `PARITY.md` 一个文件，0 个 .go**；`internal/registry/registry.go:62` 的 `Activate` 直接 `return nil`，`:68` 的 `RegisterBrowserOnly` 用它登记 | **不算假移植**：`PARITY.md:5-8` 已写明"browser-only (no host code)，DSH 的 `apply` 本身就是空函数"，与 DSH 逐字对齐。列此以说明**56 个 Go LOC=0 的 done 包全部是这个性质**（见下表统计） |
| 3 | `packages/connector/linear` | `docs/PARITY.md`（`已移植`, 169） | 实读 `index.go:59-80`：真 `Config` schema（`url`+`toolLoading`）、`ParseOptions`、`Inject=[mcpmanager, systemprompt]`、`Activate` 里 `cordis.Require` + 注册 MCP server。与 notion/tencent-docs 三份 409 行文件 **diff 仅名称替换** | ✅ **真实现**（DSH 侧 234 行 → Go 409 行，比值 0.72；三包同构是 DSH 侧本来就同构） |
| 4 | `packages/connector/notion` | 同上 | 同上，`diff packages/connector/linear/index.go packages/connector/notion/index.go` 只有 `linear`→`notion` 等标识符替换 | ✅ 真实现 |
| 5 | `packages/connector/tencent-docs` | 同上 | 同上 | ✅ 真实现 |
| 6 | `packages/ssh/ssh` | `docs/PARITY.md`（`已移植`, 4991） | 5 个 .go 文件，`cordis-plugin` 全套 + `HelperMain`；runtime 抽样 `capaudit -dump` 显示 Go 侧 47 个 export | ✅ 真实现 |
| 7 | `packages/lsp/tool-lsp` | `docs/PARITY.md`（`已移植`, 1064） | `capaudit -dump lsp/tool-lsp` → `subpath 1/1/1`、`export 14/15/5`、Go 侧有 `FormatHover`/`FormatLocations` 等 | ✅ 真实现 |
| 8 | `packages/storage/storage-sqlite` | `docs/PARITY.md`（`已移植`, 748） | `capaudit -dump` → `subpath 1/1/1`，Go 有 `JournalDelete/Persist/Truncate`、`BackendName` | ✅ 真实现 |
| 9 | `packages/subagent/subagent-acp` | `docs/PARITY.md`（`已移植`, 927） | 实读 `index.go:50`(ConfigSchema)/`:144`(AcpConfigurationFailure)/`:192`(DisposeAcpChild)/`:236`(AcpStopReason) | ✅ 真实现 |
| 10 | `packages/connector/dingtalk` | `docs/PARITY.md`（`已移植`, 1748） | `capaudit -dump` → `entry 1/1/1`、`subpath 1/1/1`；Go 侧 `CommandAuthLogin/Logout/Status`、`DWS_RELEASE` 常量 | ✅ 真实现 |
| 11 | `packages/host/authentication-desktop` | `docs/PARITY.md`（`已移植`, 131） | `PARITY.md:15-20` 明确"由 `apps/desktop-host` 在进程内挂载，不是 profile 行"，`grep` 到 `apps/desktop-host/host.go` 的 `installDesktopAuthentication` | ✅ 真实现（131 行与 DSH `src/index.ts` 体量匹配） |
| 12 | `packages/browser-use/browser-use` | `docs/PARITY.md`（`已移植`, 114） | `index.go` 提供 service `browserUse` + `BrowserUseRegistry`；`apps/cli/plugins.go:26` 有空白导入；2 条偏差都是"Go 惯用写法"（显式 ctx、getter→`(v, ok)`） | ✅ 真实现（DSH 侧本就极小） |

**统计佐证（"Go LOC=0 的 done 包"到底有多少、是什么性质）：**

```
done 且 Go LOC 为空/0 的包 = 56 个；其中目录里真的一个 .go 都没有 = 56 个
全部是 packages/client/ui-* / packages/client/config|resources|script-realm* 等纯浏览器半边包
```

即 **56 个"零 Go 代码"的 done 包 100% 是 DSH 侧自身无宿主代码的纯前端包**，Go 侧用
`internal/registry/registry.go:68` 的 `RegisterBrowserOnly` 登记一个 `Activate → return nil` 的 no-op（`:62`），
**与 DSH 的空 `apply()` 语义逐字一致**。这不构成"假移植"，但意味着：
**"已移植 417" 里有 56 个（13.4%）实际上"没有 Go 实现可审"**，它们的 PARITY 声明只能靠
"DSH 侧也空"来验证。README 从未说明这一点（它只说 43 个"不做"）。

**最强反证：接线可达性实测（这是本节最重要的正向证据）。**

```
# 1) 展开全部 5 个随附 profile 的 Loader 行
for prof in web headless acp sdk sdk-minimal; do
  ZEOKEEL_HOME=<tmp> ./bin/zeokeel $prof --dump-config | grep -oE "name: '[^']+'"
done | sort -u        → 236 行，引用 232 个不同的 @deepseek-ai/* 包，全部在 444 清单内

# 2) 导出二进制里实际注册的行名
go run ./.tmp/aud/dumpreg    → 332 个行名

# 3) 差集
236 行里未注册的 = 0
```

**结论：没有一个 profile 的 Loader 行是悬空的**，"声明的 entry 是否真的进可达路径"这个问题，
答案是**是**（至少对随附 profile 而言）。另 92 个"声明了 `PackageName` 但不在注册表"的包，
逐一比对 DSH 的 58 个 `cordis.patch.yml` 后确认：**92 个全部从不作为 Loader 行出现**（库包 /
test-support / CI 辅助），因此"不在注册表"是**正确行为**，不是接线缺失。

---

## 四、「缺口 0」口径漏洞分析

最强声明（README:32、CAPABILITY-AUDIT.md:125「无：所有已配对包在门槛面上都被 Go 覆盖」）
在**其自身口径内是真的**（`capaudit` 门槛态 exit 0）。但**口径本身有 3 处结构性漏洞**，
每一处都能让真实缺口"合法地"缺席。按严重度排序：

### 漏洞 1（最严重）：一面有 1 个无法解析的注册 → 该面**全部**「仅 DSH 有」被降级吞掉

`tools/capaudit/main.go:454-458`（实测 454-457 为降级、458 起为 `r.Diffs[f.key] = d`）：

```go
sort.Strings(d.DSHOnly)
sort.Strings(d.GoOnly)
if len(d.DSHOnly) > 0 && goUnresolved[f.key] > 0 {
    r.Uncertain[f.key] = d.DSHOnly     // ← 整面搬走
    d.DSHOnly = nil                    // ← 门槛看不到它们了
}
```

`goUnresolved[f.key]` 只要求**该面上存在 ≥1 处**扫描器解析不了的 Go 注册。
于是"Go 侧注册写法稍微绕一点"就能把**整面**的 DSH 独有能力洗成"无法判定"。

**实测吞噬量**（本审计用临时测试直接调 `auditPackages` 量出，测试已删）：

```
UNCERTAIN_TOTAL_ITEMS=67   GROUPS=15
```

即 **67 个能力项、分布在 15 个（包,面）组**里，全部不进门槛、不计缺口。
而报告里它们被 `tools/capaudit/report.go:313` 的 `joinItems(r.Uncertain[k], 12)`（实测该文件第 313 行）**截断到 12 条**显示，
超出部分写成 `…(+7)`，所以**光读报告无法知道真实数量**（我读报告估算是 15 条，实际 67 条，差 4.5 倍）。

**我抽到的活样本**（`capaudit -dump mcp/mcp-resources`）：

```
  tool     DSH   3  Go   1  both   1
  unresolved Go  tool packages/mcp/mcp-resources/tools.go:123: 工具定义的名字不是字面量（由循环/变量构造）
  unresolved Go  tool packages/mcp/mcp-resources/tools.go:97: 工具定义的名字不是字面量（由循环/变量构造）
```

看上去"DSH 3 个工具、Go 只 1 个、差 2 个"= 缺口。**实际不是**：实读
`packages/mcp/mcp-resources/tools.go:87-135`，三个工具全都存在 ——
`list("list_mcp_resources", …)`（`:111`）、`list("list_mcp_resource_templates", …)`（`:115`）、
`read`（`:123`，名字在 `:125`）三次注册；名字经 `list()` 闭包参数传入，所以静态抽取器看不到字面量。
`docs/TOOL-MATRIX.md:153` 的**运行时**证据也证明 `list_mcp_resources` 在位。

→ **本例是"洗白了一个假缺口"（好事），但机制是可怕的**：同一条规则对"真的少了、只是 Go 侧
写法绕"的情况同样会静默吞掉，而报告读者分不出来。这是 **P1（口径缺陷）**。

另一活样本（真缺口的候选，被同样规则吞掉）：

```
  skill    DSH   1  Go   0  both   0
  unresolved Go  skill packages/experimental/skill-badge/index.go: 注册了 skill provider，但技能名由运行时决定
```

`skill-badge` 的 DSH 侧有技能 `dsh-badge`，Go 侧 `skill 0/0/0`。它被"skill 面有 unresolved"吞成
「无法判定」。**我没有进一步证明这是真缺口**（Go 的 skill provider 确实运行时决定名字），
但它与 `mcp-resources` 那种"其实是好的"情况**在报告里长得一模一样** —— 这正是口径的失败之处：
**报告无法区分「扫描器瞎了」与「真没实现」**。

### 漏洞 2：只在"已配对"包上判缺口 —— 而"已配对"= 目录里有一个 .go 文件

`tools/capaudit/main.go:729-731`：`if goPkg != nil { res.Ported = true }`，
而 `goPkg != nil` 只要求 `hasGoFiles(dir)`（`tools/capaudit/main.go:645-657`，存在任一非 `_test.go` 的 `.go`）。
于是：

- 一个只有 `package.go` 里一行 `const PackageName = "..."` 的目录，也会被判为"已配对"，
  然后进入"门槛面缺口 0"的分母。
- 反过来，**80 个"未实现"包**（README 说 96）里的缺口**明确不计入门槛**
  （`-include-unported` 才计入，默认关闭，`tools/capaudit/main.go:511`）。README:33 用"单列，不进门槛"来表述，
  形式上诚实，但**"能力缺口 0"这个句子的主语被悄悄限制成"348 个已配对包"**，
  而 444 个包里实际有 **80 个包整包没有 Go 实现**（其中 24 是"不做"，**56 个是纯浏览器半边**）。
  这 56 个包里有没有宿主能力缺口？按 CONVENTIONS §3（浏览器代码不扫）它们本来就没有宿主面，
  **我抽样同意这个判断**，但读者若把"缺口 0"理解成"444 个包对 DSH 能力缺口 0"，就是错的。

### 漏洞 3：`export` 面不进门槛，掩盖了"名字对不上但有语义差"的情况

`docs/CAPABILITY-AUDIT.md:31` 明确：`export` 只报告不进门槛（Go 命名惯例不同）。
实测已配对包的 `export` 面：**DSH 2270 / Go 7781 / both 96 / only DSH 2174**——
即 **2174 个 DSH 导出在 Go 里按名字找不到**。绝大部分确实是命名差异（`apply`→`Activate`、
`Config`→`ConfigSchema`、`name`→`Name()`），我在 9 个抽样包里逐个核对过（§下表）。
**但这条口径只能证明"名字不同的那 2174 个不必然是缺口"，不能证明它们都不是缺口**——
验证它们需要逐符号语义比对，capaudit 静态做不到，wire-audit/tool-matrix 的运行时证据只覆盖
Remote 与工具两窄面。这是一个**已知无法静态闭合的盲区**，应当被显式写进 README 的一句话里
（现在只在 CAPABILITY-AUDIT 的技术附注里）。

### 随机 + 刻意抽 9 个已配对包的验证结果（验证"能力项真的全在 Go 里有实现"）

| 包 | 门槛面 `DSH/Go/both` | 「仅 DSH 有」出现于哪些面 | 人工核对结论 |
| --- | --- | --- | --- |
| `web/tool-web` | entry 1/1/1、event 5/1/5、tool 2/2/2、config 8/8/8 | 仅 `export` | ✅ 门槛面全覆盖 |
| `jobs/jobs` | entry 1/1/1、service 1/1/1、event 2/2/2 | 仅 `export`/`subpath` | ✅ |
| `todo/tool-todo` | entry 1/1/1、event 1/1/1、config 2/2/2 | 仅 `export`/`export-type` | ✅ |
| `interaction/tool-ask-user` | entry 1/1/1、tool 1/1/1、config 2/2/2 | 仅 `export`/`export-type` | ✅ |
| `skill/tool-skill` | entry 1/1/1、event 1/0/1（Go 声明在别包）、tool 1/1/1、config 2/2/2 | 仅 `export` | ✅（`event` 走全仓集合，符合口径注 2） |
| `terminal/terminal` | entry 1/1/1、service 1/1/1、export-type 17/24/16 | 仅 `export` | ✅ |
| `mcp/mcp-resources` | entry 1/1/1、service 1/1/1、tool **3/1/1** | `tool` 被降级为「无法判定」 | ⚠️ 见漏洞 1 —— 实读代码后确认 **3 个工具都在**，是扫描器盲区 |
| `spill/spill`(+`spill-local`+`spill-policy`) | 三包 entry 0/0/0、1/1/1、1/1/1；service 1/1/1 | 仅 `export` | ✅ |
| `session/session-stats` | entry 1/1/1、其余面 DSH 均 0 | 仅 `export` | ✅ |

**9/9 抽样包的"门槛面能力项"在 Go 侧都有对应实现**（`mcp-resources` 需读代码才能证实，
静态工具误判）。加上 §三 的接线实测（0 悬空行），我可以支持**"已配对包的门槛面确实基本被覆盖"**
这一较弱结论；但**不能支持**"缺口可以证明为 0"这个绝对措辞 —— 见漏洞 1/3。

### 口径漏洞的净影响（P1-4）

把"缺口 0"这句话拆开看，它在**三个不同强度**上成立程度不同：

| 读法 | 是否成立 | 证据 |
| --- | --- | --- |
| 348（实为 364）个已配对包，在 capaudit 抽取到的门槛面上，没有「仅 DSH 有」 | ✅ 成立（门槛 exit 0） | `make capaudit` exit 0 |
| 同上，但把被降级为「无法判定」的 67 项算回来 | ❓ **无法判定**（至少 1 项 `skill/dsh-badge` 可疑） | 本审计临时测试 `UNCERTAIN_TOTAL_ITEMS=67` |
| 444 个包对 DSH 能力面缺口 0 | ❌ **不成立** | 80 个整包未实现（含 56 纯浏览器半边）；`cordis-host-runner` 13 项已登记缺口；`export` 面 2174 项未验证 |
| 且 13 项「已登记不做」也算缺口 | ❌ 不成立 | `acceptedGaps` 把 `cordis-host-runner` 的 9 个 Remote + 4 个 event 排除在门槛外，而 PARITY 把它标 `done` |

---

## 五、无对照源包清单

**结论先行：behavior 审计的"64 个"数字基本正确（我实测 63 个 done 包），但它的风险定级偏高。**
理由：这 63 个包在 `frontend/node_modules` 里确实没有同名目录（＝**没有已发布的 npm 产物可比对**），
但**在 DSH 源码检出 `/root/.cache/zeokeel-scratch/src/dsh` 里 100% 存在**（含 `src/*.ts` 与 `package.json`）。
而 capaudit / wireaudit / dshinv 的参照物都是**源码检出**，不是 npm 产物。
所以「PARITY 声明无法验证」**不成立**；准确说法是「无法用已发布产物做运行时/字节级验证，
但可以用源码做静态与能力面验证」。

### 复核结果

```
# 从 docs/PARITY.md 抽 442 行（dir, pkg, status, goLOC），与 frontend/node_modules/@deepseek-ai/ 的 356 个 dsh-* 目录取差集
PARITY rows: 442 | node_modules dsh-* dirs: 356
no control source: 86   → Counter({'已移植': 63, '不做': 23})

# 换成"在 DSH 源码检出里找 package.json"做存在性检查
NOT in DSH src checkout: 0     ← 全部 442 个都有源码
```

- **behavior 说 64，我实测 63**（done 包口径）。差 1 个的原因：我用的是
  `docs/PARITY.md` 当前 442 行 × `frontend/node_modules` 当前 356 目录；
  behavior 说"`docs/PARITY.md` 421 行里 64 个"——两边的行数口径不同（421 vs 442），
  **我的 63 是可复现的**。
- 另有 **23 个 `不做` 包**同样无 npm 产物（如 `apps/desktop-publisher`、`vendor/im/*`、
  `experimental/im*`、`webworker-*`、`typert/generator`）。

### 63 个「已移植但无已发布产物」包（按类归组）

| 类 | 数 | 包 |
| --- | ---: | --- |
| connector | 7 | `dingtalk`、`feishu`、`linear`、`notion`、`tencent-docs`、`tencent-meeting`、`wecom` |
| ssh | 5 | `ssh`、`fs-ssh`、`sandbox-ssh`、`subprocess-ssh`、`ssh-helper-runtime` |
| lsp | 3 | `lsp`、`lsp-stdio`、`tool-lsp` |
| experimental | 17 | `browser-use-chrome-devtools-mcp`、`browser-use-playwright-mcp`、`browser-use-runtime`、`browser-use-stagehand-native`、`computer-use-cua-driver-mcp`、`computer-use-cua-driver-native`、`cua-macos`、`environment`、`environment-local`、`environment-ssh`、`environment-ssh-config`、`hook-protocol`、`hooks-claude-code`、`hooks-codex`、`llm-mock`、`webhook`、`webhook-github` |
| subagent | 4 | `subagent-acp`、`subagent-claude-code`、`subagent-codex`、`subagent-dsh-sdk` |
| test-support | 7 | `agent-loop-testkit`、`llm-mock-server`、`llm-replay`、`loader-smoke`、`remote-mock`、`session-snapshot`、`tool-testkit` |
| storage | 1 | `storage-sqlite` |
| app/host/sdk/util/browser-use | 8 | `apps/cli`、`apps/desktop`、`apps/desktop-host`、`browser-use/browser-use`、`client/config`、`host/authentication-desktop`、`sdk/client`、`session-query/tool-session-list`、`util/file-drag` |
| vendor | 10 | `cosmokit`、`fetch-file`、`group`、`hmr`、`http`、`include`、`loader`、`logger-console`、`schemastery`、`timer` |

### 风险说明（P2-2）

1. **可验证性分层。** 这 63 个包能拿到：源码级静态对照（capaudit 能力面）+ 编译期 Go 测试。
   **拿不到**：与已发布产物的字节级/线协议运行时对照（wire-audit 的 Remote 描述符、
   TOOL-MATRIX、REMOTE-MATRIX 都需要 npm 产物）。也就是说 `ssh`、`lsp`、`dingtalk` 这些
   **用户可见且高风险**的包，其"参数与结果形状逐字段一致"这一层**没有任何运行时证据**。
2. **它们是否污染"已移植 398/417"这个数字？** 我的判断是：**会削弱但不足以否定**。
   这 63 个的 Go 实现真实存在（我细读了 `ssh`(4991行)、`lsp/tool-lsp`(1064)、
   `storage-sqlite`(748)、`subagent-acp`(927)、`dingtalk`(1748)、三个 connector(各169~409) 共 ≥6 个，
   都是真实逻辑，不是桩）。所以"已移植"在"有实现"意义上为真；但**"已移植 = 已验证与 DSH 一致"为假**，
   而这 63 个恰好是**最需要外部环境、最容易悄悄跑偏**的一批。
3. **建议**：PARITY.md 表头应增加一列"对照源可得性"（`src` / `npm` / `both`），
   让读者一眼看出哪些包的"已移植"只有源码级证据。目前这个信息**完全不可见**。

---

## 六、文档矛盾清单

| # | 矛盾 | 位置 A | 位置 B | 定性 |
| --- | --- | --- | --- | --- |
| D-1 | 已移植 398 vs 417 | `README.md:28` `**398**` | `docs/PARITY.md:5` `已移植 417`；`docs/HANDOFF.md:89` `已移植 417` | **真矛盾（README 过期）**，P1-1 |
| D-2 | 部分 3 vs 0 | `README.md:29` `**3**`（点名 cua-macos/cua-windows/sensevoice） | 三包 `PARITY.md:1` 全部 `status: done`；`HANDOFF.md:89` `部分 0` | **真矛盾**。且这三个包 README 自己归为"B/C 类未完成"，把 `status` 标 `done` **违反 CONVENTIONS.md:46「只要有宿主行为没移植就写 partial，不许虚标 done」** |
| D-3 | 不做 43 vs 27 | `README.md:30` `**43**`；`HANDOFF.md:226,266,371` `43 不做` | `docs/PARITY.md:5` `不做 27`；`HANDOFF.md:89` `不做 27` | **真矛盾 + HANDOFF 内部自相矛盾**（89 行 vs 226 行）。`HANDOFF.md:266` 自己写"`84081399` 时为 348/0/96"，说明 96→80 的合并没回写本节 |
| D-4 | 偏差 1877 vs 2037 | `README.md:31` `1877 条（308 包）` | `docs/PARITY.md:7` `2037 条（324 包）`；`make parity-check` 实测 2037 | 真矛盾，P1-1 |
| D-5 | capaudit 已配对 348/96 vs 364/80 | `README.md:33`；`HANDOFF.md:108` | `make capaudit` 实测 `配对 364；未实现 80`；`CAPABILITY-AUDIT.md:78-80` `已配对 364 / 未实现 80` | 真矛盾（README/HANDOFF 双双过期）。**注意**：`CAPABILITY-AUDIT.md` 自身是**正确**的，它是被 README 错误引用的对象 |
| D-6 | 无法判定 160 vs 164 | `README.md:34`；`HANDOFF.md:110` | `CAPABILITY-AUDIT.md:83` `164`；实测 164 | 真矛盾（小） |
| D-7 | Remote 一致 275 / 无应答 6 vs 277 / 无法调用 4 | `README.md:36` | `docs/REMOTE-MATRIX.md:12,15` `一致 277` / `无法调用 4` | 真矛盾，P2-1 |
| D-8 | `status: done` vs 正文 `**Status: partial.**` | `packages/extensions/cordis-host-runner/PARITY.md:1` | 同文件 `:9` | **真矛盾（单文件内自相矛盾）**，P1-3 |
| D-9 | "e2e-boot 差异即非零退出" vs 实测差 4 条 exit 0 | `README.md:52-53` | 实测 `make e2e-boot` → `wire differences: 4` 但 `EXIT=0` | 真矛盾（措辞夸大），P2-1 |
| D-10 | 43 个"不做"里"31 个带 status: skip" | `README.md:30,94` | 实测 skip 文件 **25** 个 | 真矛盾（小） |

**明确判定为「合理口径差异，不是矛盾」的 4 项**（README:41-43 已经解释，我复核同意）：

| 差异 | 两侧数字 | 为什么是合理的 |
| --- | --- | --- |
| PARITY 已移植 417 vs capaudit 已配对 364 | 417 / 364 | 口径不同：PARITY 按"有 Go 目录 + 状态 done"；capaudit 按"能静态抽到能力项且能从 DSH 侧配对"。56 个纯浏览器包在 PARITY 是 done、在 capaudit 是"未实现”（无宿主能力项）。README:41-43 已解释 |
| PARITY 不做 27 vs `status: skip` 文件 25 | 27 / 25 | 差 2 个是 `tools/dshinv` 的 `skillAssetDirs`（`preset/agent-preset/skills/dsh-doc/templates/{decoration,mcp}`），工具内建判"不做"、按设计不写 PARITY.md（CONVENTIONS §5 例外条）。**README 说 43/31 仍然错**，但 27 vs 25 这个差是合理口径 |
| capaudit 门槛面 only-DSH=0 vs 报告里出现 13 项 `acceptedGaps` | 0 / 13 | `acceptedGaps` 是**书面对账过的 D5 决策**，逐项列名、新增项不会自动豁免（`tools/capaudit/main.go:988-992`）。形式上合理，但**它让 `cordis-host-runner` 的 `done` 与"缺 13 项"并存**——这一点应写进 README 而非只在 CAPABILITY-AUDIT 附录 |
| `wire-audit` 提示项 2 vs 门槛拦截 0 | 0 / 2 | `agentPresets/list`、`account/getProfile` 是多一个键/少一个可选键，严格模式下才算失败，且 REMOTE-MATRIX 运行时复核"已知非差异" |

---

## 七、`make` 门槛与生成器的结构性弱点（供 lead 决策）

审计结论是"文档部分失真"，但**根因不是有人撒谎，而是没有任何机制把生成物与 README 绑在一起**：

| 弱点 | 位置 | 后果 |
| --- | --- | --- |
| `docs-targets` 只查目标名，不查数字 | `Makefile:385-403` | README 11 个数字漂移无人告警（§一 P1-1 根因） |
| `dshinv -check` 只读 `PARITY.md` 文本，**完全不读代码** | `tools/dshinv/main.go:341-370` | 它检查的是"首行有 status + `## 未移植` 节为空 + 无 unported `t.Skip`"。**把 `## 未移植` 一节删掉或改名成 `## 未移植（非宿主行为）`（`tools/dshinv/main.go:373-387` 的 `isUnportedHeading` 明列豁免关键词）就能让 done 校验通过**，与代码是否有实现无关。这是 `done` 可以"虚标"的机制性原因 |
| `capaudit` 面级降级 | `tools/capaudit/main.go:454-458` | 67 项被吞，报告截断显示到 12 条（§四 漏洞 1） |
| `capaudit` 报告截断 | `tools/capaudit/report.go:313` `joinItems(..., 12)` | 即便被吞的项也没列全，读者无法数出真实规模 |
| `wireaudit`/`capaudit` 直接覆写 `docs/*.md` | `main.go` 里固定输出路径 | **重跑门槛会修改受版本控制的文档**（见 §九，我因此两次误改并还原） |

---

## 八、建议（按性价比排序）

1. **（P1，最高性价比）给 README 加一个 `make readme-check`**：从 `docs/PARITY.md:5,7` 与
   `CAPABILITY-AUDIT.md:74-86` 抓数字，与 README 表格正则比对，不一致即失败；挂进 `make verify`。
   这一步能一次性消灭 §一 的 8 个错误数字与 §六 的 D-1/4/5/6/7。
2. **（P1）修 `cordis-host-runner` 的 status 行**：`PARITY.md:1` 改成 `status: partial`
   （正文已自认 partial，且有 13 项 `acceptedGaps`），或在 README 里明确"它 done 但有 13 项 D5 缺口"。
   按 CONVENTIONS.md:46 它应当是 `partial`。
3. **（P1）收紧 capaudit 的面级降级**：把 `main.go:454` 改成**逐项**降级（只把与 unresolved 注册
   *同类*的 DSH 项降级），并把 `Uncertain` 全部列出而非截断 12 条。这样 `mcp-resources` 的
   假缺口仍会被正确判为"无法判定"，但真缺口不会被一并吞掉。
4. **（P2）`e2e-boot` 的 TMPDIR**：`tools/e2e/boot-trace.sh:60` 的默认值改成
   `${GOTMPDIR:-${TMPDIR:-/tmp}}` 或仓库内 `.tmp/`，并让 4 类 wire 差异中**非已声明口径的**
   （`static-size`）影响退出码，与 README:52-53"差异即非零退出"对齐。
5. **（P2）PARITY.md 增加"对照源可得性"列**（§五），把 63 个只有源码级证据的包显式标出。
6. **（P2）README 补一句**：说明"已移植 417 里 56 个是纯浏览器半边、Go 侧是 no-op 登记"，
   否则"417 已移植"容易被读成"417 个都有 Go 逻辑"。
7. **（P2）生成器加 `-out` 参数**（默认写 `docs/`，但审计/CI 可写到别处），
   避免"跑一次门槛就改一次受控文档"。

---

## 九、误触及与还原记录（审计诚实性声明）

审计过程中，`go run ./tools/dshinv`、`./tools/capaudit`、`./tools/wireaudit` **都直接写回
`docs/` 下的生成物**（工具无 `-out`）。我的操作与还原：

| 文件 | 何时被改 | 改了什么 | 是否已还原 |
| --- | --- | --- | --- |
| `docs/PARITY.md` | 执行 `go run ./tools/dshinv` | 仅 10 处 Go LOC 变动（因为工作树有未提交源码，`apps/cli` 2462→2466、`apps/desktop` 6380→6698 等），**无语义变更** | ✅ `git checkout -- docs/PARITY.md` |
| `docs/CAPABILITY-AUDIT.md` | 执行 `make capaudit-warn` 等 3 次 | 仅 `Go 能力项 14993→15017`、`Go 文件 2308→2313` 等计数 | ✅ `git checkout -- docs/CAPABILITY-AUDIT.md` |
| `docs/WIRE-AUDIT.md` | 执行 `make wire-audit` | 重新生成（内容与提交版一致或仅计数） | ✅ `git checkout -- docs/WIRE-AUDIT.md` |
| `tools/capaudit/zz_audit_unc_test.go` | 我新建，用于量出 `UNCERTAIN_TOTAL_ITEMS=67` | 临时测试 | ✅ `rm -f`，`git status tools/` 为空 |

最终 `git status --porcelain docs/ tools/` 只剩**他人**的 5 份未提交审计报告，无我的残留。
`bin/zeokeel` 与 `bin/boot-trace/` 是 `make build` / `make e2e-boot` 的正常产物（已被 `.gitignore`）。

---

## 十、总体判定

| 维度 | 判定 | 依据 |
| --- | --- | --- |
| **产品实现是否如声称那样"逐包移植"** | ✅ **基本可信**（抽样 12 包 11 真；236 个 Loader 行 0 悬空；3 个门槛 exit 0） | §三 |
| **README 数字能否直接引用** | ❌ **不可**（11 个数字 8 个错） | §一 |
| **「能力缺口 0」能否作为能力闭包证据** | ⚠️ **弱化后可用**（"364 个已配对包的门槛面 0 缺口"可；"444 包对 DSH 缺口 0"不可） | §四 |
| **63 个无已发布产物的包是否使"已移植"不可信** | ⚠️ **部分不可信**：有实现为真，**一致性未经运行时验证** | §五 |
| **文档间是否自洽** | ❌ **不自洽**（10 条真矛盾 + 4 条合理口径差异） | §六 |

**P1（4 条）**：
1. P1-1 README「当前状态」表 8 个数字过期，无任何门槛能发现（§一）。
2. P1-2 `make e2e-boot` 默认因硬编码 `/root/.cache` 直接失败，README 未提该前置（§二）。
3. P1-3 `cordis-host-runner` 首行 `status: done` 与正文 `Status: partial` 自相矛盾，且有 13 项已登记缺口（§三 #1、§六 D-8）。
4. P1-4 capaudit「缺口 0」的面级降级规则实测吞掉 67 个能力项，且报告截断到 12 条显示（§四 漏洞 1）。

**P2（5 条）**：
1. P2-1 README:52-53「e2e-boot 差异即非零退出」与实测（4 条差异仍 exit 0）不符；REMOTE-MATRIX 275/6 与 277/4 不符。
2. P2-2 63 个包只有源码级对照源，README 未披露这一可验证性分层（§五）。
3. P2-3 README 未说明"417 已移植中有 56 个是零 Go 代码的纯浏览器 no-op 包"（§三）。
4. P2-4 `dshinv -check` 只读 PARITY.md 文本不读代码，`## 未移植（非宿主行为）` 关键词可让 done 校验通过（§七）。
5. P2-5 生成器无 `-out` 参数，跑门槛即改受控文档（§七、§九）。

**整体判定：部分失真。** 产品代码质量高于文档自述的谨慎程度；但**文档作为决策依据不可直接引用数字**，
尤其"缺口 0"必须连带口径一起引用，否则会把 80 个未实现包、67 个被降级能力项、
13 个已登记 D5 缺口、2174 个未验证的 export 面全部读成"零缺口"。