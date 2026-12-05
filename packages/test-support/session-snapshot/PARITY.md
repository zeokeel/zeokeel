status: done

# PARITY — packages/test-support/session-snapshot

DSH `@deepseek-ai/dsh-session-snapshot` (v0.2.3-alpha.3)。**测试支撑**：
`kind: package-library`、无 Loader 行，Go 侧不注册、不进 `apps/cli/plugins.go`。

DSH 的这套东西里有一半是 **vitest 专属**的：入口就 import vitest，`suite.ts`（1765 行）
生成 record/replay/refresh 三种模式的 vitest 套件，`launcher.ts`/`harness.ts` 启动真实
profile 子进程并按 headless/SDK/ACP/Web 协议驱动。Go 用 `go test`，没有 vitest 套件生成，
也不该为跑测试再起一个 ZeoKeel 子进程（`m2-journey` 已经在进程内做了同等的里程碑验证）。
这一轮把**宿主/结构部分全部移植完**，其中包括原先缺的 `normalize.ts`——它现在与 DSH 逐字节
一致（见下"有序 JSON 与字节一致"）。

## 文件对照

| DSH | Go | 说明 |
| --- | --- | --- |
| `package.json` | `package.go` | `PackageName`；无注册 |
| `src/manifest.ts` | `manifest.go` | `ParseSnapshotManifest`：封闭字段集、profile/recording/platform/permission/coverage 枚举、header/workspace/input/sessionFormat 逐字段校验、`WritesCurrentSessionFixtures` |
| `src/identity.ts` | `identity.go` | `RedactSessionSnapshotIDs`：跨父子日志的关系保持式身份脱敏（typed first-seen token、canonical token 续号、最长串优先替换） |
| `src/workspace.ts` | `workspace.go` | `CaptureWorkspaceSnapshot` / `CaptureExpectedWorkspaceSnapshot` / `DiffWorkspaceSnapshots`（text/binary/symlink/empty-directory，`.empty` 标记） |
| `src/session-files.ts` | `session_files.go` | fixture 文件名生成/解析/最高代选择/header 版本断言、持久化文件名与最高代路径 |
| `src/normalize.ts` | `normalize.go` | 全部导出函数：`NormalizeSessionLog`、`NormalizeStdout`、`NormalizeSessionSnapshot`、`NormalizeSessionSnapshots`、`NormalizeSessionFormatMetadata`、`ScrubSessionSnapshot`、`ScrubSystemPrompts`、`ScrubToolSchemas`、`ScrubModelRequestBulk`、`TokenizeSessionFixtureCwd`、`ExtractSnapshotSpillPaths`；内部 `scrubString`/`scrubValue`/`canonicalizeEmbeddedPaths`/`replaceCwd`(含 `cwdSpellings`/`isCwdMatch`)/`normalizeFeedbackClocks`/`normalizeTimelineClocks`/`scrubSystemPrompt`/`scrubModelRequestContent`/`projectSessionSnapshot` 一一对应 |
| —（Go 替代） | `assert.go` | `CompareSessionLogs`：两份 Session fixture 都经 format catalog 迁移到当前格式后，把 header 的 `id`/`cwd`/`createdAt` 与每个事件的 `time` token 化，逐事件比较并给出结构化差异。`normalize.ts` 移植后这是"不起子进程也能断言"的补充形态 |
| `tests/{identity,storage-policy,suite,harness}.spec.ts` | `snapshot_test.go` | identity/workspace/fixture-name 用例全部重写；suite/harness 的进程编排用例见"按设计不做" |
| `tests/normalize.spec.ts` | `normalize_test.go` | 25 条与 DSH 逐字节比对的 golden 用例（覆盖全部导出函数 × cwdPathMode/identityMode 组合、幂等性、别名/边界、有序键、数字/转义/Unicode、spill、事件读取窗口、`sourceEventSeqs`、job token、usage_update、`{{system}}`/`{{tools}}`），加 4 条针对性用例（拒绝非法输入、cwd 别名与边界、保留 token 续号、成员位置不变） |

## 有序 JSON 与字节一致（本轮补的缺口）

DSH 的 `normalize.ts` 是 `JSON.parse → 原地改字段 → JSON.stringify`：输出字节取决于
**对象键的插入顺序**、数字格式、字符串转义，以及"改值不移动成员位置"。Go 的
`map[string]any` + `encoding/json` 会按键名排序，无法逐字节对齐。

**落点：复用 `packages/session/session-format` 的 JSON 值模型，不另造一层。** 该包早就有
`Value = any`（nil/bool/float64/string/[]Value/`*Object`）、`ParseJSON`（JSON.parse 语义：
数字一律 float64、重复键保留首次位置、数组下标键按数值升序在前）、`Stringify`/`MarshalJS`
（JSON.stringify 逐字节规则）、`FormatNumber`（最短往返表示；`>=1e21` 或 `<1e-6` 用指数且
指数去零，`-0` → `0`，非有限值 → `null`）、`writeJSString`（只转义 `"` `\` 和 `<0x20`
控制字符，其它按 UTF-8 原样输出）、`SortedKeys`/`CompareUTF16`。`normalize.go` 全部跑在它
上面；`identity.go` 本轮也改用同一模型（见"偏离"第 4 条）。

stringify 规则（与 `JSON.stringify(v)` 相同，均有 golden 断言）：

- **键序**：JavaScript 自有属性序——形如数组下标的键（`0`..`2^32-2` 的规范十进制）按数值
  升序排在前面，其余按插入序；赋值已有键**不改位置**（`createdAt=0` 仍在原处）。
- **数字**：见上 `FormatNumber`；`-0` 写 `0`。
- **转义**：`"` `\` `\b\f\n\r\t` 与 `\u00XX` 控制字符；`/`、`U+2028/2029`、
  非 ASCII（含 CJK/emoji）不转义，原样输出。
- **跳过**：`undefined` 成员/元素不出现在输出里（数组位补 `null`）。

## 与 DSH 的逐字节比对（golden）

`tools/dshgolden/session-snapshot-normalize.mjs` 渲染 25 个用例到
`testdata/dsh/session-snapshot-normalize.golden.json`，`normalize_test.go` 逐字节比对。
输入 fixture：`testdata/dsh/session-snapshot-normalize-fixture.jsonl`（26 行综合会话日志：
packed 行、assistant 流、hook 时长、feedback/timeline/goal/subagent 时钟、job id（UUID 与
短 id）、`sourceEventSeqs` 区间、usage_update、`<path>`/Additional instructions 反斜杠、
本地与快照 spill、事件读取窗口、有序/下标键、`-0`/`1e21`/`1.5e-7` 数字、CJK+emoji、控制
字符）、`-child.jsonl`、`-stdout.ndjson`、`-alias.jsonl`，以及两份 schema 合法的 v4
快照（取自 `packages/session/session-format-catalog/testdata/golden/`）供
`NormalizeSessionSnapshots`（要过 `prepareSessionSnapshotFixtureForComparison` 的行校验）。

生成源的选择顺序（脚本里写明）：① 已发布的
`frontend/node_modules/@deepseek-ai/dsh-session-snapshot/lib/normalize.js`；② 该包**不在**
发布集合里，因此退回只读检出 `$DSH_SRC`：把 `normalize.ts`/`identity.ts`/`session-files.ts`
与 `@deepseek-ai/dsh-llm-replay` 复制进临时目录，其**其它 import 全部解析到
`frontend/node_modules` 里已发布的包**，再用 Node 的 TypeScript transform 作为库导入。
检出里的东西从不安装、不作为脚本执行。`--check` 模式重渲染后与提交的 golden 比对。

## 按设计不做（非宿主行为）

- **`src/suite.ts`（1765 行）的 record/replay/refresh 套件生成器**：它产出 vitest 用例并写回
  `snapshot.yml`/期望产物；Go 侧用 `go test` + 显式写入，没有等价套件 DSL。场景清单/覆盖率
  统计（`session-format-corpus-inventory`）属 DSH 仓库的语料治理，不是宿主行为。
- **`src/harness.ts` / `src/launcher.ts` 的进程级控制器**：以真实 bin + profile 子进程驱动
  headless/SDK/ACP/Web 并采集 stdout/会话；Go 的等价证据在
  `packages/test-support/loader-smoke`（Loader 组合冒烟）与
  `packages/test-support/m2-journey`（进程内真实宿主旅程）里，不需要再起子进程。
- vitest 套件与快照写回机制、`src/index.ts` 的 vitest 入口导出；`launcher.ts` 的 ACP 客户端
  驱动（ACP 屏幕属阶段 4，且那是客户端协议层）；TypeScript 类型级辅助（`assertNever` 之类）。

## 偏离

1. **manifest 解析用 `gopkg.in/yaml.v3`**（PORTING §3 允许的库），不是 `js-yaml`；
   DSH 用 `JSON_SCHEMA` 禁掉 YAML 标签，Go 侧靠"逐字段封闭校验 + 只接受 string/
   bool/number/array/mapping"达到同样效果。数字统一按 `int/float64` 判非负整数。
2. **`writesCurrentSessionFixtures` 是自由函数 + 方法两份**（Go 的包级函数便于
   `manifest` 值语义）。语义与 DSH 相同。
3. **`CompareSessionLogs` 是 Go 新增的**（DSH 没有对应导出）：它替代
   "normalize + 期望文件 diff" 的工作方式，差异以 `SessionDifference` 结构返回而不是
   写文件，更适合 `go test` 里断言。token 集合是 DSH 的子集。
4. **`identity.go` 本轮改为跑在有序 JSON 上**（原先用 `map[string]any` + `encoding/json`：
   输出键序被排序、claim 遍历顺序被 `sort.Strings` 改动，两者都会让 token 编号与字节偏离
   DSH）。现在 `collect` 按 JavaScript 自有属性序遍历、串行化走 `sf.Stringify`。
5. **正则的 Go 形态**：RE2 没有前瞻，DSH 的
   `EVENT_READ_TARGET_REGION_RE`/`EMBEDDED_EVENT_TIME_RE`/`LOCAL_SPILL_PATH_RE`/
   `SNAPSHOT_SPILL_PATH_RE`/`absoluteCwd` 的前瞻改写成"捕获终结符再回填"，语义等价（golden
   的 spill/事件读取窗口用例覆盖）；`\s` 在 Go 里是 ASCII，故显式展开成 JavaScript 的
   WhiteSpace+LineTerminator 字符类。索引按 UTF-8 字节（DSH 按 UTF-16 码元）：边界判定与
   切片都落在 ASCII 分隔符上，实测 golden 一致。
6. **错误形态**：DSH 抛异常（`JSON.parse` 失败、非对象行、首行不是 header、cwd 无 basename），
   Go 返回 error；`identity.go` 对解析失败的行跳过（DSH 会抛），调用方 `NormalizeSessionSnapshots`
   在更早的 `prepareSessionSnapshotFixtureForComparison` 处就会报错。
7. **`NormalizeStdout` 目前没有消费者**（Go 用进程内旅程，不采集 JSON-RPC stdout），但照
   DSH 移植并进了 golden，避免以后要用时再造。

## 别的包怎么用（最小示例）

```go
// 1) 解析场景清单
manifest, err := sessionsnapshot.ParseSnapshotManifest(text, "snapshots/session/x/snapshot.yml")

// 2) 选最高代的 fixture
names, err := sessionsnapshot.SessionFixtureNames(directoryEntries)   // session.v4.jsonl, session.1.v3.jsonl…

// 3) 归一化到可提交的期望产物（与 DSH 逐字节一致）
normalized, err := sessionsnapshot.NormalizeSessionSnapshot(rawLog,
    sessionsnapshot.NormalizeContext{Cwd: generatedCwd, CwdAliases: []string{shortCwd}},
    sessionsnapshot.NormalizeOptions{})

// 4) 结构断言：这次跑的会话与录制的一致（id/cwd/时间已 token 化）
differences, err := sessionsnapshot.CompareSessionLogs(recorded, produced,
    sessionsnapshot.CompareOptions{SessionID: liveID, Cwd: workdir})
if len(differences) > 0 { t.Fatalf("%+v", differences) }

// 5) 工作区断言
expected, _ := sessionsnapshot.CaptureExpectedWorkspaceSnapshot("snapshot.workspace.expected")
actual, _ := sessionsnapshot.CaptureWorkspaceSnapshot(workdir, sessionsnapshot.CaptureWorkspaceOptions{})
diffs := sessionsnapshot.DiffWorkspaceSnapshots(expected, actual)
```

## 测试

```
go test -tags purego -count=1 -p 1 ./packages/test-support/session-snapshot/   → ok（60 例）
CGO_ENABLED=1 go test -tags purego -race -count=1 ./packages/test-support/session-snapshot/ → ok
go vet -tags purego ./packages/test-support/session-snapshot/                   → ok
node --experimental-transform-types tools/dshgolden/session-snapshot-normalize.mjs --check → ok
```

golden 用例数 25，含 `normalizeSessionLog` 的默认/native/preserve/无 sessionIds/别名边界/
二次归一化、`normalizeSessionSnapshot` 默认/native/二次、两个 schema 合法 v4 快照、
`normalizeSessionSnapshots` 默认与 nativeWriter、`normalizeStdout` 两种模式、
`NormalizeSessionFormatMetadata` 两种、`TokenizeSessionFixtureCwd` 两种、三个 `Scrub*`、空输入、
`ExtractSnapshotSpillPaths`。