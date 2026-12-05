status: done

# PARITY — packages/client/shortcuts

DSH: `packages/client/shortcuts` (`@deepseek-ai/dsh-client-shortcuts` v0.2.3-alpha.3). Ported: the
Host Loader entry (`.`) and the `./protocol` export DSH shares between the Client and Desktop main
(Electron keybindings/IPC), so the Go Desktop shell can reuse it. The browser half (`src/client/**`)
ships unchanged from the embedded npm build.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`ConfigSchema`, `Config`, `Plugin`) |
| `src/types.ts` | `types.go` |
| `src/protocol.ts` | — (re-exports; this Go package is the protocol) |
| `src/binding.ts` | `binding.go` |
| `src/configuration.ts` | `configuration.go` |
| `src/persistence.ts` | `persistence.go` |
| `src/native.ts` | `native.go` |
| — | `ordered_json.go` (Go-only ordered JSON.parse / `JSON.stringify(v, null, 2)`) |
| `tests/config.host.spec.ts` | `index_test.go` (+ `Config.toJSON()` vs the published build) |
| `tests/configuration.client.spec.ts` | `configuration_test.go` |
| `tests/persistence.client.spec.ts` | `persistence_test.go` |

Not ported: the other `tests/*.client.spec.ts` (DOM registry, storage, native adapters: browser code).
Loader row: `@deepseek-ai/dsh-client-shortcuts` (base bundle id `shortcuts`); no Host behavior.

## Deviations

1. **Ordered documents.** The preference file is a disk format; `ShortcutDocument.Profiles` and
   `ProfileOverrides` are ordered slices that keep JSON.parse key order and JS spread semantics
   (an existing key keeps its position, a new one is appended), and writes are byte-identical to
   `JSON.stringify(document, null, 2) + '\n'`. Bindings serialize `code, modifiers, secondCode`
   (the order `parseBinding` builds).
2. **Values.** `null`/`undefined` map to Go zero values: `secondCode` `""` is absent (an explicit
   empty `secondCode` still fails with `Unsupported shortcut code: `), `BindingIssue`/`SnapshotError`
   `""` marshal as `null`, `PresentBinding(nil)` is the unbound command, `Presentation.Aria` `""` is
   undefined, a nil `*string` raw is a missing document. IPC inputs (`ParseBinding`,
   `ParseShortcutEdit`, `ParseShortcutDefinitions`) take JSON-shaped `any`; decoded `map[string]any`
   objects are visited in sorted key order (only affects which error a doubly-invalid input reports).
3. **Errors instead of throws.** `NormalizeBinding`, `EffectiveShortcuts` and `Edit` return errors;
   `EditShortcutDocument` panics on an unknown edit type (DSH `assertNever`).
4. **Serialization.** DSH chains `readCurrent`/`edit` on a promise queue; Go serializes them with a
   mutex and guards state shared with `SetDefinitions` with a second one. `publish` runs under that
   lock and must not call back into the coordinator synchronously. Subscriber panics are recovered
   and logged with DSH's text (`Shortcut configuration subscriber failed:`) via `log`.
5. `DesktopShortcutInput` is one struct with `Kind`; `MarshalJSON` emits DSH's per-kind variant.
