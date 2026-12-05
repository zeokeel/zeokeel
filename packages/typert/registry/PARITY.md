status: done

# PARITY — @deepseek-ai/dsh-typert-registry (DSH `packages/typert/registry`)

Loader row: `@deepseek-ai/dsh-typert-registry` (base bundle `typert`). Service: `typert`
(`registry.Key`, value `*TypertRegistry`).

| DSH file | Go file |
| --- | --- |
| `src/service.ts` | `service.go` |
| `src/types.ts` | `types.go` |
| `src/index.ts` | `package.go` |
| — | `declarations.go` (Go-only `DeclareLookup`/`DeclareContext`) |
| `tests/typert.spec.ts` | `registry_test.go` (lifecycle, descriptors, remotes, providers, observers, unload, declarations) and `service_spec_test.go` (schemas/packages, atomic batches, scope, provider stores, invocation matrix) |

## Deviations

1. **Instance per kernel root.** `Of(ctx)` returns the registry of `ctx.Registry()`; the plugin
   provides that same instance. Gateway and in-process code therefore share one registry whether
   or not the `typert` row is mounted, and it outlives a reload of the row (DSH: one instance per
   service lifetime, so `hasSeen` and retained lookup definitions reset on reload).
2. **Explicit owner.** DSH binds views to `this.ctx`; every registering method takes the owning
   `cordis.Context` (`Register(ctx, c)`, `Lookups().Register(ctx, key, p)`, …). Registrations are
   labelled effects with DSH's labels; duplicate checks repeat inside the effect under the lock,
   so concurrent duplicates still fail.
3. **`RegisterLocal`** (Go-only) registers descriptors without a package contribution (hand-written
   Go Remote methods have no generated reflection); same validation, messages and notifications.
4. **Schemas** are `protocol.Schema`; `ToJSONSchema` works for schemas that implement
   `JSONSchemaProjector`, else `ErrNoJSONSchema` (no Zod). Like DSH it projects fresh per call.
5. **Declarations** (`declarations.go`) stand in for the TS declaration merges that give each
   lookup/Context key its wire field; process-wide, like a type.
6. Error texts are DSH's, with Go `%q` quoting (identical for ordinary names). Observer panics are
   logged (`typert: <kind> observer for "<key>" failed`) and do not stop later observers.

## 未移植（非宿主行为）

- `src/client/**` and the `tests/typert.spec.ts` case that installs the registry through the Client
  entry — the browser bundle (`lib/client.browser.js`, `lib/client.node.js`) is shipped by DSH's
  npm package; the Host face is this package.
- Generated Zod schema factories and `z.toJSONSchema` projections — replaced by
  `protocol.Schema`/`JSONSchemaProjector` (deviation 4).