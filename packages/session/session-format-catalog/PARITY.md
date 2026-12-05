status: done

# PARITY — packages/session/session-format-catalog

DSH: `packages/session/session-format-catalog` (`@deepseek-ai/dsh-session-format-catalog` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/index.ts` | `index.go` |
| `src/generated.ts` | `generated.go` (DSH generates this file; the Go version is written by hand) |
| `src/children.ts` | `children.go` |
| `src/historical.ts` | `historical.go` |
| `src/current.ts` | `current.go` |
| `src/message-projections.ts` | `message_projections.go` |
| `tests/catalog.spec.ts` | `catalog_test.go` (+ `helpers_test.go`) |
| `tests/children.spec.ts` | `children_test.go` |
| `tests/current.spec.ts` | `current_test.go` |
| `tests/developer-history.spec.ts` | `developer_history_test.go` |
| `tests/preset-migration.spec.ts` | `preset_migration_test.go` |
| — | `migration_e2e_test.go` (Go-only v0→v4 end-to-end test; see `testdata/ORIGIN.md`) |
| — | `interop_test.go` (Go-only live parity with the published DSH libs) |

## Current message projections

`CurrentSessionMessageProjections` is `[imageOffloadProjection]`, exactly like DSH's
`currentSessionMessageProjections`: the `image/offload` interpreter from
`@deepseek-ai/dsh-compaction-image-offload/projection` is installed, so the installed current
artifact validation (below) interprets durable image-offload decisions. DSH imports the
projection through a subpath; Go has one package per DSH package, so the import names the
whole owner (it pulls no plugin code).

`TestCatalogSuppliesEveryCurrentMessageInterpreter` closes the loop both ways: the installed
interpreter types must equal `session.MessageProjectionEventTypes`, and an `image/offload`
target that names an image the message does not have is refused with `image index 0 does not
exist`.

## Installed validation

`SessionFormatVersion` aliases `session.SessionFormatVersion` (dsh-session
`SESSION_FORMAT_VERSION`); `KNOWN_SESSION_EVENT_TYPES` is `session.KnownSessionEventTypes`.
`ValidateSessionLog` is installed with `session.ValidateSessionLogValues` (dsh-session
`validateSessionLog`, detached event state, `CurrentSessionMessageProjections`);
`current_test.go` also runs it over every DSH golden `*.current.v4.jsonl`, and the interop
test over every Go-written v4 log.

## Bidirectional evidence (`interop_test.go`)

`tools/dshgolden/session-format-edges.mjs` runs only the published DSH v0.2.3-alpha.3 libs.
For each frozen released-v0 session fixture (6 files under `testdata/v0/`), Go cleans the
fixture the way `readFixture` does (`{{cwd}}` restored, `{{tools}}` expanded, projected
`seq`/`time` filled in) and writes that physical log to a temp file:

- **Go writes == DSH writes**: `v0-to-v4-write` migrates the same log through the published
  `createSessionFormatCatalogWithChildren([])` and encodes the current-version rows; the bytes
  are identical to this port's (which already matched the DSH-produced
  `testdata/golden/*.current.v4.jsonl`).
- **Go writes, DSH reads**: `v0-to-v4-read` restores the Go bytes through the installed
  catalog and validates them with `validateSessionLog`.

Node and the published packages are required; a missing one fails under
`ZEOKEEL_REQUIRE_INTEROP` and skips otherwise.

## Deviations

1. `sessionFormatCatalogOptions` is an `sf.CatalogOptions` value. Catalogs are built by `mustCatalog`, which panics on an invalid static assembly, as DSH throws at module load. `CreateSessionFormatCatalogWithChildren` returns `(sf.Catalog, error)`.
2. `children.go` uses pointer equality (`edge == SessionFormatV3ToV4`) to find the edge to replace. This matches DSH's reference `===`.
3. The installed-validator errors are plain Go errors with DSH's message.
4. `developer-history.spec` "stores only the activated name in each addition" is a TypeScript
   type-level assertion (`expectTypeOf`); `v4events.ToolAdditionBlock` carries only `toolName`,
   so there is nothing to assert at runtime.