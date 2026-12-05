status: done

# PARITY — packages/experimental/auto-review

DSH: `packages/experimental/auto-review`（`@deepseek-ai/dsh-experimental-auto-review` v0.2.3-alpha.3）。
Loader 行（`cordis.patch.yml`）：`- id: auto-review, name: '@deepseek-ai/dsh-experimental-auto-review'`
→ `&Plugin{}`（name `experimental-auto-review`，inject `approval`、`llm`、`permissionPresets`、
`sessions`、`tools`、`workingDirectory`）。

功能：注册 `auto` 权限预设（`permissionPresets.registerAuto`）；Auto 下每个 native 调用与 PTC 内层调用
在派发前由当前 agent 的同一 provider/model 走一次 `REVIEW_POLICY` 审查（purpose `auto-review`），
按严格 JSON 结论放行 / 拒绝（`AUTO_REVIEW_DENIED`）/ 回退人工审批 / fail-closed
（`AUTO_REVIEW_FAILED`）；集成卸载时把仍处于 Auto 的活 Session 迁到 `danger-full-access`，
应用整体关闭时保留 Auto。

## 文件对照

| DSH 文件 | Go 文件 |
| --- | --- |
| `src/index.ts` | `index.go`（常量与 `REVIEW_POLICY` 原文、事实快照 `snapshotAutoReview`、授权历史过滤、审查请求构造、结论解析、pre-execute 中间件、Auto 预设注册、卸载迁移） |
| `src/locales.ts` | `locales.go`（8 种语言的 denied 文案原文、`DeniedDisplayReason`） |
| `package.json` / `cordis.patch.yml` | `package.go`（`PackageName` + `registry.Register`） |
| `tests/auto-review.spec.ts` | `harness_test.go`（夹具）、`auto_review_test.go`、`ptc_and_facts_test.go`、`delegation_test.go`、`teardown_test.go` |
| `tests/auto-review.e2e.ts` | `e2e_test.go`（确定性模式）、`e2e_live_test.go`（`//go:build live`，真实 DeepSeek 审查） |
| 组合（bundle 行） | `composition_test.go`（行表对照发布的 `cordis.patch.yml`、注册表解析、真实 Loader 下挂载/禁用/整体关闭） |

## 测试对照

`auto-review.spec.ts` 的全部 describe 均已翻译（`it.each` 变体用子测试或表驱动展开）：

- native review request（最新路由与过滤后的日志输入、重用 call id、继承/子会话/侧会话授权、2/3 层嵌套 fork、
  子会话身份不完整、压缩后的授权、只追加审查、撤销/替换/冲突、空/非 JSON 参数、六种合法结论 + 显示理由、
  三种 ask 结果、下游拒绝、22 种非协议失败、非 Error 的中间件抛出）→ `auto_review_test.go`
- PTC 内层审查（原始理由、重用 PTC id）、旁路（无 agent / 非 Auto / 外层 `run_code`）、native 事实
  fail-closed 19 例、缺 cwd 回退、PTC 事实 fail-closed → `ptc_and_facts_test.go`
- out-of-process delegation boundary → `delegation_test.go`（真实 `subagent` + `tool-subagent`
  `provider: remote-boundary`、`maxDepth: provider-managed`，脚本化 out-of-process provider）
- cancellation and integration teardown（restart 迁移、应用关闭 ×3、调用方取消 ×3、活卸载迁移 ×3、
  观察者前关闭准入、下游守卫卸载、未派发即取消、重装、发布不校验预设表）→ `teardown_test.go`

`auto-review.e2e.ts` 两个用例（8 例风险/授权认证、拒绝回灌后重审 ×native/ptc-inner）在
`e2e_test.go` 以 DSH 的确定性模式运行：真实 AgentLoop、真实 `bash-sandbox` + `tool-bash`、
`fs-sandbox` + `tool-fs`、`ptc-runtime-node`（用户 PATH 上的 `node`，缺失时按环境跳过）、
`llm-deepseek-api-key` 路由；只有主模型与审查结论脚本化。真实模型模式（DSH
`DSH_AUTO_REVIEW_CERTIFICATION=1`）按 D13 放在 `e2e_live_test.go`：`-tags live` 且有
`DEEPSEEK_API_KEY` 才跑，无 key 时跳过。

## 偏差

- 根卸载判定：DSH 用 `ctx[Context.root].fiber.state` 区分"应用整体关闭"（保留 Auto）与"本集成被单独
  卸载/重启"（迁移到 `danger-full-access`）。Go 内核的 `DisposeAll` 先逐个卸载子 fiber、最后才卸载
  root，卸载本插件时 root 仍是 Active；因此 Go 额外在激活时捕获 Loader 服务，把"root fiber Active
  且 Loader fiber Active"作为应用仍在运行的条件。可观察结果与 DSH 一致（`composition_test.go`
  的禁用行迁移 / `DisposeAll` 保留两例固定该分界）。
- 应用关闭用例的 Session 持有方式：DSH 用例里 Session 在 root 卸载后仍可读；Go 的 `sessions.create`
  归属调用方 fiber，会先于本插件被卸载，所以测试改用 `Prepare/Enter/Announce` 让 Session 在 drain
  时仍是活的，断言内容不变。
- `WeakMap<Session, …>`（已展示的工具 schema 缓存）→ 普通 map + `session.OnDisposed` 清理。
- 准入、进行中审查集合与 schema 缓存由互斥锁保护（Go 无单线程事件循环）；卸载时先关闭准入再
  abort 并等待进行中的审查结算，顺序与 DSH 相同。
- 中间件抛出非 Error 值：DSH 捕获 `throw 'string'`；Go 对应为 panic，`classifyRisk` recover 后以
  `fmt.Sprint(value)` 作为同一失败文案中的值。
- 非 JSON 参数的错误文案：DSH 把 `JSON.parse` 的 V8 报错原文嵌入失败理由；Go 嵌入的是
  `sf.ParseJSON` 的报错。错误码、失败类别与前后缀文案相同，测试只断言稳定部分。
- 工作目录：DSH spec 用 `/workspace` 字面路径并靠 `provideWorkingDirectoryFixture` 不落盘；Go 的
  working-directory 服务会校验真实目录，测试改用 `t.TempDir()`，断言按实际路径比较。
- delegation 用例：Go 的 `subagent.StartRequest` 结构上就没有 `permission`/`sandboxMode`/
  `approvalPolicy` 成员，DSH 的三条 `not.toHaveProperty` 由类型保证，测试只断言 `AgentOptions`、
  `MaxDepth` 为空与 `Parent`/`Cwd`。
- e2e：DSH 用 `vi.stubEnv('DSH_HOME')` → Go `t.Setenv`；认证摘要 DSH 写 stdout，Go 写 `t.Logf`
  （同一 JSON 形状，同样不含原始响应/提示/凭据）；PTC 用例在主机无 `node` 时按环境跳过
  （`testenv.SkipDependency`）。

## 未移植

（无）

## 未移植（非宿主行为）

- `README.md` / `README.zh.md` / `README.i18n.yaml` / `docs/DETAIL*.md` / `docs/preview*.svg` / `icon.svg` /
  `locale/*.json`：包说明与 Loader UI 元数据（发布产物原样随前端提供），不是宿主行为。
- `tests/fixtures/headless-reviewer.ts`：DSH CLI 冒烟测试（`apps/cli`）用的审查替身插件，本包 spec 不使用；
  属 apps/cli 的测试机制。
- spec 中对返回值 `Object.isFrozen` / `deepFreeze` 的断言（类别：不可表达）：Go 值没有冻结语义，
  返回值都是副本，不可变性由类型与拷贝保证。
- PTC 事实 fail-closed 表里"binding schema 缺 `description`"一例（类别：不可表达）：Go 的
  `llm.ToolSchema.Description` 是非指针字符串，无法表示"成员缺失"，与空串不可区分；同表其余子例已翻译。
