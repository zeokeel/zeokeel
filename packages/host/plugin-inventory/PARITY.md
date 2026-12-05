status: done

# PARITY — packages/host/plugin-inventory

DSH: `packages/host/plugin-inventory` (`@deepseek-ai/dsh-host-plugin-inventory` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-host-plugin-inventory` → `*Plugin{}` (plugin name `PluginInventoryGateway`,
inject `loader`). Service `pluginInventory` (`Key`, `*PluginInventoryGateway`), Remote namespace
`pluginInventory`, one direct method `list`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` — `Plugin`, `PluginInventoryGateway` (`List`), `ReadPluginInventory`, `readEntries`, `failureText`, `readAgentPresets`, phase/enablement mapping |
| `src/types.ts` | `types.go` — `PluginInventoryEntry`, `AgentPresetPluginRow`, `AgentPresetPluginGroup`, `PluginInventorySnapshot`, `Meta` |
| `tests/inventory.spec.ts` (source-plugin cases) | `index_test.go` — one-direct-method descriptor, current non-group entries re-read from the Loader, failed-fiber diagnostics and recovery, `managementAvailable`, composed preset rows |
| `tests/inventory.spec.ts` (metadata cases) | `meta_test.go` — display metadata through the profile's `pluginPackages` service |
| — | `e2e_test.go` (real Gateway over `/api/remote.mux`) |

## Go API

`ReadPluginInventory(ctx cordis.Context) PluginInventorySnapshot` is the exported projection (DSH's
`readPluginInventory`); `(*PluginInventoryGateway).List()` is the Remote body. The snapshot keeps DSH's
build order (`entries`, `agentPresets`, `managementAvailable`) and each entry's field order
(`entryId`, `moduleName`, `enabled`, `fiberPhase`, `diagnostic`, `meta`).

## Deviations

1. **Awaiting a failed fiber is a synchronous read.** DSH's `list` is `async` because it awaits a failed
   root fiber to read its diagnostic (`(await fiber.await()).message`) and because the preset roster's
   `compositionInventory()` is async. In Go the kernel keeps the activation error on the entry
   (`Entry.ActivationError()`), so the diagnostic is read without awaiting anything, and
   `CompositionInventory()` is synchronous; the Remote method stays a plain unary answer.
2. **`meta` comes from the optional `pluginPackages` service.** DSH reads display metadata through
   `ctx.get('pluginPackages')?.metaOf(name, baseUrl)`; Go reads the same optional service
   (`appboot.PluginPackagesKey`) and resolves it from the declaring tree's base URL — `entry.parent.tree`
   for an entry, the Loader's base for preset rows (DSH uses the inventory plugin's own `ctx.baseUrl`;
   one tree per host makes the two the same address). A build without the service omits `meta`, exactly
   the shape DSH produces without it (the client falls back to technical names). The package selection
   and file layout behind `metaOf` are app-boot's (see its PARITY deviations 8/11).
   `meta.title`/`meta.description` are `*LocalizedText` with `omitempty`, so a package that declared
   neither omits the key exactly as DSH's optional schema documents (consumers keep their
   technical-name fallback); the same shape is used by `pluginManager`'s `Meta`.
3. **`managementAvailable` is a name-based service lookup.** DSH tests `ctx.get('pluginManager')`;
   Go reads the untyped service named `pluginManager` (`Context.GetNamed`), so this package does not
   import the manager package (which would close an import cycle: DSH's manager imports this package's
   `readPluginInventory`).
4. **Preset fiber states come from the registry's own enum.** `agent-preset-registry` publishes
   `FiberState` (DSH's numbering) on composition rows; `fiberStateOf` maps it back to the kernel state so
   this package keeps one phase table.

## 未移植

无。

## 未移植（非宿主行为）

无（`src/client/**` 属前端产物；`locale/*.json` 由 DSH 前端包直接内嵌）。

## 测试

`go test -tags purego -count=1 -p 1 ./packages/host/plugin-inventory/` → ok（9 个用例：`index_test.go`
的 source-plugin 用例与 Gateway e2e、`meta_test.go` 的三条元数据用例——disabled 条目读本地标题/描述/图标
不执行插件、preset 行按 profile base 解析（未导出 locale 的子路径没有 `meta`）、没有 `pluginPackages`
服务时省略 `meta`）。