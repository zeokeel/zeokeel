# PARITY 诚实性审计（2026-12-03）

范围：440 个 PARITY.md 里的 **280 个 `status: done`** 包。目标不是"未移植项清空"（`tools/dshinv -check`
已管），而是更深一层：**PARITY 声称"已测"的行为，测试里是否真的存在并断言了它**。

## 1. 方法

1. **全量机械核对（280 个 done 包）**
   - PARITY 里点名的每个 `*_test.go` 是否存在（本包相对路径与仓库相对路径都试，覆盖跨包引用）；
   - PARITY 里点名的每个 `TestXxx` 是否为仓库里真实的测试函数（含近似名匹配，区分"DSH 侧测试名"引用）；
   - 声称的用例数（"all N cases/全部 N 个用例"）与目标文件的测试函数/子测试计数是否相符；
   - 声称的 `testdata/`、`tools/dshgolden/` 引用是否存在；
   - `t.Skip` 是否被 PARITY 如实披露（环境类跳过 vs 未移植类跳过）；
   - done 包的 `## 未移植` 是否真的清空（含**表格行与散文**这两种检查器看不到的写法）。
2. **抽查 30 个包**（随机 20 + 重点 10），逐条把 PARITY 的"已移植/测试"表拿到代码里找对应测试，
   再读断言确认它断言了声称的行为（不是只在同名文件里"有个测试"）。
   - 随机 20（`random.seed(20261203)`，从 280 个 done 且有本地测试的包中抽）：
     `client/ui-settings`、`bundle/acp-app`、`connector/dingtalk`、`fs/tool-fs`、
     `deliverables/workspace-changes`、`client/ui-account-notifications`、`session/session-title`、
     `host/product-telemetry-otel`、`client/ui-sidebar-documentpreview`、`third_party/fetch-file`、
     `client/ui-connector-account`、`ssh/sandbox-ssh`、`session/session-telemetry`、
     `llm/token-meter`、`mcp/mcp-account`、`test-support/llm-mock-server`、`util/code-language`、
     `terminal/terminal`、`compaction/compaction-basic`、`util/deque`。
   - 重点 10（有具体风险信号）：`session/session-format`、`session/session-format-v0-to-v1`、
     `subagent/tool-subagent-control`、`session/session-checkpoint-policy`、
     `subagent/subagent-fork-in-process`、`subagent/subagent-spawn-in-process`、`shell/tool-bash`、
     `document/tool-document`、`ptc-runtime/ptc-runtime-node`、`web/web`；
     另加 `sdk/protocol`、`sdk/server`（用例数与命名可疑）。

## 2. 结论

- **测试存在性：干净。** 280 个 done 包里没有一个"编造的测试文件名"。点名的 `TestXxx` 中只有
  2 处对不上（见 3.2/3.3），另有 3 处是**引用 DSH 自己的测试名**（`TestCompactionEngine`、
  `TestPersistence`、`transport.spec.ts`/`SessionFormat` 等），不是谎报。
- **断言实在：抽查的 30 个包没有发现空断言/占位测试。** 断言风格（`sameView`/`wantErr`/
  `expectEqual`/`waitFor`/golden 对比）都会因为不匹配而失败。机械扫出的"疑似零断言"函数经人工
  复核**抽到的那部分**都是走 helper 的（例如 `TestReadPresentResultNarrowing` 的 `sameView`、
  `TestKeepsAnInterruptedTurnsRecord` 的 `expectEqual`、`TestRejectsNonPositiveLimits` 的
  `wantErr`、`TestExportsPartialBatchOnInterval` 的 `waitFor`）——此项只做了抽样，未全量复核。
- **两处过度声明**（用例数、跨包测试名）+ 一处指向不存在测试名，已改正（§4）。
- **一类结构性问题**：done 包里"未移植"的写法有 3 种是检查器看不见的（表格 / 散文 / 首行缺
  `status:`），逐条列在 `PORTING.md` §7.2 与 `CONVENTIONS.md` §5.1。

## 3. 发现（逐条）

### 3.1 `fs/tool-fs`：`## Not ported` 用表格列了 6 条未移植用例（检查器看不到表行）

其中 5 条是"不可表达 / 覆盖在别处 / 环境所限（D13）"，1 条是**真实的测试缺口**：
`tests/integration.spec.ts` 的 "current working directory" 权限根跟随演示（working-directory 移动 +
sandbox 权限根跟随的整链）。**处理**：把该节改写为 `## 未移植用例（非宿主行为 / 环境与测试机制，
逐条）`，每行标类别；cwd 那条标为"测试缺口（不是行为缺口）"并说明 `TestIntegrationPerSessionCwd`
已覆盖单点。状态保持 `done`（宿主行为无缺口），未编造测试。

### 3.2 `sdk/protocol`：声称 `transport_test.go` "all 20 cases"

DSH `tests/transport.spec.ts` 实为 **19** 个 `it`，Go 也是 19 个测试函数。**处理**：改为 19 并写明
对应关系。

### 3.3 `sdk/server`：引用了不存在的 `TestEndToEndCreatePromptEventsWaitAndShutdown`

真实测试是 `TestEndToEndCreatePromptEventsWaitShutdown`。**处理**：改正名称。

### 3.4 `session/session-format-v0-to-v1`：引用了仓库里不存在的测试名

`TestRecoverableScanWrapsNonFormatErrors` 不存在；该替代机制的真实覆盖在
`TestReleasedV0V1PhysicalCodecs` 的子用例 "streams the same row-atomic recoverable prefix"
（断言 `released Session row 0` 包装错误）。**处理**：改为指向真实位置。

### 3.5 `session/message-quotes`：`## Not ported` 是散文（无 bullet），且内容是浏览器代码

**处理**：标题改为 `## Not ported (not host behavior)`（"浏览器代码不移植"是 CONVENTIONS §3 的规定，
不是缺口）。内容未改。

### 3.6 `session/session-format`：`roundtrip_test.go` 实际在 `v4events/` 子包

声称的覆盖（除 `schedule/change`、`subagent/model-selection-policy`、`working-directory/change`
外每个 v4 事件类型都被 golden 覆盖）**属实**——测试末尾对 `SchemaEventTypes` 做了覆盖断言。
**处理**：补上路径 `v4events/roundtrip_test.go`。

### 3.7 15 个包的 PARITY.md 首行缺 `status:`（报告显示"进行中"且跳过 done 校验）

`apps/cli`、`api/gateway`、`api/remotes`、`boot/app-boot`、`client/connection`、`client/modules`、
`credentials/credentials`、`credentials/credentials-local`、`host/authentication-token`、
`host/frontend-static`、`host/webserver`、`util/home-paths`、`third_party/{group,include,loader}`。
其中 `webserver`、`credentials*`、`home-paths` 看起来已完成，`gateway`、`app-boot`、`cli`、
`api/remotes` 还在进行中。**处理**：不改状态（改错会把没做完的包标成 done），把这一漏洞写进
`CONVENTIONS.md` §5.1 与 `PORTING.md` §7.2，作为收紧校验器前的待办。

**同日后续**：15 个包已逐个复核并补上 `status:`（9 `done` / 6 `partial`；`api/remotes` 复核为
done，`third_party/{include,loader}` 复核为 partial），校验器改成"缺 `status:` 即失败"，见 §6。

### 3.8 3 个包用行内 `Deviations:`（无 `##` 标题）

`ptc-runtime`、`ptc-runtime-node`、`skill-filesystem`；偏差统计若只扫标题会整段漏掉（本次汇总已
计入）。**处理**：写进 `CONVENTIONS.md` §5.1 提案，并在 `PORTING.md` §7.1 声明口径。

**同日后续**：三段已改成 `## 偏差` 小节；偏差统计改为同时认小节与行内标记，见 §6。

## 4. 改动清单（仅文档）

| 文件 | 改动 |
| --- | --- |
| `docs/PORTING.md` | §7 改为"产品决策与已接受的偏差"：保留原 7 条产品决策，新增 7.1（25 类/1534 条机制总表 + 277 包逐包索引）、7.2（判定漏洞） |
| `docs/CONVENTIONS.md` | 新增 §5.1"已知判定漏洞与改进提案"（4 条，明确标注尚未启用、现有门槛不变） |
| `docs/PARITY-AUDIT-2026-12-03.md` | 本文件 |
| `packages/fs/tool-fs/PARITY.md` | `## Not ported` 表格 → `## 未移植用例（…，逐条）` + 类别列（含 1 条真实测试缺口） |
| `packages/sdk/protocol/PARITY.md` | "all 20 cases" → 19（DSH 与 Go 都是 19） |
| `packages/sdk/server/PARITY.md` | 测试名 `…WaitAndShutdown` → `…WaitShutdown` |
| `packages/session/session-format-v0-to-v1/PARITY.md` | 不存在的测试名 → 真实测试与子用例名 |
| `packages/session/session-format/PARITY.md` | 补 `v4events/` 路径 |
| `packages/session/message-quotes/PARITY.md` | 标题改为 `Not ported (not host behavior)` |
| 15 个缺 `status:` 的 `PARITY.md` | 补首行 `status:` + 把 "Not ported" 散文整理成 `## 未移植` / `## 未移植（非宿主行为）`（见 §6） |
| `packages/{ptc-runtime/ptc-runtime,ptc-runtime/ptc-runtime-node,skill/skill-filesystem}/PARITY.md` | 行内 `Deviations:` → `## 偏差` 小节 |
| `tools/dshinv/main.go` | 缺 `status:` 直接报错（`缺 status`）；偏差统计认小节 + 行内标记 |
| `docs/CONVENTIONS.md`、`docs/PORTING.md` | §5.1 / §7.2 改为已启用口径 |
| `docs/PARITY.md` | 重新生成（状态分布变化） |

**未做**：没有为了"补上"而新增测试（除 3.1 那一条明确记为覆盖缺口）。测试补齐必须是真断言、
且要跑真实依赖；凭空补一个空壳测试比承认缺口更坏。

## 5. 剩余风险

1. 抽查只覆盖 30/280 个 done 包（约 11%）；按"测试存在性"做了全量机械核对，但"断言是否断言了
   声称的行为"只在这 30 个包里人工读过，其余 250 个包仍有残余风险。
2. 环境类 `t.Skip`（bwrap/ripgrep/pwsh/Node/LibreOffice/权限）在本机可能被跳过而不自知；
   本次只核对了"是否披露"，没有在装齐依赖的环境里复跑。
3. `wire-audit`（297 个方法）与首屏轨迹比对未在本次审计范围内复跑。
4. 15 个缺 `status:` 的包已补状态行并纳入 done 校验（§6）；6 个 `partial` 包补完未移植项后要
   人工改回 `done`。`## 未移植` 的表格行与散文两种写法仍能绕过条目统计（§5.1 提案 1/2）。

## 6. 后续处理（2026-12-03 同日完成）

判定口径收紧（`tools/dshinv`）：`status:` 首行缺失或非法 → `-check` 直接失败（`goStatus` 报
"缺 status"，不再静默当"进行中"并跳过 done 校验）；偏差统计同时识别 `## 偏差`/`## Deviations`
小节与行内 `Deviations:` 标记。

15 个缺 `status:` 包的逐个判定（依据：Go 代码与测试、PARITY 正文的已移植/未移植项；15 个包的
`go test` 全绿，所以状态只看"宿主侧还有没有未移植行为"）：

| 包 | 结论 | 理由（一句话） |
| --- | --- | --- |
| `apps/cli` | partial | 只实现 `profile`（`zeokeel web`）；`plugin`/`dump-config`/`dump-config-schema`、`.env` 分层、HTTP 代理、fail-loud、`--profile` 未移植 |
| `api/gateway` | partial | `appReady` 就绪前的 mux 注册门控未移植（DSH 门控期间不允许流进入）；其余 src 文件 1:1，测试全绿 |
| `api/remotes` | done | 未移植仅浏览器半边、`built-lib.e2e.ts`、构建脚本；carrier/waterfall 是记录在案的 Go 等价偏离 |
| `boot/app-boot` | partial | npm/pnpm profile 解析与插件安装、兼容性预检、`config-schema` 导出未移植（表格自述 partial） |
| `client/connection` | partial | 载入期 `assertImageBodyCapacity`（`maxRequestBodyBytes` 容得下 attachments 聚合图片上限）未移植；`attachments` 已移植，旧理由不再成立 |
| `client/modules` | done | 未移植仅 `src/client/**`、浏览器 spec、locale/README |
| `credentials/credentials` | done | 无未移植项；同步 provider、`OrderedObject` 等是 Go 等价偏离 |
| `credentials/credentials-local` | done | 无未移植项；YAML 文本外科技与轮询 watcher 是等价实现 |
| `host/authentication-token` | done | 未移植仅 `loader.host.spec.ts`（DSH 的 TS loader）、locale/README |
| `host/frontend-static` | done | 未移植仅 locale/README/`tsconfig.json` |
| `host/webserver` | done | 未移植仅 locale/README/`tsconfig.json` |
| `util/home-paths` | done | 无未移植项；`$ZEOKEEL_HOME` 等属 D15 产品决策 |
| `third_party/group` | done | 组语义在 `third_party/loader`，本包只有别名与注册 |
| `third_party/include` | partial | journal 与写回（运行时树变更持久化回 `cordis.yml`）未移植，Include 只读；源码位置/稳定 id 也未移植 |
| `third_party/loader` | partial | volatile 配置比较与 `loader/volatile-update` 事件、跨组移动、`EntryTree.commit` 报告、源码位置未移植 |

顺带改正的过时描述：`api/gateway` 偏差 2（`remote-access` 已移植）、`client/connection` 偏差 11
（`attachments` 已移植、校验仍缺，已升级为 `## 未移植` 项）、`host/frontend-static` 偏差 3
（`client/connection` 已移植）、`api/remotes` 偏差 1（`dsh-scope` 已移植为 `packages/core/scope`）。

校验结果：`go run ./tools/dshinv -check` 通过（444 包；偏差 1482 条，行内写法 0 条）；
状态分布从"进行中 15"变为 `不做 96 · 已移植 292 · 部分 56`；`gofmt` 干净。
