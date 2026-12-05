status: done

# PARITY — packages/core/session

DSH: `packages/core/session` (`@deepseek-ai/dsh-session` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` (registry row `@deepseek-ai/dsh-session`) |
| `src/index.ts` | `index.go` (Session, SessionStore, event helpers) + `plugin.go` (service plugin, lifecycle events, `session` typert lookup) |
| `src/types.ts` | `types.go` |
| `src/known-event-types.ts` | `known_event_types.go` |
| `src/seq-ranges.ts` | `seq_ranges.go` |
| `src/surface.ts` | `surface.go` |
| `src/validation.ts` | `validation.go` (+ `json_values.go`, Go-only JS value checks) |
| `src/request-header.ts` | `request_header.go` |
| `src/tool-history.ts` | `tool_history.go` |
| `src/repair.ts` | `repair.go` |
| `src/fork.ts` | `fork.go` |
| `src/fork-error.ts` | `fork_error.go` |
| `src/preparation.ts` | `preparation.go` |
| `tests/seq-ranges.spec.ts` | `seq_ranges_test.go` |
| `tests/session-log.spec.ts` | `session_log_test.go` |
| `tests/repair.spec.ts` | `repair_test.go` |
| `tests/session.spec.ts` (validation cases), `developer-header.spec.ts`, `message-projections.spec.ts` | `session_validation_spec_test.go` (pre-provider headers and assistant messages on seed, assistant settlement fields without stream replay, request-header lifecycle markers, the ten event-specific malformed message shapes); `surface_projection_spec_test.go` (same-batch tool-addition binding, non-earlier batch reference without a committed prefix, older binding through compound change/replacement/restore/fork, non-header references, missing or ambiguous tool names, inline/unnamed definitions, incomplete referenced definitions, imported events and full-log folds, loaded-window projection, uncommitted candidate) |
| `tests/session.spec.ts`, `fork.spec.ts`, `plugin-records.spec.ts`, `preparation.spec.ts`, `scoped.spec.ts`, `request-header.spec.ts`, `tool-history.spec.ts` | `session_test.go`, `session_spec_test.go` (selected cases); `store_lifecycle_test.go` (SessionStore ownership detach on creating-fiber disposal, and the `session/created` rollback permutation) |
| `tests/surface.spec.ts`, `derived-cache.spec.ts`, `message-projections.spec.ts`, `developer-header.spec.ts` | `surface_test.go` (selected cases) |
| `tests/append.spec.ts` | `append_test.go` (all 14 cases; two JS-only cases below) |
| `tests/canonical-envelopes.spec.ts` | `canonical_envelopes_test.go` (every envelope-invalid, section-attribution, surface-metadata, adoption and cache case) |
| `tests/json.spec.ts` | `json_values_test.go` (the portable lossless-JSON domain); JS value semantics live in `session-format` |
| `tests/properties.spec.ts` | `properties_test.go` (the same six invariants over a deterministic pseudo-random corpus) |
| `tests/sequence-types.spec.ts` | `sequence_types_test.go` (all cases; `-0` is asserted on the value layer) |
| `tests/store-membership.spec.ts` | `store_membership_test.go` (all non-getter cases) |
| `tests/typert.spec.ts` | `e2e_test.go` (lookup through the gateway, `internal/gatewaytest`) |
| `tests/surface.spec.ts` (windowed folds, marker rules, replace splices, snapshot isolation, system/developer nodes, generations) | `surface_spec_test.go` (a nonzero-base window folds and validates tool-result rewrites and refuses a range below the window head; a fold result is detached while the incremental state keeps no replacement history; the mandatory-marker and sourceEventSeqs shape refusals; a refused candidate leaves log, surface identity and generations untouched; ordered sequence lists, empty surfaces and seeded replays; single/range/mid-list splices; the three range errors; caller mutation of `sourceEventSeqs` and the replace op is isolated; the surface derivation paths; system-node projection, protection of node 0, later-node rewrites, batch isolation and ordering; developer admission and retention through restore; the replace-generation getter folding a pending delta) |
| `tests/session.spec.ts` (portable seed/append cases) | `session_seed_spec_test.go` (the surface-marker runtime guard on append, dense arrays with nested objects, seed contiguity/marker/surface-metadata refusals and a well-formed seed's live cut, surface-metadata shape refusals at append, `EventAt` plus half-open snapshot ranges that do not grow, a detached supplied header, and the fixed-envelope field rules with `ignorable: true`) |

## Why every remaining case is a non-port

Every host behaviour is implemented and every portable `it` case now has a Go
test. What remains in the DSH spec suite is either unportable JavaScript value
semantics (below) or lives in the owning package:

**Not expressible in Go (JavaScript value/reference semantics).**

- `session.spec.ts`: the seed/append **getter/proxy/foreign-realm** cases, the
  **null-prototype / forged-prototype** records, the `deepFreeze` /
  identity-caching cases, and the "stable readonly surface view" identity case
  (`Go` values have no getters, prototypes, or frozen identity; deviation 1).
  The behaviour they guard — one read per access, detached snapshots, no shared
  mutation — is covered by `json_values_test.go`, `properties_test.go` and
  `canonical_envelopes_test.go`.
- `session.spec.ts` "rejects an exotic, non-JSON, or mismatched supplied
  header": the exotic-class and `BigInt` members have no Go counterpart because
  `SessionHeader` is a typed struct (deviation 2). The portable half — a header
  whose `id` does not match, invalid scalars, `seedLength` — is covered by
  `TestSessionSpecRejectsInvalidHeaderScalars` /
  `TestSessionSpecRejectsInvalidEnvelopeFields`.
- `surface.spec.ts` `sourceEventSeqs is snapshot so caller mutation does not
  affect logged event` / `surfaceOp primitives are not cloned`: Go copies the
  value on append, so there is no shared object to mutate.

**Covered elsewhere (the assertion lives in the owning package).**

- `gen-persistence-catalog.spec.ts` (27 cases) tests DSH's TypeScript code
  generator. The Go `KnownSessionEventTypes` is instead compared against the
  generated v4 schema (`session-format/v4events/known_event_types_test.go`).
- `*.type-test.ts` TypeScript type assertions: compile-time only.

**Not expressible in Go (the seed/append object-identity cases).**

- `session.spec.ts` "reads each seed array entry once", "reads a nested
  seed-data getter once", "reads a nested append-data getter once", "rejects
  exotic seed metadata before cloning can erase its prototype", "rejects an
  exotic seed event shell before spreading erases its prototype", "accepts a
  null-prototype seed event shell", "deep-freezes seeded and appended event
  snapshots", "adopts exclusively owned messages in place", "adopts a system
  message by freezing its message", "rejects non-JSON-serializable event data
  at the source (incl. sparse arrays)" and the header/`surfaceOp` variants of
  the same idea: Go values come from the lossless-JSON domain, so there are no
  accessors to read twice, no prototypes to forge and no object identity to
  freeze. `session_seed_spec_test.go` asserts the portable half (dense arrays
  accepted, each refusal that survives as JSON, detached header, stable
  snapshot ranges); `json_values_test.go` covers the value-layer aliasing rules.

## Deviations

1. `SessionEvent.Data` is an order-preserving lossless JSON value (`sf.Value`);
   typed payload structs (`TurnStartData`, `ToolCallData`, ...) decode through
   `DecodeData`. A decoded event keeps its original envelope so re-encoding is
   byte-exact. Go has no deep freeze: committed events are shared and must not be
   mutated (`SeedSharedFrozen` marks that contract).
2. `SessionHeader` is a typed struct; unknown header members are dropped.
3. `session/created` is a bail dispatch: a listener returning an error vetoes
   creation (DSH: a synchronous throw). Kernel-contained listener panics do not veto.
4. Listener snapshots are taken per emit, not before the append pushes; a batch
   publishes `session/event` once per member (`CurrentBatchPublication` names it).
5. `session/flush` hands listeners a `*FlushCall` collector through `OnFlush`;
   participants run in parallel and the first failure in registration order wins.
   Every `OnFlush` listener participates (DSH lets a listener return `undefined`).
6. Surface getters panic when a projection they depend on was removed (DSH throws).
7. Go-only concurrency: appends are serialized per session; an observer appending
   from inside a publication is refused with DSH's reentrancy error (detected by
   goroutine id).
8. **`RequestHeader` returns a detached value copy.** DSH hands out one frozen
   header object per log state; Go re-reads the fold and returns a copy, so a
   caller can never mutate the cache and identity comparison is unavailable
   (`canonical_envelopes_test.go` asserts the content instead).
9. **Empty batch members.** `AppendBatch` refuses an empty (`Type == ""`)
   member with DSH's `session batch has an empty member at index N`.
10. The `agent` typert lookup is declared by DSH `packages/core/agent`
   (`types.ts`/`index.ts`), not by dsh-session, so it is not declared here;
   `terminal-controller` and `file-upload` keep their declarations until
   core/agent is ported. dsh-session declares only the `session` lookup
   (`Resource: "session"`, wire `sessionId`), registered under `inject: ['typert']`.
11. **Pre-commit veto (`AddAppendVeto`, `append_veto.go`).** DSH validates a
   candidate `session/event` through the cordis `internal/dispatch` hook before
   it enters the log, and a throwing listener refuses the append
   (`session.spec.ts` "runs internal dispatch validation on one frozen candidate
   before commit and resets after a veto", `append.spec.ts` "rejects the entire
   group when dispatch validation vetoes its last event"). The Go kernel's
   dispatch hook is observe-only and `session/event` publishes after the commit,
   so the same point is a veto list on the Session: after surface validation,
   before the log changes, with no Session lock held. A refusal leaves the log
   and the pending surface plan untouched and the error reaches the append
   caller; a batch is refused as a whole. Registration changes during an append
   take effect on the next append, matching DSH's per-publication listener
   snapshot. `append_veto_test.go` ports the four DSH cases plus the disposer
   contract. First consumer: the `terminal-bash` sandbox-mode fence
   (`packages/terminal/terminal-bash/fence.go`).
