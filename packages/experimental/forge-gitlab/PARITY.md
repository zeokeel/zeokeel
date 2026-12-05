status: done

# @deepseek-ai/dsh-forge-gitlab → Go

DSH 包描述：experimental forge 注册表的 GitLab provider，在宿主上通过 GitLab CLI（`glab`）读写 MR：
URL/远端解析、GraphQL 状态与快照映射、REST 提交/比较/文件、描述与活动、viewer 列表与计数、
diff 版本 patch、讨论与 draft note 评审读写、pipeline 重试/评审请求/rebase/自动合并，以及
`glab` 命令规则（forge-session 绑定用）。

Go 包：`packages/experimental/forge-gitlab`（`package forgegitlab`），Loader 行名与 `package.json` 的
`name` 一致：`@deepseek-ai/dsh-forge-gitlab`。

## 文件映射

| DSH | Go | 说明 |
| --- | --- | --- |
| `src/urls.ts` | `urls.go` | 远端/MR/issue URL 解析、分段校验、路径编码、avatar 解析 |
| `src/api.ts` | `api.go` | `glab api` REST/GraphQL 读写与错误码映射（`FailureOf`） |
| `src/glab.ts` | `glab.go` | `glab` runner（ scrubbed env / cwd / stdin / 超时 / 输出上限 / 退出码） |
| `src/pool.ts` | `pool.go` | 有界并发（`p-limit` 语义） |
| `src/description.ts` | `description.go` | 描述与标签 GraphQL 读取、上传地址重写 |
| `src/status.ts` | `status.go` | 状态查询、快照映射、reviewer/check/rollup、关闭 issue |
| `src/provider.ts` | `provider.go` | provider 契约实现、批次、closing issues 缓存、版本 patch 缓存 |
| `src/commits.ts` | `commits.go` | 提交列表（REST 分页，最旧优先） |
| `src/index.ts` | `index.go` | 插件：注册/热替换 provider、settings 呈现、`glab` 命令注册 |
| `src/activity.ts` | `activity.go` | 活动（GraphQL notes + REST state changes） |
| `src/writes.ts` | `writes.go` | 讨论/draft note/评审发布（含回滚） |
| `src/position.ts` | `position.go` | diff note position 与 line code |
| `src/viewer.ts` | `viewer.go` | viewer 列表/计数（GraphQL currentUser） |
| `src/commands.ts` | `commands.go` | `GLAB_COMMANDS` 命令规则 |
| `src/overview.ts` | `overview.go` | pipeline 重试、评审请求、候选人、rebase、自动合并 |
| `src/review.ts` | `review.go` | 讨论/draft notes → forge 评审线程 |
| `src/diff.ts` | `diff.go` | diff 版本 patch、比较、merge base、文件文本 |
| （Go 专有） | `js.go` | JS 值语义：`JSON.parse/stringify` 字节数、`Date.parse`、`encodeURIComponent`、UTF-16 排序 |
| （Go 专有） | `jsdiff.go` | jsdiff v9 子集（`diffLines`/`structuredPatch`/`parsePatch`，BSD-3） |
| （Go 专有） | `schema.go` | 取代 zod 的字段访问器（必填/可空/可选） |
| （Go 专有） | `package.go` | `PackageName` + `internal/registry` 行注册 |
| `tests/*.spec.ts` | `*_test.go` | 行为逐条移植（fixtures/urls/position/pool/commits/diff/description/glab/api/commands/status/overview/viewer/activity/review/writes/provider/plugin） |

## 接入与配置

- 行名 `@deepseek-ai/dsh-forge-gitlab`，插件名 `forge-gitlab`，`inject = ["forge"]`。
- 配置 schema（schemastery，默认值与可空性同 DSH）：`glabCommand` `glab`、`hosts`
  （volatile，pattern `HOST`，至少 1，默认 `["gitlab.com"]`）、`timeoutMs` 30000、`maxOutputBytes` 8388608、
  `maxReviewThreads` 1000、`maxCommits` 250、`statusBatchSize` 1、`maxConcurrentRequests` 4、
  `maxCachedVersionBytes` 16777216；校验文案逐字一致（`forge-gitlab: … must be a positive safe integer` 等）。
- `hosts` 是 live 引用：`loader/volatile-update` 时用新列表重建 provider 并 `RegistrationHandle.Replace`；
  被注册表拒绝（另一 provider 已占某 host）时保留旧列表并记录告警。`settings` 呈现为 `auto: false`；
  `forgeSession` 存在时注册 `GLABCommandRules`。
- 本包**没有** Remote 方法（DSH 源码里也没有）。`src/client/**` 是浏览器半边，不移植。

## 能力接口（与 DSH 可选成员一一对应）

必需 `forge.Provider`；可选：`SnapshotBatcher`（`statusBatchSize`）、`ChecksFetcher`、`ViewerLister`、
`DescriptionReader`、`ActivityReader`、`Commenter`、`ReviewSubmitter`、`ReviewReader`、`ReviewWriter`、
`CommitsReader`（commits+compare）、`MergeBaseReader`、`ChecksRerunner`、`ReviewRequester`
（requestReviews+reviewerCandidates）、`BranchUpdater`、`AutoMerger`。

## 未移植（非宿主行为）

- `src/client/**`、`locale/*.json`、`README*.md`：浏览器半边与文案资产，前端直接用 DSH 发布产物。
- `tests/*.spec.ts` 中依赖 JS 运行时的断言形式（vitest 假时钟、`vi.fn`、`process.platform`）：改用 Go seam
  （`reviewNow` 时钟注入、脚本化 runner、`t.Skip` 平台跳过）；被断言的可观察结果不变。
- **B 类（环境限制）**：真实 `glab` 认证与真实 GitLab（含自管实例、GitLab 19.5 的 `CONFLICT`/复杂度上限等
  服务端行为）在本机/CI 拿不到证据。测试一律用脚本化 runner 与 `t.TempDir()` 里的真实 POSIX `glab` shim，
  不触网；Windows 上 shim 用 `t.Skip`（DSH 的 spec 同样 `skipIf(win32)`）。
- 本包**没有直接 HTTP 客户端**：DSH 的 REST/GraphQL 全部经 `glab api` 发出（token、host、分页、HTTP 状态
  都由 CLI 负责），所以没有 `httptest`/`http-proxy` 面；照抄才是 1:1。

## 偏差（Go 为何只能这样 + 用户可见后果）

1. **没有 zod**：`schema.go` 用显式访问器逐字段校验（必填/可空/可选与 zod 一致），错误映射（`unexpected
   GitLab response to …`）逐字保留。偏差：`z.number()` 接受小数，而 Go 侧计数/编号字段按整数解码，
   所以带小数的计数会被判为“unexpected”。用户可见后果：GitLab 从不发小数，正常数据无差别。
2. **`forge.ChangeRequestRef.Number` 是 `int`**：DSH 对非整数编号的守卫（`Number.isSafeInteger`）在 Go 里
   不可达。用户可见后果：无（调用方只能给出整数）。
3. **`Result[T]` 里的取消**：DSH 的读函数在 abort 时 reject；Go 的 `Result` 签名没有 error，取消被映射成
   `unavailable` failure。`forge` 的 `invoke` 在调用后仍会检查 abort cause 并返回它，用户看到的仍是中止原因。
4. **viewer 列表 limit 非法**：DSH 直接 throw（编程错误）；Go 的 `ListForViewer` 返回
   `unsupported` failure（`forge-gitlab: viewer list limit must be a positive integer no greater than 100`）。
   用户可见后果：同一拒绝，只是以失败结果而非异常呈现。
5. **live 配置热更的日志**：DSH 在 `loader/volatile-update` 监听器里 throw，由 loader 记
   `loader/volatile-update listener failed`；Go 监听器自己 `Logger().Warn(err.Error())`。用户可见后果：
   旧 host 列表继续服务（一致），日志行文本不同。
6. **`glab` runner**：`os/exec` + `subprocess.ScrubbedParentEnv()`，env 排序后传入；SIGTERM 后 5s SIGKILL；
   每流 `maxOutputBytes` 上限超限即杀；错误类型 `GlabUnavailableError`/`GlabTimeoutError`/
   `GlabOutputLimitError` 与文案（`glab <verb> timed out after <ms>ms`、`glab could not start: spawn glab ENOENT`、
   `glab <verb> output exceeds maxOutputBytes`）逐字一致。偏差：Windows 上 SIGTERM 无法投递时立即
   `Kill`（execa 走 taskkill）。用户可见后果：Windows 的超时/取消也能结束进程，只是不等 5s 宽限。
7. **jsdiff 是复制而非依赖**：`jsdiff.go` 是 jsdiff v9 的 `diffLines`/`structuredPatch`/`parsePatch` 子集
   （与 `packages/fs/tool-fs/jsdiff.go` 同源转写），`parsePatch` 只解析 hunk 结构（文件头/扩展头跳过），
   正是 position 与 hunk 裁剪所需。用户可见后果：patch 与 hunk 文本与 DSH 逐字节相同。
8. **`Buffer.byteLength(JSON.stringify(...))` 的字节计数**：由 `jsJSONBytes` 近似（键序不影响长度，HTML 字符
   不转义）。偏差：Go 的 `encoding/json` 会转义 U+2028/U+2029（各多 6 字节），JS 不转义，所以含这些字符的
   应答在 `maxOutputBytes` 上会多算几个字节。用户可见后果：仅在恰好贴着上限时可能提前截断。
9. **`Date.parse` 子集**：接受带偏移的 RFC 3339（含/不含小数秒）与日期。其它 JS 也接受的宽松格式
   （如 `Nov 8 2026`）被拒绝。用户可见后果：GitLab 只发 ISO 时间，正常数据无差别。
10. **缓存与并发**：`closing`/`versions`/`filling`/`viewers` 由互斥锁保护（DSH 单线程无需），LRU 用显式顺序
    切片（DSH 是 Map 插入序）。用户可见后果：无（淘汰顺序与 DSH 相同）。
11. **写请求体由 `encoding/json` 序列化**：键序与 `JSON.stringify` 可能不同，值相同。用户可见后果：无
    （GitLab 按对象读取）。
12. **时钟 seam**：draft note 的 `createdAt` 用 `reviewNow`（DSH 用 vitest 假时钟冻结）。生产用真实时间，
    用户可见后果：无。
13. **`p-limit` 用 worker 复刻**：`Pool` 用有界 worker，全部任务结束再按条目顺序返回第一个错误
    （DSH `allSettled` + `find(rejected)`）。

## 测试

`go test -tags gtk3 -count=1 ./packages/experimental/forge-gitlab/` 全绿（另有 `-race` 通过）。
覆盖：URL/position/pool/commits/diff/description 的表驱动用例；`glab` 用真实 POSIX shim（argv/stdin/env/
cwd/超时/取消/输出上限/无法启动）；`glab api` 的 REST/GraphQL/写/变更错误映射；命令规则编译与选择；
状态批次与减半、closing issues 缓存、job 分页与字节上限；viewer 列表/计数/用户名缓存；活动与系统 note
映射全表；评审线程、range 推算、outdated hunk、draft notes、权限分页与字节上限；评审写入与提交的全部分支；
provider 的 diff/文件/提交/比较缓存共享与淘汰；插件注册、配置拒绝、live host 编辑、另一 provider 冲突、
settings 呈现、forgeSession 命令注册，以及用脚本化 `glab` 真跑一轮状态轮询（默认逐条 / `statusBatchSize: 2`）。

## 范围外

- `packages/experimental/forge-session`：导出 `CompileRules`（DSH 的 spec 直接 import 源码里的
  `compileRules`，Go 无跨包访问）；并把 `quoteWords` 修正为 `shell-quote` 的转义语义（`=`/`@`/`:` 加反斜杠，
  原实现不转义，与本包 spec 逐字期望不符）。两处都是恢复 DSH 语义的最小改动。
- `apps/cli/plugins.go` 的接线由 lead 统一做（本包只提供 `Plugin`）。