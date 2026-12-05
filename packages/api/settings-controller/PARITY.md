status: done

# PARITY — packages/api/settings-controller

DSH: `packages/api/settings-controller` (`@deepseek-ai/dsh-api-settings-controller` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-api-settings-controller` (web-app bundle id `settings-controller`).
One row serves two Remote namespaces: `settings` (service `settingsController`) and `credentials`
(service `credentialsController`, mounted by the row as its own plugin — DSH `ctx.plugin(CredentialsController)`).
Service keys, namespaces, method names, wire argument names, result shapes, error codes, details and
messages are DSH's. No Config, no static inject (DSH declares none: both namespaces stay registered
while a provider is absent, so a call answers the actionable missing-provider diagnostic).

## Files

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`SettingsController`, `Plugin`, `Forms`, `Internals`, the `settings` write path and its refusal classification) |
| `src/credentials.ts` | `credentials.go` (`CredentialsController`, `CredentialsPlugin`, batch bound, reference grammar, refusal mapping) |
| `src/types.ts` | `types.go` (`SettingsDocumentOpenValue`, the three owner error codes, the request-issue vocabulary) |
| `tests/settings-controller.host.spec.ts` | `index_test.go` (all 8 cases) |
| `tests/credentials-controller.host.spec.ts` | `credentials_test.go` (all 10 cases) |
| `tests/configuration-fixture.ts` (shared fixture) | `fixture_test.go` (rebuilt in-package: real profile patch + Loader + ConfigEditor + Settings rows) |
| — | `e2e_test.go` (Go-only: both namespaces dispatched through the real Api Gateway over that profile) |

## Remote methods

| Endpoint | Invocation | Notes |
| --- | --- | --- |
| `settings/describe` | direct | `redactSecrets: true`, `hasDocument: true`, one projected view per entry |
| `settings/update` | direct | `(ns, patch, expectedRevision?)` |
| `settings/replace` | direct | `(ns, section, expectedRevision?)` |
| `settings/mutate` | direct | `(ns, ops, expectedRevision?)` |
| `settings/openSettingsDocument` | direct + cancellation | native text editor over the provider document |
| `credentials/describe` | direct | batch ≤ 64, one view per name |
| `credentials/set` | direct | non-empty value, void result |
| `credentials/unset` | direct | void result |

Failure vocabulary: `settings/rejected {ns}`, `settings/conflict {ns, expected, actual}`,
`credential/rejected {ref}`, `gateway/bad-request {issues}`, and `gateway/internal` for an absent
provider (DSH's texts verbatim) or a namespace disposed after its write.

## Dependencies on the seams

Only the three operations DSH uses, and no modification to either package:

- `packages/settings/settings` — `Describe(SettingsDescribeOptions{RedactSecrets})`,
  `Update`, `Replace`, `Mutate(ns, []SettingsPathOp, *int)`, `PrepareDocument`, `Writable`,
  `settings.Key`; `SettingsConflictError.Code() == "SETTINGS_CONFLICT"` with `Expected`/`Actual`.
- `packages/credentials/credentials` — `CredentialProvider.{Describe, Set, Unset}`,
  `CredentialInfo`, `NewCredentialRef`/`IsCredentialRefName`, `credentials.Key`.
- `packages/util/native-command` — `OpenNativeTextFile(ctx, path, PathInternals{})`.

## Deviations

1. **`Forms` interface + `Internals.Forms`.** DSH replaces single provider methods with
   `vi.spyOn(ctx.settings, …)`; a Go service object cannot be spied on. The controller therefore
   declares the seam it uses as a `Forms` interface (satisfied unchanged by
   `*settings.SettingsForms`) and `Internals.Forms` substitutes it for the three spec cases that
   need it: a namespace removed between a write and the following read, a preparation still pending
   when the call is aborted, and a descriptor without optional fields. `Internals.OpenTextFile` is
   DSH's own `SettingsControllerInternals.openTextFile`.
2. **Validation issues.** DSH ships zod's `SafeParseError.issues` verbatim (zod 4.6.6 is DSH's pinned
   version). The Go port reproduces those issue objects for the three request schemas this owner
   declares: `{origin, code, path, message}` plus `minimum`/`inclusive` for `too_small`,
   `maximum`/`inclusive` for `too_big`, and `format`/`pattern` for `invalid_format`, with zod's
   wording (`Too big: expected array to have <=64 items`, …) and zod's own order — an array's bound
   is applied before its element schema, so an oversized `credentials.describe` batch reports
   `too_big` alone, and `credentials.set` validates `ref` before `value` and reports both. The owning
   messages (`invalid payload for settings.update` …) and codes are DSH's. Pinned by
   `credentials_test.go` `TestCredentialsReportsZodsValidationIssues`.
3. **Strict codecs.** `encoding/json` typing replaces the generated zod strict codecs: unknown object
   keys are accepted rather than rejected, and an op arm missing its required `value` reaches the
   seam instead of failing at the boundary. Present-key behaviour, wire names and shapes match.
4. **`expectedRevision`.** The wire type is a number and the service's revision is an integer; the
   port truncates (`int(float64)`), which keeps every wire-integral send exact and still reports a
   fractional send as a conflict, DSH's outcome for it.
5. **`credentials/describe` key order.** DSH builds the answer with `Object.fromEntries`, i.e. request
   order; a Go map serializes sorted. The frontend reads it as a lookup table, never by position.
   The batch itself is answered one reference at a time (deterministic) rather than through
   `Promise.all`; no ordering guarantee is observable through the wire.
6. **Optional descriptor fields.** DSH's explicit field-by-field projection exists to keep provider
   extras off the wire; copying a Go struct value already does that (`settings.ViewOf`). `secrets` is
   always present as an array, `base`/`user` are omitted while absent, as in DSH.
7. **Service getters.** DSH's `settings.writable` property is `Writable()`; `save`/`describe` are
   synchronous Go calls that return errors instead of throwing.
8. **Reference grammar guard.** The port re-declares zod's pattern (`^[A-Za-z_][A-Za-z0-9_]*$`) and
   an `init` cross-checks it against `credentials.IsCredentialRefName`, so the two grammars cannot
   diverge silently.

## 未移植

无。

## 未移植（非宿主行为）

无（该包没有 `src/client/**`；`locale/*.json` 由 DSH 前端产物直接内嵌）。