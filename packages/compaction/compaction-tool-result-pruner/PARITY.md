status: done

# PARITY — packages/compaction/compaction-tool-result-pruner

DSH: `packages/compaction/compaction-tool-result-pruner`
(`@deepseek-ai/dsh-compaction-tool-result-pruner` v0.2.3-alpha.3). Loader row → `&Plugin{}`
(name `compaction-tool-result-pruner`, inject `tokenMeter`). Service key `toolResultPruner`
(`Key`, `*ToolResultPruner`) with `MeasureContent`, `PruneContent` and `PruneSession`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `src/config.ts` | `config.go` (`PruneMarker`, `Defaults`, `CodePointLength`, `ResolveConfig`, `CheckConfigKeys`) |
| `src/types.ts` | `types.go` |
| `tests/tool-result-pruner.spec.ts` | `tool_result_pruner_test.go` |
| `tests/loader-composition.spec.ts` | not ported (see 未移植（非宿主行为）) |

## Deviations

1. `ResolvedConfig` is a plain value struct; DSH's `deepFreeze(structuredClone(...))` has no Go
   counterpart (the config is copied by value and never shared).
2. `ToolResultPruneConfig` carries `*int` fields, so the plugin validates the raw key set
   separately (`CheckConfigKeys`) — a typed Go struct cannot observe unknown keys.
3. The replacement payload is the original `sf.Value` object cloned with only its `message`
   member replaced (the message is re-parsed into the ordered JSON value), so every other
   member (`isError`, `error`, `meta`, unknown future fields) keeps its value *and its
   position*.
4. `shadowedTokenCount` is `float64` in `compaction.PruneData` (DSH number); the value is the
   shared estimator's integer price.

## 未移植（非宿主行为）

- `tests/loader-composition.spec.ts` asserts Loader row wiring (`name`, `inject`, `Config`
  schema presence) through the Cordis ESM loader; `registry.Register`, `Inject()` and
  `ConfigSchema()` provide the same facts in Go and are covered by the plugin's compile-time
  registration plus `tools/dshinv`.
