status: done

# @deepseek-ai/dsh-experimental-forge-session → Go

DSH 包描述：把变更请求绑定到"创建/推送/跟踪它们"的 Session——`forgeChangeRequests` 投影折入 shell 调用结果、
PTC 程序里的 shell 分派、`plugin:forge-session/binding` 记录与 `git push` 输出；按 provider 注册的命令规则识别
URL；推送后与调用方报告分支时按 branch 反查开放的 PR/MR；被绑定且在视图里的变更请求通过 `ctx.forge` 轮询。

Go 包：`packages/experimental/forge-session`（`package forgesession`），Loader 行名与 `package.json` 的 `name` 一致。

## 文件映射

| DSH | Go | 说明 |
| --- | --- | --- |
| `src/types.ts` | `types.go` | 绑定词表、`ForgeCommandRule`（含 `Select` 回调）、投影状态、`Config` |
| `src/references.ts` | `references.go` | `simpleCommands`：手写 shell 分词（`shell-quote` 的子集） |
| `src/commands.ts` | `commands.go` | `validateRule`/`compileRules`/`commandOf`/`commandIn`/`pushedBranches`/`sameChangeRequestUrl`、规则编译与匹配 |
| `src/projection.ts` | `projection.go` | `BINDING_RECORD`、`ForgeChangeRequestsProjection`（含严格 state schema 与 client view） |
| `src/reference-lookup.ts` | `reference_lookup.go` | 观察 `tools/result`、以真实 shell 执行 lookup、记录确认的 URL |
| `src/index.ts` | `index.go` | `ForgeSessionService`（`ctx.forgeSession`）、命令注册、绑定/发现/跟踪/隐藏、Session 监视 |
| `tests/*.spec.ts` | `*_test.go` | references/commands/projection/service/reference-lookup 行为逐条移植 |

## 服务面

- 服务键：`forgeSession`；`inject = ['forge','sessions','sessionProjections']`。
- 配置 schema：`discoveryTimeoutMs` 默认 30000；校验文案逐字：
  `forge-session: discoveryTimeoutMs must be a positive integer no greater than 2147483647`。
- 投影：键 `forgeChangeRequests`，stateVersion = `5 * 2^32 + FNV-1a(排序后的 id@version)`（与 DSH 同一算式），
  wire view 为 `bindings`（隐藏项也在内），state schema 严格（未知成员、负 seq 一律拒绝）。
- 插件记录：`plugin:forge-session/binding`，payload `{action, url}`（`track|dismiss|discover|reference`）。
- Go API：`RegisterCommands(ctx, *ForgeCommandRule)`、`ChangeRequests(session)`、`Track`、`Dismiss`、
  `DiscoverBranch`、`Watch(ctx, session, listener, options)`。
- 事件：监听 `session/event`、`session/disposed`、`forge/providers-changed`、`tools/result`。
- 本包没有 Remote 方法（DSH 源码也没有）。

## 未移植

（无）

## 未移植（非宿主行为）

- `src/client/**` 与本包前端半边（`client-ui-*` 属别包）：前端直接用 DSH 发布产物。
- `tests/loader-composition.spec.ts`：它用真实 cordis loader 动态装载两包；Go 的插件是编译期注册
  （`internal/registry` + `apps/cli/plugins.go`），等价覆盖在 `harness_test.go` 的真实组合（session 存储 +
  投影注册表 + forge + forgeSession + 规则 fiber）里。
- 依赖 vitest 假时钟/`vi.spyOn` 内部方法的断言形式：改为真实时间的有界等待与脚本化 provider。

## 偏差

1. **shell 分词是手写实现**：DSH 用 `shell-quote`，本移植实现其接受子集（不含展开/替换、必须配平引号、
   只认分隔符与 `2>&1`），并保留 DSH 的前置过滤（含变量/命令替换/换行即整行作废）。用户可见后果：无——
   被识别的命令行集合与 DSH 相同（含 `$PR`、`$(...)`、反引号、未闭合引号一律不识别）。
2. **RE2 无 lookaround**：DSH 的 `(?![\w-])`（页面 URL 右界）与 `(?!)`（空规则集）改写为"先匹配再按字节判断
   右界"和 `[^\s\S]`（永不匹配）。用户可见后果：`…/pull/12abc` 之类不会被误认成 `…/pull/12`，与 DSH 一致。
3. **FNV-1a 按 UTF-16 码元计算**（与 DSH `hash` 相同），版本号是 int64。
4. **Session 生命周期用强引用映射**（`map[*Session]*sessionLifetimeState`），DSH 用 `WeakMap`；在
   `session/disposed` 时删除并取消。用户可见后果：无（生命周期边界显式清理）。
5. **析取（discovery）在 `session/event` 处理里另起 goroutine**（DSH `void discover(...)`）；`DiscoverBranch`
   同步等待结果。超时文案仍是 `FORGE_DISCOVERY_TIMEOUT after <ms>ms`（`util/timeout`）。
6. **监听器失败日志**：DSH 用异常捕获文本；Go 用 `recover` 后
   `forge-session: change request listener failed: …`（同一文案，`%v` 形式）。
7. **`stateSchema` 用 `encoding/json` + `DisallowUnknownFields`** 等价 zod `.strict()`；`seq` 以数值校验
   非负整数后转 `SessionSeq`。
8. **测试里的命令行构造**：DSH 用 `Session.append` 造事件；Go 投影单测直接构造已提交事件（折叠只依赖事件），
   服务测试则走真实 Session 存储与 append 校验。被断言的可观察结果不变。

## 测试

`go test -tags gtk3 -count=1 ./packages/experimental/forge-session/` 全绿：
references/commands（规则校验、证据分类、lookup 选择、push 解析、URL 身份）、projection（17 例折叠）、
service（绑定/发现/track/dismiss/监视/规则补注册/配置校验）、reference-lookup（真实 bash 执行）。

## 范围外

无。`apps/cli/plugins.go` 的接线由 lead 统一做（本包只提供 `Plugin`）。