status: done

# PARITY — packages/subprocess/subprocess

DSH: `packages/subprocess/subprocess` (`@deepseek-ai/dsh-subprocess` v0.2.3-alpha.3). Service seam only; no Loader row.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Key`, `Runtime`, `ScrubbedParentEnv`) |
| `src/types.ts` | `types.go` |
| `src/error.ts` | `error.go`, `errno.go` |
| `src/control.ts` | `control.go` |
| `tests/*.spec.ts` | `subprocess_test.go` |

## Deviations

1. `CollectedOutput.readFrom(offset)` is `OutputReader.ReadFromByte(offset)` (go vet's stdmethods
   check reserves `ReadFrom(io.Reader)`).
2. Discriminated unions (`stdin`, `stdout`/`stderr` modes) are tagged structs (`StdinMode`, `OutputMode`);
   env tombstones (`undefined`) are `nil` in `map[string]*string`. `AbortSignal` is a `context.Context`.
3. Promises are `Done()` / `Settled()`; Node streams are `io.Reader`/`io.WriteCloser`.
4. `tests/egress.spec.ts` (static import-graph lint) is not ported.
5. `ScrubbedParentEnv` also drops every `ZEOKEEL_*` name, not only DSH's `DSH_*`
   (case-insensitive). DSH has no `ZEOKEEL_*`; the rename is HANDOFF §7 D15, and
   harness-managed facts must not leak into sandboxed children either way
   (AUDIT-2026-12-03 #12). Covered by
   `TestScrubbedParentEnvDropsZeokeelNamesToo`.
