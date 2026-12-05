status: done

# PARITY — packages/preset/agent-preset-registry

DSH: `packages/preset/agent-preset-registry` (`@deepseek-ai/dsh-agent-preset-registry` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-agent-preset-registry` → `&Plugin{}` (name `agent-preset-registry`, inject
`loader`, `sessionProjections`, `agents`; Config `{default?: string, selectedDefault: string (volatile)}`).
Service `agentPresets` (`Key`, `*AgentPresetRegistry`). Remote methods `agentPresets/list`, `agentPresets/read`
(`agentPreset`), `agentPresets/select` (`agentId` lookup, `agentPreset`). Session projection `agentPreset`;
Cordis event `agent-preset/selected(sessionId, agentPreset)`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`AgentPresetRegistry`, `Plugin`, Remote methods) |
| `src/types.ts` | `types.go` |
| `src/preset.ts` | `preset.go` (`AgentPreset`, `Config`, `ConfigSchema`) |
| `src/definition.ts` | `definition.go` (`PresetDefinition`, `EntryListProblem`) |
| `src/composition-inventory.ts` | `composition_inventory.go` |
| `src/mount.ts` | `mount.go` (`MountPreset`, `AuditRows`, `PresetMount`) |
| `src/session.ts` | `session.go` (`AgentPresetProjectionDefinition`) |
| `src/display.ts` | `display.go` (`PresetDisplayTextFor`, `IsBuiltInPreset`) |
| `stringifyEntryYaml` (cordis-plugin-include) | `yaml.go` (Go-only, over `internal/eemeliyaml`) |
| `tests/registry.spec.ts`, `tests/harness.ts` | `registry_test.go` |
| `tests/tool-executors.spec.ts` | `tool_executors_test.go` (scoped root registries per preset revision, one-root rule, preset switching, and the `cordis.yml` PTC root with/without a runtime) |
| `tests/mount.spec.ts`, `composition-inventory.spec.ts`, `display.spec.ts`, `session.spec.ts` | `mount_test.go` (incl. the profile-compatibility and bundle-selection mounts) |
| — | `remote_test.go` (Gateway e2e); `apps/cli/web_agent_presets_test.go` (web profile vs. the DSH trace) |

## Go API

`Register(owner, PresetDefinition) (unregister, error)`, `List`, `RemoteExportList`, `Resolve(id)`,
`ReadDocument(id)`, `Mount(agentCtx, id)`, `ComposeFrom(child, parent) (id, ok, error)`, `ComposedPreset(ctx)`,
`ServiceFor(agentCtx, name)`, `Recompose(ctx, id)`, `Select(agent, id)`, `AcquireScope(id) *ScopeLease`,
`CompositionInventory`, `InspectCompositions` / `InspectCompositionsFor(ctx)`, `PresetForSession(s)`,
`DefaultID() (string, bool)`, `NotPortedRows()` / `PendingPortRows()` (Go-only copies of the skip lists).
An empty id means "the default" (DSH `undefined`).

## Deviations

1. **Unresolved rows (HANDOFF §7 D2).** A row that never started breaks its preset, exactly as DSH's
   `auditRows` reports a row without a fiber. Two hardcoded lists are the only exception, both recorded
   deviations: `notPortedRows` (the `@deepseek-ai/dsh-experimental-plugin-market-bundle` layer, whose package is
   patch data rather than a Loader row; `@deepseek-ai/dsh-plugin-market` and `@deepseek-ai/dsh-cordis-host-runner`
   now resolve — the market per the D4 revision, the runner per D5) and `pendingPortRows` (the shipped presets' rows for plugins a later wave ports; the table is
   in `packages/preset/agent-preset/PARITY.md`). `TestAgentPresetSkipListsDoNotRot` in `apps/cli` fails
   when a listed name starts resolving, so neither list can hide a plugin that is already wired. Rows
   whose `!!js` expression the Loader environment cannot evaluate break the preset as in DSH. The shipped
   presets' `createRequire(baseUrl).resolve('@deepseek-ai/dsh-agent-preset/package.json')` resolves to the
   embedded, materialized agent-preset package (see `packages/preset/agent-preset/PARITY.md`).
2. **Service enumeration.** The kernel has no service-store walk, so a mount observes `internal/service` for
   fibers inside its subtree: a provision whose value the Loader (root-realm) context resolves to is a leak;
   `ServiceFor` reads the recorded provisions. Leaked names sort with ICU root collation.
3. **Detached trees.** `loader.NewDetachedTree` (added) is DSH `PresetTree`: ids are prefixed with the
   registry row's id, but the row does not adopt the tree, so the Loader's entry listing never shows preset rows.
   `EntryTree.commit` does not exist in the Go loader, so the "runtime changes are not persisted" half is moot.
4. **Synchronous activation.** `Register` mounts before returning; `record.ready` is a channel. The Host-settle
   wait before reporting pending rows is `ctx.WhenIdle()`. Selections for one Agent run in arrival order, as
   DSH's promise chain does.
5. **Failure details** use the plugin's raw activation error (`Entry.ActivationError`, added) because the kernel's
   fiber error keeps only `plugin failed: <text>`. An `Unwrap() []error` error is DSH's AggregateError; a plain
   `errors.Join` is rendered `multiple errors` with its members beneath.
6. **Profile compatibility admission.** `MountPreset` runs app-boot's
   `PrepareProfileEntries` (`prepareProfileEntries`) over the declared rows before the detached tree mounts,
   exactly where DSH calls it, with the tree's own base URL. A row whose declared dsh requirements conflict
   with this runtime therefore reaches the Loader already `disabled` and its module never activates; a row
   without a profile context or without a resolvable manifest is left to the Loader's own diagnosis. The
   admission reports DSH's stderr lines (tests in this package let them through, as DSH's spec spies on
   stderr).
7. **`readDocument` YAML.** Go maps keep no key order: entry keys are written `id, name, group, disabled, isolate,
   intercept, inject, config`, then the rest sorted; nested config keys are sorted. Include's options are honoured
   (`singleQuote: true`, `lineWidth: -1`, `!!js` scalars unquoted) via small `eemeliyaml.Ctx` additions.
8. **Volatile `selectedDefault`** is read through `cosmokit.Volatile`; live edits are the settings layer's job.
9. The declarations are deep-cloned before mounting (the Go Loader writes generated ids into its options).
10. **`agentPresets/list` 的 `order`**：`remoteExportList` 在 DSH 里是 `{...row, isDefault}`，而 `list()`
    在声明了 `order` 时展开它（`lib/index.js` 的 `list()`/`remoteExportList`），所以线上确实会带 `order`。
    TypeScript 的 `AgentPresetRow` 没有命名 `order`，因此 Typert 描述符的 zod 里看不到它——但那份 schema 是
    `additionalProperties: true`，多这个键合法。Go 的 `AgentPresetRow.Order`（`omitempty`，与原实现同条件）
    保留，`wireaudit` 因此留一条提示项，属描述符欠近似而非线格式差异。

## 未移植

无。

## 未移植（非宿主行为 / 测试机制）

- **DSH 的 `liveConfig` 夹具**（`packages/settings/settings/tests/live-config.ts`）是 settings 包的测试辅助；
  这里把同一行为压到真正的 Loader 入口上：`TestSavedDefaultWinsOverDeploymentDefaultAndTracksLiveEdits`
  用 `EntryTree.Update` 写 `config.selectedDefault`，断言 `DefaultID()` 随之变化、删掉该键后回落到部署默认值。
  已对齐（DSH `resolves the saved default over the deployment default, and drops a removed override`）。
- **同一更新里携带 schema 之外的退役键时的 volatile 提交**：DSH 的
  `ignores a retired modeSelectionEnabled field in the user patch` 先写入 `selectedDefault`、再连同退役键一起
  更新，仍然读到新选中的默认值。Go 侧实测：`EntryTree.Update` 带着 `modeSelectionEnabled` 时既不提交
  volatile 也不重启入口，`DefaultID()` 保持旧值（原始 config 已带上新值）。这是 **`third_party/loader` 的
  volatile 差异判定**（未知键让 `EqualExceptVolatile` 不成立），不是本包行为；本包行为（读 volatile 引用、
  退役键不读不改写）由上面两个用例覆盖，mount 时携带退役键的断言仍是 DSH 的原文。
- `tests/registry.spec.ts` 的其余用例都已逐条有 Go 版本（含 `entryListProblem` 六例、Host provider
  迟到、隔离服务、进程级泄漏、并发选择顺序）。DSH 用 `createScope` 做 Agent 作用域的用例改为真实
  Agent（`agents.Create` + `Setup` 挂载预设）：Go 里 Agent 的作用域键就是 Agent 本身，只有真实 Agent
  才能让 `tools.Execute({agent})` 解析到预设作用域里选的 root（`tool_executors_test.go` 的夹具）。

## 测试

`go test -tags purego -count=1 -p 1 ./packages/preset/agent-preset-registry/` → ok（49 个用例，新增
`tool_executors_test.go` 四条（PTC 一条含 runtime 有无两例）、`TestKeepsItsOwnInstanceOffGeneratedSettingsPages`、
`TestRetainsANewlyAcquiredGenerationWhileActivationIsInFlight`；registry/mount/composition-inventory/display/session 五份 spec 的用例：
registry/mount/composition-inventory/display/session 五份 spec 的用例，含新增的
`TestMountsAProfileDeniedRowDisabledAndActiveOnceExempted`（真实 `compatibility.json` 准入：未授权时行
disabled 且模块不激活，写入精确 `name@version` 豁免后 enabled）与
`TestMountsARowFromThePackageItsBundleSelects`（同一 preset 行：profile 自行 hoist 的不兼容副本被拒，
bundle 选中的副本被准入）；另有 Gateway e2e 的 `agentPresets/list|read|select`、YAML 方言与选择顺序）；
`-race`（CGO_ENABLED=1）→ ok。
