status: done

# PARITY — packages/settings/settings

DSH: `packages/settings/settings` (`@deepseek-ai/dsh-settings` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-settings` (base bundle id `settings`, `disabled: !!js "!ctx.get('profileContext')"`).
Service `settings` (`Key`, `*SettingsForms`), inject `configEditor`, `profileContext`. No Remote
methods (`api/settings-controller` owns the `settings/*` namespace).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`SettingsForms`: `Describe`, `Update`, `Replace`, `Mutate`, `Configure`, `Writable`, `DocumentPath`, `PrepareDocument`; `SettingsConflictError`) |
| `src/schema.ts` | `schema.go` (`PlainConfig`, `VolatileForm`, `ProjectForm`, `IsVolatilePath`) |
| `src/redact.ts` | `redact.go` (`RedactSecrets`) |
| `src/types.ts` | `types.go` (wire views, `EventDocumentUpdated`, `ViewOf`) |
| — | `presentation.go` (Go-only `ConfigurePresentation` helper for the `ctx.inject(['settings'], …configure…)` idiom) |
| `tests/schema.spec.ts` | `schema_test.go` |
| `tests/redact.spec.ts` | `redact_test.go` |
| `tests/configuration-fixture.ts` | `configuration_fixture_test.go` |
| `tests/configuration.spec.ts` | `configuration_test.go` (cases without `dsh-agent-default-model` / `dsh-hmr`) |
| `tests/configuration-inheritance.spec.ts` | — (exercises `configEditor.configuration()`; covered in config-editor) |
| `tests/editor-failures.spec.ts`, `tests/live-config.ts`, `tests/profile-composition.ts` | — (fs mocks / vitest helpers) |

## Deviations

1. **Values.** Configs are JSON-shaped Go values; `nil` is both `null` and `undefined`. A nil field is
   treated as absent by `ProjectForm` (schemastery leaves unset optional fields as nil keys), so an
   explicit `null` is not projected. `RedactSecrets` takes an explicit `defined` flag for `undefined`.
   Write inputs cannot carry `undefined` entries; Go integers are accepted and normalized to float64.
2. **Order.** Go maps have no insertion order: dict entries are redacted (and their secret slots
   listed) in sorted key order; JSON objects serialize with sorted keys.
3. **Schema source.** `entry.fiber.runtime.Config` is read by instantiating the row's factory
   (Loader builtins / registry, as config-editor does) and taking its `*schemastery.Schema`; it is
   cached per module name so revision stamps stay stable. `new z(schema.toJSON())` is
   `(*Schema).Clone()`.
4. **`effectiveConfig`.** The Go fiber keeps the raw config, so the effective value is the entry's
   raw config interpolated and resolved by the schema again (no config hooks).
5. **Asynchrony.** `queueMicrotask` refreshes run on a goroutine; `document-updated` events are
   emitted after `Describe` releases its lock. The legacy `settings.yaml` import runs after the
   Loader's root reaches idle (`loader.await()`); failures are logged.
6. **Presentation owners** are keyed by fiber id (Go fiber handles are not identity-stable).
   `Presentation{Auto *bool}` replaces `{ auto?: boolean }`.
7. `Describe`, `Update`, `Replace`, `Mutate` are synchronous and return errors; the edit
   callback refusal uses config-editor's `EditChecked`.

## Go-only hardening (not a DSH behaviour change)

- The scheduled describe refresh (`invalidate`) reads the owner fiber's state through the kernel
  context. The kernel reports a nil fiber for a context whose owner is gone, and a pass scheduled
  during activation can outlive its owner; the refresh therefore checks the fiber for nil before
  reading its state and returns instead of dereferencing it (the panic used to be swallowed by the
  goroutine's own `recover`, so it only showed as a logged `SettingsForms: runtime error`).
  `Describe` and `schema` likewise return early for a row without a fiber or without a config
  schema, so a half-activated tree cannot describe a form it cannot resolve.
