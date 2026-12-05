status: done

# PARITY — packages/interaction/permission-presets

DSH: `packages/interaction/permission-presets` (`@deepseek-ai/dsh-permission-presets` v0.2.3-alpha.3).
Loader row → `&Plugin{}` (inject `shell`, `approval`, `sessions`, `agents`, `sessionProjections`;
optional `settings`, `commands`), service `permissionPresets` (`Key`, `*PermissionPresetService`).
Remote methods: `permissionPresets/catalog`, `permissionPresets/set`. Session projection
`permissions` (state version 2, wire view `{currentValue}`), event `permission/preset`, emit
`permission-presets/catalog-changed`, command `/permission`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`PermissionPresetService`: `Names/Catalog/SetPreset/RegisterAuto/DefaultPreset/Current/Resolve/OptionOf/Set`, `ConfigSchema`, projection unit, `/permission`, `Plugin`) |
| `src/types.ts` | `types.go` |
| `src/client.ts` | — (type re-export) |
| `tests/permission-presets.spec.ts` | `permission_presets_test.go` |
| `tests/projection.spec.ts` | `permission_presets_test.go` (`TestProjectionView`, `TestPermissionCommand`, catalog-changed in `TestAutoIsEffectScoped`) |
| `tests/resources.host.spec.ts`, `tests/initialization.spec.ts` | — (see 4) |

## Deviations

1. **Preset table order — done (D12, 2026-12-05).** DSH orders presets by the table's
   JavaScript own-key order (`Object.keys(this.presets)`). The custom permissiveness sort is gone:
   `presetTableOrder` reads the order from the config, which the Loader now hands over as an
   ordered `session-format` object that keeps the YAML member order (the raw config of the fiber is
   used because the kernel validates a copy before activation). Two fallbacks remain, both
   documented rather than heuristic: a config whose table is a plain Go map (no order at all)
   falls back to the declaration order of the schema default — the object literal DSH's `Config`
   declares — and names that literal does not cover follow in `session-format`'s canonical key
   order. The schema default is itself an ordered object for that reason.
   Evidence: `TestAdvertisesTableAndResolves`, `TestFoldBreaksBundleTies` (a `workspace-write,
   agentish, danger-full-access` table keeps that order and folds a bundle tie to `agentish`),
   `TestCatalogEndToEnd`, `TestPermissionCommand`, plus `third_party/include`'s
   `TestGoldenBaseWebApp` for the shipped table's order.
2. `RegisterAuto(owner, admit)` takes the caller Context explicitly (DSH binds `this.ctx` to the
   caller through the service proxy) and returns its `*cordis.Disposer`; `admit` returns an error
   (a panic is converted).
3. Fallible operations return `error` instead of throwing; messages are verbatim. `SetPreset`
   failures are `*RemoteError` `gateway/bad-request` with the cause attached.
4. The `set` method's Session resource is named by the session controller's resolver in DSH; this
   package declares no reader of its own (same as DSH). The resolver tests and the
   activation-race test (`initialization.spec.ts`, a JS microtask ordering) are not ported.
5. `agent/created` is registered with the kernel's prepend flag through `OnAsyncWith`; scope
   filtering mirrors `coreagent.OnSerial`.
6. The approval stand-in with no policy (`approvalDefault: undefined`) is not reachable in Go: the
   real `user-approval` row defaults its schema to `ask`, which is what DSH's fallback yields.
7. DSH's settings page exclusion is `dshsettings.ConfigurePresentation({auto: false})`.
