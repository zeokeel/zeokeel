status: done

# PARITY — packages/experimental/client-ui-forge

DSH: `packages/experimental/client-ui-forge`（`@deepseek-ai/dsh-experimental-client-ui-forge`
v0.2.3-alpha.3），由可选 bundle `@deepseek-ai/dsh-experimental-forge-bundle` 插入（行 id `forge-panel`）。
本包是 `forgePanel` 的宿主半边：Session 的 checkout 识别、代码宿主与登录状态、change request
绑定/轮询/评审、本地变更（diff、文件文本、stage/unstage/restore/reindex）、lens 分类、评审列表轮询，
以及“首条消息前请求 worktree”的记录、投影与创建。

| DSH file | Go file |
| --- | --- |
| `src/index.ts`（`ForgePanelController`、63 个 `@Remote`、Loader 行、Config） | `index.go`（Controller、Config、Plugin、事件接线）+ `remotes.go`（Remote 注册与读/写辅助）+ `state_sources.go`（`changeRequestStates` 的会话语料/存储来源） |
| `src/types.go` | `types.go` |
| `src/worktree.ts` | `worktree.go` |
| `src/panel.ts` | `panel.go` |
| `src/local-diff.ts` | `local_diff.go` |
| `src/local-write.ts` | `local_write.go` |
| `src/git.ts` | `git.go` |
| `src/parse.ts` | `parse.go` |
| `src/states.ts` | `states.go` |
| `src/lenses.ts` | `lenses.go` |
| `src/viewer-lists.ts` | `viewer_lists.go` |
| `src/review-cache.ts` | `review_cache.go` |
| `src/patch-cache.ts` | `patch_cache.go` |
| `src/layers.ts` | `layers.go` |
| `src/diff.ts` | `diff.go` |
| `src/wildmatch.ts` | `wildmatch.go` |
| `src/branch-name.ts` | `branch_name.go` |
| `src/commit-range.ts` | `commit_range.go` |
| `src/lens-version.ts` | `lens_version.go` |
| `src/restore.ts` | `restore.go` |
| — | `package.go`（`PackageName` + `registry.Register`） |
| `tests/*.host.spec.ts` | `branch_name_test.go`、`wildmatch_test.go`、`diff_test.go`、`parse_test.go`、`layers_test.go`、`cache_test.go`、`states_test.go`、`local_git_test.go`（真实 git 临时仓库）、`e2e_test.go`（`internal/gatewaytest` 真 HTTP） |
| — | `harness_test.go`（真实服务组合：session、sessionProjections、fs-local、subprocess-local、sandbox-local、sandboxPolicy、workingDirectory） |

## Remote 面

服务键 `forgePanel`，命名空间 `forgePanel`，63 个方法与已发布 `lib/typert.remote-client.js`
逐名一致（`follow`、`changeRequestStates`、`reviewLists`、`reviewCount`、`reviewRefresh`、
`hostReadiness`、`reviewPoll`、`reviewChangeRequest`、`reviewDescription`、`reviewActivity`、
`reviewComment`、`reviewChecks`、`reviewThreads`、`reviewThreadWrite`、`reviewSubmit`、`reviewDiff`、
`reviewCommits`、`reviewText`、`reviewViewed`、`reviewSetViewed`、`reviewMarkReady`、`reviewMerge`、
`reviewSetAutoMerge`、`reviewRerunChecks`、`reviewRequestReviews`、`reviewReviewerCandidates`、
`reviewUpdateBranch`、`reviewStage`、`worktreeCleanup`、`worktreeBases`、`diffBases`、`track`、`dismiss`、
`refresh`、`revisit`、`localDiff`、`localCommits`、`localText`、`localWrite`、`changeRequestChecks`、
`changeRequestCommits`、`changeRequestDiff`、`changeRequestText`、`extensions`、`changesLens`、
`changeRequestViewed`、`setFileViewed`、`changeRequestReview`、`submitReview`、`changeRequestReviewWrite`、
`markReady`、`merge`、`setAutoMerge`、`rerunChecks`、`requestReviews`、`reviewerCandidates`、
`updateBranch`、`requestWorktree`、`cancelWorktree`、`stopCreation`、`retryWorktree`、`restoreWorktree`、
`continueInProject`）。参数名/线名（`sessionId` lookup、`url`、`headSha`、`fresh`、`commits`、`scope`、
`write`、`request`、`reviewers`、`from`、`name`、`fetch`、`revision`）与描述符一致；流方法带尾部取消。

宿主内还有 DSH 的 `registerLens(lens)`（非 Remote，供扩展按 fiber 注册 lens；`extensions` 流对外发布）。

## 未移植

无。

## 未移植（非宿主行为）

- `src/client/**`（面板组件、样式、React 状态、`*.tsx`、浏览器端 fixture）——浏览器半边原样来自 npm 发布产物。
- `tests/*.client.spec.ts(x)`（jsdom/React 用例）——测的是不移植的浏览器半边。
- `locale/`、`README*`、`tsconfig*.json`、`tsdown.config.ts`——发布元数据与构建配置。
- TypeScript 类型层断言（`@Remote` 装饰器元数据由 typert 描述符固定；Go 类型在编译期确定）。

## 偏差

- **jsdiff `parsePatch` 重写**：Go 版按 jsdiff 9.0.0 的字段与规则解析（`diff --git` 头、C 风格引号、
  rename/copy/mode/Binary 行、hunk 计数校验、`0,0` 端点偏移）。非法 hunk 的错误文案保持 jsdiff 原文，
  但 Go 的 `error` 在第一个问题处返回；线上/盘面形状不变。
- **wildmatch 用直接匹配器而非正则**：DSH 把 `.gitattributes` 模式翻译成带 `(?!/)` 的 JS 正则；Go 的 RE2
  没有前向断言，因此同一套规则（`*`、`?`、`**`/`**/`、`[...]`+POSIX 类、`\`）驱动一个回溯匹配器。
  匹配按 Unicode 码点而不是 UTF-16 码元，非 ASCII 的 `?`/范围与 Git（按字节）的差异与 DSH 自身同类。
- **配置 glob 的 picomatch 子集**：`*`、`**`、`?`、`[...]`、`{a,b}` 与 `dot:true` 语义已实现；
  picomatch 的 extglob（`+(a|b)`、`!(x)`）与 `#` 注释未实现。默认配置为空，内置 glob 全部覆盖。
- **并行读改为顺序/协程**：`inspectCheckout` 的七个读、`patchAt` 的 patch 与 `.gitattributes` 读在 DSH 中
  并行且有“先失败者胜”的取消语义；Go 版顺序执行（patch 与 attributes 用协程加通道），结果相同，
  多读同时失败时报错顺序可能与 DSH 不同。
- **`isDeepStrictEqual` → JSON 比较**：面板发布与列表项比较按 `encoding/json` 编码比较，字段集合相同时等价；
  `null` 与缺省字段的区分由指针字段保持。
- **Session 投影 view 无 `viewSchema`**：Go 的 wire 值是 `ForgeSessionWorktree` 指针，字段在编译期固定，
  不需要运行期 zod 校验。
- **面板 inspection 串行**：DSH 用 promise 链保证一次一个 inspection 并合并尾随请求；Go 用
  “rerun 标记 + 独立 goroutine”，正常情况下等价，但高并发下可能同时跑两次 inspection（只影响负载，
  不影响状态：目录变化后的结果按目录守卫丢弃）。
- **`changeRequestStates` 的存储来源**：会话语料用 `sessionQuery` + 活动 `sessions`，未加载 Session 用
  `sessionProjectionCache` 的 `forgeChangeRequests` 快照（JSON 形状解码）；存储表 `states` 的 schema
  只校验 URL 与正数 number，其余字段按类型解码（zod `.strict()` 的未知键拒绝未逐一复刻）。
- **轮询计时**：`viewer-lists` 的退避用 `time.Timer` + 唤醒通道，语义按“轮末等待可被 refresh 提前结束”
  实现；计时精度与 DSH 的单线程 tick 不同（有界等待，不按 tick 计数）。
- **worktree 持有的 Go 形态**：`holdCreation`/`holdRestoration` 用 `agent.RunMaintenance` 的 goroutine
  加显式决策通道；DSH 的“维护任务 latch 唤醒”没有 Goroutine 等价物。可观察行为（消息等到 worktree
  就绪/恢复，retry/recheck/stop 生效）保持；Agent 忙时同样不持消息。
- **lens 运行的取消**：DSH 用 `Promise.race` 让调用方在超时/撤回时立刻得到结果，同时注册器的 disposer
  等 `classify` 本身结束；Go 版同样在 goroutine 里跑 `Classify` 并由注册器 wait-group 等待，调用方在
  `operation` 取消时立即返回。
- **`worktreeCleanup` 的 revision**：线上仍是 `number|null`，Go 用 `*int`。
- **`@RemoteScope`**：本包没有 scope 方法（与 DSH 一致），所有方法为 `direct`。
- **`refresh`/`revisit` 的等待**：DSH 返回 promise 等 inspection 与 probe；Go 在 handler 内联等待
  inspection goroutine 完成，probe 继续异步（其结果仍经 `follow` 流发布，与 DSH 相同）。

## 测试

- `go test -tags gtk3 -count=1 ./packages/experimental/client-ui-forge/...`：纯模块（分支名、wildmatch、
  diff/numstat、porcelain 解析、layers/attributes/lens digest 与 DSH 数值 golden、两个缓存、worktree
  投影状态机、change request states 基线/变更/持久化）、真实 git 仓库（inspect、三种 scope 的 localDiff、
  stage/staged、stale 与路径替换拒绝、localText/oldText、baseBranches/commits、hasBranch、branch scope
  比对另一分支）与 `internal/gatewaytest` 真 HTTP 的 `forgePanel/hostReadiness`。
- 未翻译的 DSH 宿主用例：`controller.host.spec.ts`、`review*.host.spec.ts`、`panel-revisit.host.spec.ts`、
  `host-readiness.host.spec.ts`、`host-stream.host.spec.ts`、`local-head.host.spec.ts` 中依赖 vitest 假时钟/
  spyOn 的时序断言——其可观察行为由上面的真实 git/HTTP 用例覆盖（逐步翻译中）。