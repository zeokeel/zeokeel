status: done

# @deepseek-ai/dsh-experimental-forge-github → packages/experimental/forge-github

DSH v0.2.3-alpha.3 的 GitHub provider（`ctx.forge`），通过宿主上的 `gh` CLI 读
GitHub / GitHub Enterprise 的 pull request，并在 forge-session 运行时注册 `gh`
命令规则（把 PR 绑定到 Session）。纯宿主包，无 Remote、无浏览器半边。

## 文件对照

| DSH `src/` | Go | 说明 |
| --- | --- | --- |
| `index.ts` | `index.go` + `package.go` | Loader 行 `@deepseek-ai/dsh-experimental-forge-github`；`Config` schema（同字段/默认值/volatile `hosts`）、`inject: ['forge']`、providers 注册与 `loader/volatile-update` 换发、settings 呈现策略、`forgeSession.registerCommands` 接线 |
| `gh.ts` | `gh.go` + `gh_signal_{unix,windows}.go` | `gh` 执行器：argv 原样、scrubbed env + `GH_PROMPT_DISABLED/GH_NO_UPDATE_NOTIFIER/GH_PAGER/NO_COLOR/CLICOLOR`、stdin 输入、超时、取消、每流 `maxOutputBytes`、退出码、stderr 结尾换行剥离、三类错误（`GhUnavailableError`/`GhTimeoutError`/`GhOutputLimitError`） |
| `urls.ts` | `urls.go` | 远端 URL / pull URL 解析（含 enterprise host 与 HTTP 端口）、segment/commit 校验、`encodeURIComponent` 逐段编码 |
| `commands.ts` | `commands.go` | `GH_COMMANDS`（id `gh`、version 2）与 `Select` 的三种命名方式（URL、`--repo`+号、`gh api` REST 路径） |
| `pull-request-node.ts` | `pull_request_node.go` | 写前读 node id 与 head，head 不同即 `stale` |
| `graphql.ts` | `graphql.go` | 所有 GraphQL 文档（逐字）、别名批量查询构造、snapshot/brief/head/commits 映射、分页、部分错误（path 作用域）解析、check 归并、reviewer 归并、`actions:` rerun 身份 |
| `provider.ts` | `provider.go` | `forge.Provider` 与全部能力接口的实现、批量大小、按 host 分组、失败分类（认证/限流/过大/未找到/不可用/取消）、`diff` 的 base 预读推测 |
| `commits.ts` | `commits.go` | 提交列表分页钉在同一个 head |
| `compare.ts` | `compare.go` | compare API diff（`--allow-escape-sequences`，旧版 `gh` 回退） |
| `mutation.ts` | `mutation.go` | GraphQL mutation 经 stdin 发送一次，refused/unknown 判定 |
| `description.ts` | `description.go` | 描述、标签、上传图片的签名地址与过期时间（JWT `exp`） |
| `activity.ts` | `activity.go` | 时间线 100 条，kind 映射、merge 隐含 close 的剔除、可评论判定 |
| `threads.ts` | `threads.go` | review thread 读取（head 钉住、分页、字节预算、位置/锚点映射） |
| `viewed.ts` | `viewed.go` | viewed 标记读取与 mutation |
| `viewer.ts` | `viewer.go` | 三个 viewer 列表（search）与计数 |
| `overview.ts` | `overview.go` | review 请求（用户/团队/机器人）、候选人、更新分支、auto-merge |
| `review.ts` | `review.go` | 一次性 comment/review 提交（REST，JSON stdin，回执校验） |
| `review-writes.ts` | `review_writes.go` | 线程与 pending review 的 7 种写入（GraphQL，写前 head 检查） |
| — | `json.go` | Go-only glue：`JSON.parse`/`JSON.stringify` 语义（保序对象、不转义 `<>&`）、zod 风格窄化（对象/数组/整数/可空字符串/ISO 时间） |

测试：`tests/urls.spec.ts`→`urls_test.go`、`gh.spec.ts`→`gh_test.go`、
`commands.spec.ts`→`commands_test.go`、`graphql.spec.ts`→`graphql_test.go`、
`provider.spec.ts`→`provider_test.go`、`briefs.spec.ts`→`briefs_test.go`、
`threads.spec.ts`→`threads_test.go`、`activity.spec.ts`→`activity_test.go`、
`description.spec.ts`→`description_test.go`、`viewed.spec.ts`→`viewed_test.go`、
`viewer.spec.ts`→`viewer_test.go`、`overview.spec.ts`→`overview_test.go`、
`review.spec.ts`→`review_test.go`、`review-writes.spec.ts`→`review_writes_test.go`、
`compare.spec.ts`→`compare_test.go`、`plugin.spec.ts`→`plugin_test.go`；
`harness_test.go` 是 fixture 与记录型 `gh` 执行器（写进 `t.TempDir()` 的 shim 用于
真实进程语义，其余用记录函数）。

## 能力接口（均实现，取自 DSH 实现集合）

`forge.Provider`（Forge/Hosts/Label/ChangeRequestNoun/MapRemote/ChangeRequestFromURL/
ChangeRequestURL/Fetch/FindByHead/Readiness/MarkReady/Merge/Diff/FileText/FileURL）、
`BriefFetcher`、`ChecksFetcher`、`SnapshotBatcher`、`BriefBatcher`、
`ViewerLister`、`DescriptionReader`、`ActivityReader`、`Commenter`、
`ReviewSubmitter`、`ReviewReader`、`ReviewWriter`、`CommitsReader`（Commits/Compare）、
`MergeBaseReader`、`ViewedFilesService`、`ChecksRerunner`、`ReviewRequester`、
`BranchUpdater`、`AutoMerger`。

## 未移植（非宿主行为）

- `README.md` / `README.zh.md` / `README.i18n.yaml` / `locale/`：文档与前端文案，随
  npm 前端产物。
- `tsconfig.json`、构建配置：Go 无对应物。
- `src/client/**`（本包没有）：前端由 DSH 发布产物提供。
- 测试机制差异未逐条翻译的用例：vitest 的 `vi.stubEnv`（Go 用 `t.Setenv` 覆盖同一断言）、
  `vi.waitFor`+Promise 调度顺序（Go 用 channel 屏障复现同一并发断言）、
  zod 内部错误文案（Go 只断言公开的错误消息与失败码）。

## 偏差

- **错误即失败的接口形状**：DSH 的 provider 方法在 owner/name/号/commit 非法时 `throw`；
  Go 的 `forge.Provider` / `ChecksFetcher` / `CommitsReader` / `Diff` / `ReadReview` /
  `WriteReview` / `ListForViewer` 等只有返回值，所以这些入口把同一错误文本放进
  `ForgeFailure{code:'unavailable'}`（写入口用 `failed`/`stale`）。同一原因使
  `FetchChecks` 的取消以 `unavailable` + 取消原因返回（DSH 会 reject）。用户可见后果：
  只有"调用方传入了无法内联的引用"或"在 check 详情读中取消"才会出现，界面显示同一句
  `forge-github: invalid …` / 取消原因而不是宿主级错误提示。
- **`GhRunner` 的取消语义**：execa 用 `cancelSignal` 杀子进程并以 `signal.reason` reject；
  Go 用 `context.Cause` + SIGTERM（+2 s `WaitDelay` 收尾），返回的错误文本与原因相同。
  用户可见后果：无（中止仍以同一 reason 传播）。
- **`diff` 的 base 预读**：DSH 用 `AbortSignal.any([signal, speculation.signal])`；
  Go 用一个可取消的子 context 承载同一次并发 compare，并在 head 不匹配/读失败时
  取消并等待它结束。用户可见后果：无，请求与结果顺序一致。
- **JSON 校验**：zod schema 换成手写窄化函数（`json.go`），接受/拒绝的集合相同，
  但 `zod` 内部诊断文本不出现；对外错误仍是 DSH 原文（如
  `unexpected GitHub response to the review thread read`）。
- **写盘/请求体字节**：mutation/comment 的 JSON 用保序对象与
  `SetEscapeHTML(false)` 复刻 `JSON.stringify`（不转义 `<`、`>`、`&`，`\u2028/\u2029`
  保持原字符）。用户可见后果：无。
- **执行器归属**：DSH 直接用 execa；Go 的 `gh.go` 是等价的 execa 端口（argv 原样、
  `stdin: 'ignore'`/`input`、`timeout`、`cancelSignal`、`maxBuffer`、`reject:false`），
  env 来自已移植的 `packages/subprocess/subprocess.ScrubbedParentEnv`。
  `packages/util/native-command` 的 `execFile` 端口没有 stdin/自定义 env/超时/每流限额，
  用它无法保持 execa 语义。用户可见后果：无。
- **`gh` 不可执行的 `shortMessage`**：Go 生成
  `gh could not start: Command failed with ENOENT: …\nspawn … ENOENT`，
  DSH 为 execa 的 `Command failed with ENOENT: …`；错误类型与分类相同。
- **`submit-pending` 的正文**：Go 核心的 `ForgeReviewWrite` 把该正文放在 `Summary`
  （`body` 留给 reply/edit-comment），provider 读 `Summary`，为空时回退 `Body`，
  以便两种调用方都能工作；线上字段仍是 GraphQL 的 `body`。
- **`forgeSession` 接线是可选注入**：DSH 用 `ctx.inject(['forgeSession'], …)`；Go 用
  `ctx.Inject` 在同一时机注册 `GH_COMMANDS`（`command rule` 的 id/version 与 DSH 相同，
  forge-session 已自带同一规则的行为测试）。用户可见后果：无。
- **settings 呈现**：DSH `ctx.inject(['settings'], scope => scope.settings.configure({auto:false}))`；
  Go 用 `settings.ConfigurePresentation(ctx, Presentation{Auto: false})`（服务缺失时静默跳过）。
  用户可见后果：无。

## 环境类（B 类，本机/CI 拿不到证据）

- 真实 `gh` 认证与真实 GitHub/Enterprise 网络：测试只用记录型 `gh` 执行器与夹具 JSON
  （`gh.spec.ts` 的 shim 与本包 `gh_test.go` 的真实 shim 覆盖进程语义）。
  `Readiness` 用 `gh auth status` 的真实结果分类，未在 CI 里配置凭据，因此"已登录"分支
  只由夹具验证。用户可见后果：在真实环境里 `gh auth login` 后 provider 即就绪（与 DSH
  相同），但本仓库测试无法复现真实 API 的限流/权限文案。