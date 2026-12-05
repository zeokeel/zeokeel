status: done

# PARITY — @deepseek-ai/cordis-plugin-loader (DSH `vendor/loader`)

| DSH file | Go file | Status |
| --- | --- | --- |
| `src/index.ts` | `index.go` | ported (Loader service, `Plugin`, `Start`, `SetBuiltin`) |
| `src/config/utils.ts` | `config_utils.go` + `evaluate.go` | ported; `evaluate` replaced (below) |
| `src/config/entry.ts` | `config_entry.go` + `volatile.go` | ported (options merge, `update`, volatile commit, resolver) |
| `src/config/diff.ts` | `config_diff.go` | ported (`EqualExceptVolatile`) |
| `src/config/tree.ts` | `config_tree.go` | ported (`EntryChange`, `commit`, `Create`/`Remove`/`UpdateAt` with moves) |
| `src/config/group.ts` | `config_group.go` | ported |
| `src/config/isolate.ts` | `config_isolate.go` | approximated with kernel context derivation; the `loader/patch-context` waterfall is ported |
| `src/config/utils.ts` positions (`relocate`, `formatLocation(s)`) | `location.go` | ported (`Relocate`, `Entry.GetLocation`, `Entry.GetOuterStack`, `Entry.TraceValidation`, `EntryGroup.GetOuterStack`, `EntryTree.GetLocation` hook) |
| `src/internal.ts`, `src/resolve.ts` | — | not applicable (Node ESM internals) |
| — | `cosmokit.go` | Go-only helpers (`structuredClone`, `deepEqual`) |
| — | `packages.go` | Go-only `createRequire(parent).resolve(specifier)` over registered package roots |

## 环境限制与产品决定（非能力缺口）

**用户可见后果**：①profile 里的配置写回由 `Entry.SaveConfig` 完成，语义是回写 patch 片段，与 DSH「fiber 保存时把已简化 config 交给 tree.commit」在盘面上可能不同（`!!js` 表达式不会被固化）；这是内核 K-3 未落地造成的，不是本包缺实现。②HMR 只做 profile 重组、不换装模块，所以运行中替换实现要重启。

- **Fiber 保存的树内报告**（`cordis-entry-commit.spec.ts` 第 2 个用例的 `fiber.update` 一段）：DSH 由
  Cordis 的 `internal/commit`（fiber 保存 → `entry.options.config = simplify(raw)` → `tree.commit`）驱动。
  Go 内核不发这个钩子，且它的 `internal/update` 钩子只拿到**已插值、已校验**的 config（`Fiber.RawConfig()`
  在钩子运行时仍是旧值），写回会把 `!!js` 表达式固化成求值结果并写入 schema 默认值——盘面会与 DSH 不同。
  已提交内核提案 `docs/KERNEL-REQUESTS.md` K-3（`internal/commit` 钩子，与 K-1 同批 `v0.1.4`）。
  仓库侧以 `Entry.SaveConfig`（嵌套树回写自己的 patch，见 include）承担"树内写回"这一半，两者不冲突。
- **`envData`、`exit`、`unwrapExports`、HMR `moduleNamespace`、`loader/resolve` 的 Node ESM
  内部实现**：JS 内核机制，Go 侧没有对应面。
  **HMR `moduleNamespace`（明确结论）**：它是 **Node ESM 模块换装**的句柄——DSH 的 `Entry` 在 `_init` 里
  把 `import()` 得到的模块命名空间存起来，`packages/boot/hmr` 的 `ReloadModules` 用它在"同一模块被多行
  引用"时按原 namespace 找回替换实现（`getActiveImplementations` / `updateEntries`），`EntryNamespaces`
  也靠它给 HMR 的模块解析定位已加载的 URL。Go 侧没有模块图（插件是编译期链接的注册表工厂，见 PARITY
  偏差 5、11 与 `packages/boot/hmr` 的 PARITY），HMR 不换装模块、只做 profile 重组，所以没有可保存的
  namespace。**不属于"未移植"，属于产品决定（HANDOFF §0.3：只做源码插件）在 loader 上的必然结果**：
  不提供 `Entry.ModuleNamespace`；若将来引入模块换装，先在 KERNEL-REQUESTS 记录需求，再补这个字段。

## Deviations

1. **`!!js` evaluation is a whitelist interpreter, not `eval`.** `evaluate.go`
   parses a JS expression subset and exposes only: `process.env.X`,
   `process.platform`, `process.execPath`, `process.cwd()`,
   `process.getBuiltinModule('node:path').{join,dirname,basename,resolve}`,
   `process.getBuiltinModule('node:module').createRequire(u).resolve(s)`,
   `ctx.get(name)`, `ctx.<service>`, `ctx.baseUrl`, `baseUrl`,
   `dshHomePath(...)`, `dshPath(category, ...)`, `Number`, `String`, `Boolean`,
   `JSON.parse/stringify`,
   `undefined`/`NaN`/`Infinity`, string `split/trim/replace/includes/startsWith/
   endsWith/toLowerCase/toUpperCase/length`, array `map/filter/includes/join/length`,
   arrow functions with expression bodies, and the operators
   `! - + === !== == != < > <= >= && || ?? ?:`. Anything else fails with an
   `*ExprError` naming the expression. The environment (`Env`) is injectable:
   env lookup, cwd, platform, execPath, home path, base URL, module resolution
   and service lookup. Every distinct expression in DSH's shipped
   `packages/**/cordis*.yml` is covered by `TestShippedExpressions`.
2. **Home directory is injected.** `dshHomePath` calls `Env.HomePath` and
   `dshPath` calls `Env.CategoryPath`; the loader hardcodes neither
   `DSH_HOME`/`~/.dsh` nor `ZEOKEEL_HOME`/`~/.zeokeel`. Nil hooks make the
   expression fail. A context service named `dshHomePath`/`dshPath` of type
   `loader.HostFunc` **wins over the hooks**, because DSH meets these names
   through `with (ctx)` (`ctx.provide('dshHomePath', dshHomePath)` in app-boot),
   so a host that provides the service answers both `dshHomePath(…)`,
   `ctx.dshHomePath(…)` and `ctx.get('dshHomePath')(…)` with the same value.
   `HostFunc` is the general shape for a context service whose value is a
   function (DSH has no other kind of callable context property); its error
   surfaces as the expression's error.
3. **`undefined`.** An expression yielding `undefined` drops its object key in
   the interpolated config (JS keeps a key holding `undefined`, which
   Schemastery treats as absent) and is `nil` elsewhere. A volatile array that
   holds `undefined` (DSH distinguishes it from `null`) cannot be expressed.
   **Rows without a `config:` key (verified 2026-12-04).** DSH keeps the options
   exactly as written: `Entry.update` only reorders keys (`sortKeys`) and
   `Entry.merge` deletes a nullish key, so `entry.options.config` is `undefined`
   for a row that has none (and for `config: null`); the schema's defaults are
   applied later, once per activation, when the fiber resolves the raw config
   (`cordis/src/fiber.ts` `execute` → `resolveConfig` → `internal/config` →
   `~standard.validate`, where an object schema's `meta.default` is `{}` and the
   object resolver then fills every field default). Nothing is written back, so
   the raw options still have no `config` key afterwards. Go matches unchanged:
   `Entry.Config()`/`EntryOptions.Config()` return `nil` for that row,
   `resolveEntryConfig` interpolates then validates with the plugin's schema
   (Go `Schema.Validate(nil)` resolves to the default-filled object), and
   `Entry.ActiveConfig()` is that object.
   `config_absent_test.go` pins both halves plus the `config: null` spelling
   (`TestAbsentConfigStaysMissingAndDefaultsApplyAtActivation`,
   `TestExplicitNullConfigIsDeleted`).
3b. **Ordered config objects (D12, done 2026-12-05).** A config object is a
   JavaScript object, so its member order is own-key order. The Include reader now
   produces `session-format` ordered objects and the Loader carries them:
   `Interpolate` preserves an ordered object (including dropping an
   `undefined` expression member), `asMap`/`AsMap` read one as a map copy (read-
   only: the copy is what a mutation would not reach), `Clone` deep-copies one,
   `DeepEqual` compares one against a map or another ordered object (member order
   is irrelevant to `deepEqual`, as in DSH), and `cosmokit.VolatileEntries` /
   `cosmokit.CreateVolatile` see one. `resolveEntryConfig` hands the schema a
   plain-map view (`plainJSONValue`) because the schemastery walk reads Go maps,
   then rebuilds the validated value in the raw config's declaration order
   (`restoreConfigOrder`; members the schema *added* follow in sorted order, since
   a default has no order of its own). No schema ordering rule changed: the walk
   never sees the order.
   Evidence: `third_party/include`'s `TestConfigKeepsItsYAMLMemberOrderThroughTheLoader`
   (a `b, a, c` table reaches the plugin as `b, a, c`) and
   `packages/interaction/permission-presets`' catalog tests, which read the table
   order from the config.

4. **Numbers are `float64`** (JS number model), both from expressions and from
   the YAML reader in `include`.
5. **Name resolution.** `cordis:<name>` → `Loader.Builtins`; any other name →
   `Options.Lookup` (default `internal/registry.Lookup`). A miss does not fail:
   the entry is marked unresolved (`Entry.Unresolved()`, `Loader.Unresolved()`)
   and a `ModuleNotFoundError` (`Cannot find package '<name>'`) is logged at
   **error** level on every start, as DSH does; the same diagnostic (with the
   `name` option's position when the tree has one) stays available as
   `Entry.ImportError()` — the Go-only seam for tests and for consumers that
   want the object DSH passes to its logger.
6a. **Context patches go through the `loader/patch-context` waterfall.** Every start dispatches
   it on the entry's parent context with the entry as its single argument; the terminal derives
   the context (`Extend` → `Isolate`/`IsolateLabeled` → `Intercept`), and an in-place config update
   of a running entry dispatches it too, with the carrier update / `Fiber.Update` as the terminal.
   A listener may wrap the terminal or veto it by not calling `Next()` (a vetoed config update
   leaves the fiber on its previous config; a start still derives its context, because Go has no
   live prototype to leave unpatched). Deviations from DSH's `Entry._patchContext`: (a) a patch
   that has to *restart* the entry (a non-`config` option change) dispatches the waterfall from
   the restarted entry's own start — after the old fiber was disposed, not before; (b) the
   isolate realm migration of DSH's `isolate.ts` listener is not expressible (see deviation 7), so
   that listener is not installed; a third-party listener that only observes or reserves state
   before a start behaves as in DSH.

6. **Config interpolation and validation run in a wrapper plugin**
   (`entryPlugin`) rather than in `internal/config` listeners: the kernel's
   config hook cannot return errors. The wrapper also merges the entry's
   `inject` into the plugin's `Inject()` and validates with the plugin's
   `ConfigSchema()` after interpolation. Tree carriers (`TreeCarrier`: Group,
   Include) receive raw config, as DSH's `EntryGroup.key` check does. The same
   pipeline backs `Entry.ResolveConfig` (DSH `fiber.resolveConfig`), and its last
   step is the running plugin's write-time check registered through
   `Entry.OnConfigCandidate` — DSH's `ctx.on('internal/config', …)` for the
   plugin's own fiber. The seam exists because the kernel's `ConfigHook` has no
   failure channel and no public way to run the waterfall on a candidate;
   `Entry.CheckConfigCandidate` lets a host that interpolates and validates a
   candidate itself (config-editor's pre-write check) run the same step.
7. **Context changes restart.** DSH patches `isolate`/`intercept` onto a live
   context and migrates service implementations between realms. Here an
   entry's context is derived once per start
   (`Extend` → `Isolate`/`IsolateLabeled` → `Intercept`), and any change other
   than `config` disposes and re-inits the entry. Config-only changes call
   `Fiber.Update` (or `TreeCarrier.UpdateConfig` for groups/includes).
   Inject mappings: a key whose value is `{ required: false }` does not gate
   activation (the kernel has no optional injection).
8. **Volatile config does not remount; its raw config lives on the entry.**
   `Entry.update` takes the volatile-only path exactly when the only changed
   option is `config`, the fiber is Active and `EqualExceptVolatile` holds
   against the plugin's schema. It resolves the raw config through
   `resolveEntryConfig`, commits every changed reference in place
   (`cosmokit.UpdateVolatile`, so consumers keep the same reference) and emits
   `loader/volatile-update` with the changed paths once, after all values are
   committed and only when at least one value changed. Deviations: (a) DSH
   sets `fiber.rawConfig` without remounting; the Go kernel has no setter, so
   the raw config is kept on the entry (`pendingRaw`) and applied by the next
   activation; (b) the event is dispatched on the fiber's context with the
   kernel's isolation filter (DSH narrows it to listeners owned by that fiber),
   so a sibling entry in the same isolation scope also wakes — every consumer
   re-reads its own references, so this is a wakeup difference only;
   (c) listener panics are contained by the kernel (logged) instead of the
   loader warning and continuing; (d) the paths payload is ordered by schema
   declaration (= the validated config's key order, as DSH reports it), and a
   path outside the schema walk falls back to `VolatileEntries`' sorted order.
   A volatile-only update writes nothing to the tree, so a file-backed tree
   journals nothing (persistence of volatile fields happens through the
   profile patch document, not through the include journal).
8a. **`Entry.ActiveConfig` (Go-only accessor).** The config the entry's last
    activation received — interpolated by `!!js` and validated/default-filled by
    the plugin's schema — kept on the entry because the kernel stores the
    *caller's* config on the fiber (`Fiber.Config()`). DSH consumers read the
    equivalent object from `fiber.effectiveConfig`; `client-modules` uses it for
    the synced (browser-projected) config. Cleared when the entry restarts.
    `Entry.Plugin`/`Entry.Schema`/`Entry.ResolveConfig` expose the same facts for
    those consumers.
8b. **`loader/entry-unresolved` (Go-only event).** Emitted with the entry
    whenever a start finds no implementation for its name. An unresolved row
    creates no fiber, so no `internal/plugin` signal exists for it; the
    client-modules port listens for this event to compose browser-only rows.
8c. **Tree mutations are serialized against a file-driven reconcile**
    (`EntryTree.Mutation`). DSH reconciles in the microtask queue, so a
    mutation never interleaves with it; a Go tree may reconcile on a worker
    goroutine, and an interleaved mutation would be overwritten by the
    reconcile's options. `Create`/`Remove`/`UpdateAt` take that mutex and
    `Include` holds it around `Root.Update`. A file-backed tree therefore
    serializes mutations with its own reconcile; `Flush` still decides when a
    pending write has to be drained.
8d. **Moves.** `EntryTree.UpdateAt(id, options, parent, position)` merges
   options and optionally moves the entry into another group of this tree or of
   another tree (`parent` nil keeps the group, `""` is the root). A cross-tree
   move transfers the entry and its same-tree group members, rejects an id the
   destination already holds, reports a removal to the source tree and a
   creation to the destination tree, and commits both. DSH reparents the live
   context prototype; Go cannot, so a move without option changes keeps the
   context the entry started with until it restarts (relative module names and
   the `baseUrl` of a moved entry therefore keep the source tree's anchor).
8e. **Tree mutation reports.** `EntryChange` reports `{ID, Group, From,
   Options, Legacy}` synchronously after the tree applied the change: missing
   `Options` is a removal, missing `Legacy` a creation, both a change, and
   `From` names the group a same-tree move left. File-driven `EntryGroup`
   reconciliation, parent teardown and `Loader` removal do not report.
   A report owns its data (deep copies of `Options`/`Legacy`) instead of
   aliasing the live `Entry.options`: the hook journals it outside the loader
   lock, while `Entry.update` / `SaveConfig` keep writing that map under it —
   handing over the live map was an unsynchronized read/write pair (the
   `-race` failure). DSH hands over the one object because its commit runs in
   the same microtask; the values are identical. `EntryGroup.Position` (DSH
   `group.data.indexOf`) therefore also matches a reported snapshot by entry
   id after the identity scan, since ids are unique within a group, and the
   start path (`Entry.init`) reads an `Entry.options` snapshot taken under the
   lock for the same reason.
8f. **Tree sequence (`EntryTree.Seq`).** A `uint64` advanced by every reported
   tree mutation, read when a snapshot of the tree is taken and handed to the
   entries whose config the snapshot mounts (`TreeCarrier.UpdateConfig(config,
   seq)`; `EntryTree.Mount` and `EntryGroup.UpdateAt` carry it). DSH needs no
   such number: it reconciles in the microtask queue, so a composition
   computed before a nested write can never be delivered after it. A Go tree
   reconciles on a goroutine, so a file-backed child tree (`include`) uses the
   sequence to drop a config older than its own last write — structurally,
   without comparing contents (see `third_party/include/PARITY.md` 4e). The
   counter is atomic and independent of `EntryTree.Mutation()`: it orders
   deliveries, it does not serialize them, so the reconcile's existing lock
   semantics are unchanged.
9. **Group disposal.** When a group fiber goes away the kernel disposes its
   child fibers; `EntryGroup.Stop` only drops the registrations. A group's entry
   list is written back to its hosting entry (`ownsConfig`) after every splice,
   because DSH shares one array object between `entry.options.config` and
   `group.data` and a Go slice is a value.
9a. **Source positions are a tree hook.** `Entry.GetLocation(path)` asks its parent tree
   (`EntryTree.GetLocation`), which an in-memory tree leaves nil; `Include` installs the resolver
   that reads the file it parsed. `Entry.TraceValidation` rewrites a config-validation error with
   one `  - <message> (at <path>, file:line:column)` line per rejected value (the `$.path` prefix
   schemastery puts on its message is stripped, since Cordis keeps message and path apart), and
   attaches the owning entries' frames (`    at <id> (file:line:column)`, outermost last).
   `EntryGroup.reject` does the same for rejected entry options, and a missing module reports
   `Cannot find package '<name>' (at name, file:line:column)`. `schemastery.ValidationError`
   gained `Detail`/`FieldIssues()` for that; the loader consumes them through its own
   `IssueError` interface, so it depends on no schemastery type. Columns come from yaml.v3, which
   counts runes: an astral character (one UTF-16 surrogate pair in DSH's model) shifts the
   columns after it by one. `.json` files get positions too: the tree that owns them reads the
   file as YAML for its syntax tree, as DSH's `parseSyntax` does (JSON is a YAML subset).
9b. **Self-disposal is reported.** `Loader.WatchSelfDispose` (installed by `Start` and by the
   `Plugin`) subscribes to the kernel's `internal/status` hook: a fiber of a loader entry that
   reaches `Disposed` while the entry is still registered in its tree, its tree is still hosted
   by a running fiber and the entry is not disabled is taken for a plugin that disposed itself
   (`ctx.fiber.dispose()`), so the entry is marked `disabled: true` and the change is committed
   to its tree (DSH `internal/plugin`, cases 2–8), which the file-backed tree persists. The
   discriminators differ from DSH's because the kernel has no `registry.has(callback)` and the
   fiber does not expose whether it is being unloaded: the loader clears its `entry.fiber`
   before it disposes a fiber itself, and a tree's hosting fiber is `Unloading` while its child
   entries go, so those cases are recognized from the entry's own state. A `Loader` created with
   `New` and never provided as a service does not install the observer.
10. **Synchronous.** Activation happens inside `ctx.Plugin`; there is no
    `await()`/`getTasks()` (use the kernel's `WhenIdle`).
11. **`createRequire(...).resolve(specifier)` (Go-only, `packages.go`).** Node
    resolution is replaced by a registry: a ported package that ships files a
    `!!js` expression locates calls `RegisterPackageRoot(name, root)`, and
    `DefaultEnv().Resolve` maps `'<name>/<subpath>'` to `<root>/<subpath>`.
    Only that form is implemented — no `main`/`exports` lookup for a bare
    name, no `node_modules` walking, and `parent` is unused (relative
    specifiers are refused, not resolved against it). `..` segments,
    absolute subpaths, symlinks anywhere under the root and non-regular
    files are all refused, so an expression cannot read outside a
    registered package. `!!js` expressions the environment cannot evaluate
    fail with `*ExprError`; a resolution miss is `Cannot find module
    '<specifier>'`, and a registered root that fails to materialize adds
    its error as the cause.
12. **Test/spec note.** `scripts/loader-config-diff.spec.ts`,
    `loader-volatile-update.spec.ts` and `cordis-entry-commit.spec.ts` are
    translated in `config_diff_test.go`, `volatile_test.go` and
    `commit_test.go`. The cases that need the HMR config watcher, a real
    profile boot (`reconcileProfilePatches`) or a `noSave` fiber save that DSH
    persists through `internal/commit` are covered by the equivalent Go paths
    (direct `Include.Refresh`, `Entry.SaveConfig`); the `undefined` vs `null`
    array case is JS-only (deviation 3).