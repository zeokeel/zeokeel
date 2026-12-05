status: done

# PARITY — packages/extensions/creation-recommendations

DSH: `packages/extensions/creation-recommendations` (`@deepseek-ai/dsh-creation-recommendations`
v0.2.3-alpha.3). Loader row `@deepseek-ai/dsh-creation-recommendations` → `*Plugin{}` (plugin name
`PersonalizedPages`, inject `['tools', 'pluginManager', 'agents', 'subagents', 'profileContext',
'skills', 'actionCards']`). Registers the action card kind `create_personalized_page`, the skill
`personalized-pages` (through `actionCards.skillProvider`) and a `plugin_manager` tool guard for
Creator subagents.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` — `personalizedPages` (`start`, `decide`, `generate`, `installProfileCopy`, `restore`, `recover`, `recoverOnOpen`, `underCreator`, guard, `disposeOf`, `creatorPrompt`), `recordPhase`, `settled` |
| `src/skill.ts` | `skill.go` |
| `src/types.ts` | `types.go` |
| `src/generated-bundle.ts` | `generated_bundle.go` — `ValidateGeneratedBundle`, `containedFile`, `isBuiltFile`, `exportedEntry`, `validateLinks` |
| `skills/personalized-pages.md`, `references/*.md` | `personalized_pages.md`, `references/` (embedded by `policy.go`, materialized under the user cache) |
| — | `manager.go` (Go-only `Manager` / `Creators` seams over `pluginManager` and `subagents`) |
| `tests/creation.spec.ts` (skill, location rules, reconciliation cases), `tests/generated-bundle.spec.ts` | `index_test.go` |
| `tests/status-context.spec.ts`（4 例） | `status_context_test.go`（真实 action-cards + 真实 `agent/pre-step` waterfall + 受控 Creator：create→cancel 的状态指引、后到的状态不被先到的日志重放、installed/removed/failed 三种结果且不再启动 Creator、已接受工作与其重试跨用户消息保留） |
| `tests/loader-composition.spec.ts` | — (see 未移植) |

## What the card does

A `create_personalized_page` card carries a placement (`sidebar-right`, `page`, `sidebar-left`, or a
human-authored instruction of at most 1,000 characters) and optional existing content. `create` starts a
Creator subagent with the `cordis` preset in a source directory under the Session's working directory,
with the reserved package name `@dsh-local/view-<id>`; the script it is given asks for a package, a
plain-YAML insert-only `cordis.patch.yml`, and built runtime entries, and asks for
`structured_output {"ready":true}` when done. The result is validated (`ValidateGeneratedBundle`),
copied to `<profile>/created-plugins/<id>`, validated again, and installed through
`pluginManager.installBundle`. `undo` removes the installed bundle while keeping the profile copy,
`restore` reinstalls that copy without a Creator, `cancel` stops a run that is not installing, and every
action first reconciles recorded phases against the installed profile.

## Deviations

1. **`pluginManager` and `subagents` are read through Go seams.** DSH calls the concrete services;
   Go's manager and subagent runtime need a real profile (and a model) to exercise, so this package
   resolves the untyped services and asserts them to `Manager` / `Creators` (both satisfied by the
   concrete types). Wire-visible behavior is unchanged; the tests provide controlled implementations.
2. **`resolve.exports` is a subset.** DSH uses the `resolve.exports` package to find a package's built
   entry. The Go port resolves an exact subpath, then a single-`*` pattern (longest key wins), with
   `default`/`import`/`require` condition order — the shapes a generated bundle declares. A manifest
   whose `exports` needs array fallbacks or nested condition combinations is not resolved.
3. **Patch YAML is parsed with the shared `internal/eemeliyaml` port** (eemeli/yaml semantics: plain
   YAML only; aliases, custom tags and duplicate keys are refused), instead of `yaml`'s `parseDocument`.
   A reserved-package-name scalar must be quoted in the generated patch (`@` cannot start a plain YAML
   scalar) — an authoring rule, not a behavior change.
4. **The reference paths are materialized once.** DSH passes `import.meta.resolve('…/references/x.md')`
   paths to the Creator; the Go build embeds those files and writes them under
   `os.UserCacheDir()/zeokeel/creation-recommendations/<sha12>/` (the same approach as D3's skill
   directory), then passes those absolute paths.
5. **`cp -r` semantics.** DSH copies with `cp(..., {verbatimSymlinks: true, errorOnExist: true})`; the
   Go copy refuses an existing target, preserves relative links verbatim, and creates files 0600 /
   directories 0700 (DSH keeps the source modes).
6. **`AbortController`.** A creation run owns a `context.Context` (cancelled by `cancel`, by the
   Session's disposal, or by unload); `signal.throwIfAborted()` becomes explicit `context.Cause` checks,
   and the Creator's `activation.result` is awaited with `ResultFuture.Wait(ctx)`.
7. **Installation is refused by the product decision.** `installBundle` answers DSH's failed-installation
   record (HANDOFF §7 D6), so a completed Creator validates and copies its bundle and then records
   `failed`; the whole surrounding flow (validation, profile copy, undo/restore, reconciliation) is
   ported and runs unchanged. `removeBundle` likewise answers the refusal record.

## 未移植

无。

本轮补齐 `tests/status-context.spec.ts` 的第四条
`restores an open proposal and a later dismissal across a plugin reload and Session reopen`
（`reload_test.go`）：行卸载→重挂、Agent 从 seed 事件重建同一个 Session（
`session.NewSession` + 记录的事件）、恢复出的 dismissed 指引、消费后为空、第一张卡 create→cancel→
`cancelled`，以及**第二张卡的 dismissed 跨重载与重开仍在**。DSH 的 `agentHandle.dispose()` 对应
`agents.Register` 的 detach。

## 剩余项（环境 / 按产品决定不做）

- **`tests/loader-composition.spec.ts`**：整条旅程经真实 AgentLoop（模型作答 `action-card` → 点击 Create
  → Creator 子代理运行 → 安装 → 状态通知进入下一轮）。卡点是 **Creator 的提示词往返**：`generate` 要等
  真实 Creator 返回 `structured_output {"ready":true}` 并写出生成包，本构建没有可脚本化的"提示词往返"
  子代理运行时（`subagent` 侧的 `startActivation` 只提供结果 future）。等价链路已覆盖：技能注册与目录、
  卡片字段校验与 location 规则、`recover` 的相位对账、生成包校验器、参考文件物化，以及**卡片动作全链路**
  （`status_context_test.go`/`reload_test.go`：create → Creator 受控完成 → 两阶段校验 → profile 副本 →
  安装记录 → installed/removed 状态通知 → 下一个 pre-step 请求）。
- **`tests/creation.spec.ts` 的快照用例**：DSH 用 vitest 快照固定卡片状态通知与技能目录文本；Go 没有快照
  机制，同一文本由 action-cards 的状态通知用例与 `index_test.go` 的目录断言逐字固定（按产品决定不做）。
- **`tsdown.config.ts`**：构建脚本，不移植（非宿主行为）。

## 未移植（非宿主行为）

无（`locale/*.json`、README、`icon.svg` 由 DSH 前端/文档产物提供）。