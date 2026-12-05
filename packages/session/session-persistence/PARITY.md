status: done

# PARITY — packages/session/session-persistence

DSH: `packages/session/session-persistence` (`@deepseek-ai/dsh-session-persistence` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` (pure library, no Loader row) |
| `src/index.ts` | `index.go` (`SessionPersistence` interface, service key `sessionPersistence`, snapshot/options/inspection types) |
| `src/handle.ts` | `handle.go` |
| `src/revision.ts` | `revision.go` |
| `src/errors.ts` | `errors.go` |
| `src/storage-contract.ts` | `storage_contract.go` |
| `tests/contract.ts` | `persistencetest/contract.go` (`RunPersistenceContract`, `Meta`, `OneTurnLog`, `SecondTurn`, `Events`, `EqualEvents`) |
| `tests/storage-contract.spec.ts` | `storage_contract_test.go` |
| `tests/live-write-contract.ts` | not ported as a reusable suite; the JSONL backend tests live routing directly (`TestLiveRoutingThroughSessionStore`) |

## Deviations

1. The abstract `Service` class is a Go interface provided under
   `cordis.NewServiceKey[SessionPersistence]("sessionPersistence")`; DSH's
   per-instance `identity` symbol is the interface value itself.
2. `AbortSignal` options become a leading `context.Context`.
3. `SessionHandle.Read(ctx, offset, length)` takes explicit arguments; `ReadAll`
   (2^53−1) is DSH's default length. `Symbol.asyncDispose` is `Close`.
4. `Flush` failures across handles are joined into one error (DSH `AggregateError`).
5. `MaterializeCreateHeader` works on the typed header: only `createdAt` needs
   checking (the remaining JSON-ness is guaranteed by the type).
6. A corruption cause is rendered as JS `String(error)` (`Error: <message>`).
7. `releasedV1OneTurnLog` from `tests/contract.ts` is not ported (only the
   sqlite backend's migration tests use it).
