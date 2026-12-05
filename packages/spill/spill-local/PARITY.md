status: done

# PARITY — packages/spill/spill-local

DSH: `packages/spill/spill-local` (`@deepseek-ai/dsh-spill-local` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-spill-local` (base bundle) → `&Plugin{}`, providing `spill.Key` (`spillStore`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`LocalSpillStore`, `Plugin`, `Config`) |
| `src/store.ts` | `store.go` (`PrivateRoot`, `EncodeSegment`, `SessionDir`, `SaveTextFile`) |
| `src/cleanup.ts` | `cleanup.go`, `cleanup_unix.go`, `cleanup_windows.go` (`SweepSpillRoots`, `DiscoverDefaultRoots`, `GatherSweepRoots`) |
| `tests/spill-local.spec.ts`, `tests/loader-composition.spec.ts` | `spill_local_test.go` |

## Deviations

1. `privateRoot` uses a Go `mkdtemp` that produces Node's `dsh-spill-XXXXXX` (6 alphanumerics) shape,
   so DSH and ZeoKeel discover each other's prior roots.
2. Warning texts embed Go error strings where DSH embeds `String(error)` (Node `Error: CODE: …`).
3. The DSH test seams `protected gatherRoots()` / `defaultRootsBase()` are the fields
   `GatherRoots` / `DefaultRootsBase`, set through `Plugin.Prepare`.
4. `mtimeMs` is truncated to whole milliseconds (ordering against the integer cutoff is unchanged).
5. Windows: ownership/mode checks pass and identity is the lower-cased path, as in DSH.
