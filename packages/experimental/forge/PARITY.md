status: done

# @deepseek-ai/dsh-experimental-forge → Go

DSH 包描述：provider 中立的"变更请求注册表"——统一 PR/MR 身份（`forge:host/owner/name#number`）、
provider 注册表（一个 forge family 一个 provider，host 不重叠）、共享状态轮询（snapshot/brief 两层、lane
串行、按 host 分批、退避与过期策略）、评审/查看读取与写回的转发、viewer 列表与活动/描述读取。

Go 包：`packages/experimental/forge`（`package forge`），Loader 行名与 `package.json` 的 `name` 一致。

## 文件映射

| DSH | Go | 说明 |
| --- | --- | --- |
| `src/types.ts` | `types.go` | 全部类型 + provider 契约（必需接口 + 可选能力接口） |
| `src/keys.ts` | `keys.go` | `changeRequestKey` → `ChangeRequestKeyOf` |
| `src/schedule.ts` | `schedule.go` | `nextPollDelay` / `backoffDelay` → `NextPollDelay` / `BackoffDelay` |
| `src/index.ts` | `index.go` | `ForgeService`（`ctx.forge`）、注册/替换/撤销、轮询引擎、全部转发方法 |
| （Go 专有） | `clock.go` | 时钟/定时器 seam（DSH 靠 vitest 假时钟） |
| （Go 专有） | `package.go` | `PackageName` + `internal/registry` 行注册 |
| `tests/*.spec.ts` | `*_test.go` | 行为逐条移植（见下） |

## 服务面

- 服务键：`forge`（`cordis.NewServiceKey[*ForgeService]("forge")`），与 DSH `ctx.forge` 同名。
- 配置 schema：`activeIntervalMs` 15000 / `idleIntervalMs` 60000 / `maxBackoffMs` 600000 /
  `fetchTimeoutMs` 30000（毫秒），校验文案逐字：
  `forge: <key> must be a positive integer no greater than 2147483647`、
  `forge: maxBackoffMs must be greater than or equal to activeIntervalMs`。
- 事件：`forge/providers-changed`（参数 forge 名）、`forge/review-changed`（参数 ref、change）。
- Go API：`Describe`、`RepositoryFromRemote`、`ChangeRequestFromURL`、`ChangeRequestURL`、`FindByHead`、
  `Readiness`、`MarkReady`、`Merge`、`RerunChecks`、`RequestReviews`、`ReviewerCandidates`、`UpdateBranch`、
  `SetAutoMerge`、`FetchChecks`、`Diff`、`ReadReview`、`WriteReview`、`ViewedFiles`、`SetViewed`、`Commits`、
  `Compare`、`MergeBase`、`ViewerSources`、`ListForViewer`、`CountForViewer`、`ReadDescription`、`ReadActivity`、
  `AddComment`、`SubmitReview`、`FileText`、`FileURL`、`Watch`、`WatchBrief`、`Refresh`、`ExpectChange`、
  `Latest`、`Register`（返回 `RegistrationHandle{Unregister, Replace}`）。
- 本包**没有** Remote 方法（DSH 源码里也没有 `@Remote`）；前端 `client-ui-forge` 是浏览器半边，不移植。

## provider 契约（给 forge-github / forge-gitlab）

必需（实现 `forge.Provider`）：`Forge()`、`Hosts()`、`Label()`、`ChangeRequestNoun()`、
`MapRemote(url) (ForgeRepository, bool)`（DSH `repositoryFromRemote`）、
`ChangeRequestFromURL(url) (ChangeRequestRef, bool)`、`ChangeRequestURL(ref) string`、
`Fetch(ctx, refs) (map[ChangeRequestKey]Result[ChangeRequestSnapshot], error)`、
`FindByHead(ctx, repo, branch) ([]ChangeRequestRef, error)`、`Readiness(ctx, host) (ForgeReadiness, error)`、
`MarkReady`、`Merge`、`Diff(ctx, ref, headSha, base *string) Result[string]`、
`FileText(...) Result[string]`、`FileURL(ref, commit, path) string`。

可选能力（实现对应接口即"声明并实现"，与 DSH 的 optional property 同义；成对的能力合并成一个接口，
所以不会出现"只实现一半"）：
`BriefFetcher`（`fetchBriefs`）、`ChecksFetcher`（`fetchChecks`）、`SnapshotBatcher`/`BriefBatcher`
（`snapshotBatchSize`/`briefBatchSize`）、`ViewerLister`（`viewer`+`listForViewer`+`countForViewer`）、
`DescriptionReader`、`ActivityReader`、`Commenter`、`ReviewSubmitter`、`ReviewReader`、`ReviewWriter`、
`CommitsReader`（`commits`+`compare`）、`MergeBaseReader`、`ViewedFilesService`（`viewedFiles`+`setViewed`）、
`ChecksRerunner`、`ReviewRequester`（`requestReviews`+`reviewerCandidates`）、`BranchUpdater`、`AutoMerger`。

约定：provider 方法收到 `context.Context`，中止时必须停止工作并返回 `context.Cause(ctx)`；host 侧失败用
`Result.Failure`（`ForgeFailure{Code, Message}`）返回，返回 `error` 表示 provider 自身故障（注册表转成
`unavailable`）。一个 family 只能注册一个 provider，`RegistrationHandle.Replace` 是配置热更替的唯一入口。

## 未移植

（无）

## 未移植（非宿主行为）

- `src/client/**` 与 locale/README：浏览器半边与文案资产，前端直接用 DSH 发布产物。
- `tests/*.spec.ts` 中依赖 JS 运行时的断言形式（vitest 假时钟、`vi.spyOn` 内部方法、`Map.groupBy` 迭代序）
  改用 Go 的显式 seam：时钟注入 + 脚本化 provider + 记录式断言；被断言的可观察结果不变。

## 偏差

1. **时钟是显式 seam**（`Clock`/`SystemClock`，测试用 `manualClock`）：DSH 用 vitest 假时钟冻结真实时间；
   Go 没有等价机制。`fetchTimeoutMs` 与发现超时的定时器也走该 seam（原因文本仍是
   `FORGE_FETCH_TIMEOUT after <ms>ms`，由 `util/timeout.TimeoutReason` 生成）。用户可见后果：无（生产用
   `SystemClock`，行为与 DSH 相同）。
2. **可选 provider 方法用"能力接口"表达**：DSH 是 optional property，Go 用独立接口（成对能力合并）。用户可见
   后果：无；"声明了 viewer 但没实现读取"的 provider 在 Go 里根本不会满足 `ViewerLister`，注册表回
   `This provider does not read viewer lists`，与 DSH 一致。
3. **`ForgeViewerCapability.filters` 是切片而不是 Set**：Go 无内置 Set，保留声明顺序。用户可见后果：
   `viewerSources()` 的顺序稳定（DSH 是 Set 迭代序），成员判定语义相同。
4. **监听器失败的日志**：kernel 的事件总线自己捕获 listener panic 并记 slog，`forge: … listener failed: …`
   只在派发本身失败时出现（DSH 捕获取到 listener 的异常）。用户可见后果：错误文本不同、写入结果不变。
5. **服务停止过程中不再通知 watcher**：Go 里 `settleLocked` 在 `ctx.Fiber().State() != Active` 时不再投递
   （与 DSH"停服务时不通知"的可观察结果一致；Go 的 fiber 卸载顺序不保证先停服务）。
6. **轮询定时器只有一个**（与 DSH 相同），但 lane 的"同一 forge 同时只有一个 snapshot/brief fetch"由
   `fetching` 集合实现；`pending` 任务用 `tasks`（可关闭的 WaitGroup）等待，服务卸载会阻塞到在飞调用结束
   ——与 DSH `await Promise.allSettled(pending)` 一致。
7. **Go 的 map 迭代无序**：注册表与 watches 各自维护插入顺序切片（`order`/`keys`），保证 provider 遍历、
   lane 分批、监听器投递顺序与 DSH 的 Map/Set 插入序一致。用户可见后果：无。

## 测试

`go test -tags gtk3 -count=1 ./packages/experimental/forge/` 全绿（registry/viewer/review-changed/
watch/brief/cadence/parts 行为，含真实 goroutine 与手动时钟）。

## 范围外

无。`apps/cli/plugins.go` 的接线由 lead 统一做（本包只提供 `Plugin`）。