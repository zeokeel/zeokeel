status: done

# PARITY — packages/boot/config-editor

DSH: `packages/boot/config-editor` (`@deepseek-ai/dsh-config-editor` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-config-editor` (base bundle, `disabled: !!js "!ctx.get('profileContext')"`).
Service `configEditor` (`Key`); no Remote methods (the `settings` package drives it).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`ConfigEditor`: `DocumentPath`, `Entries`, `Configuration`, `Edit`, `EditChecked`, `EditRow`, `Insert`, `Remove`) |
| eemeli `yaml` Document edits | `patch_document.go` (parser/stringifier: shared `internal/eemeliyaml`) |
| `tests/profile-fixture.ts` | `profile_fixture_test.go` |
| `tests/profile-rows.spec.ts` | `profile_rows_test.go` (every case: add/change/delete rows, comment preservation, invalid-config diagnostics, `!!js` scalars, reorder, insert/remove) |
| — | `patch_document_test.go` (Go-only) |

## Deviations

1. **YAML rewrite.** DSH re-renders the whole parsed Document with eemeli. Go keeps the file
   header, each top-level item's text, its leading comment run, and the trailing comment byte for byte
   and re-renders only an edited or new item (eemeli stringifier port), and moved comments as eemeli
   renders `commentBefore` / `Document.comment`. So untouched items keep their exact spelling where
   eemeli would normalize it, and comments *inside* an edited item are dropped. Go maps have no key
   order: a config written from a `map[string]any` has sorted keys (rows keep `id, name, config`).
   The eemeli port is the shared Go-only package `internal/eemeliyaml` (also used by
   credentials-local); YAMLMap `get/has/delete/set` live there as `Map.Get/Has/Delete/Set`.
2. **Reconciliation** calls app-boot's `ReconcileProfilePatches`, as DSH does; its differences
   (judged by entry, options and diagnostic, not fiber identity) are in app-boot's PARITY.md.
3. **Diagnostics** follow Go app-boot: `id (name): <message>` without JavaScript's `Error: ` prefix.
4. **`fiber.resolveConfig`** is done by looking up the row's implementation (Loader builtins or the
   registry), interpolating `!!js` against the fiber context, and running its `ConfigSchema().Validate`.
5. `hmr.runExclusive` is used when a service named `hmr` implementing `RunExclusive(func() error)
   error` is present (the host `dsh-hmr` is not ported). The profile lock is `atomic-write`'s
   `WithFileLock` on `<profile>/package.json`, as in DSH.
6. Config values cross the API in DSH's JSON shape: a `!!js` scalar reads as `{"__jsExpr": "…"}`;
   numbers are float64.
7. DSH's `edit` callback may throw; `EditChecked` takes a `CheckedChange` returning an error that
   aborts the edit before anything is written (`Edit`/`EditRow` keep the infallible `Change`).
8. **`Configuration()` is an atomic snapshot.** DSH reconciles the profile Include in the microtask
   queue, so a reader (a settings describe pass) cannot interleave with the tree being replaced; the
   Go reconcile runs on a worker goroutine, so `Configuration` takes the root Include tree's
   `Mutation()` lock while it reads the rows (the same lock `Include` holds around its
   `root.Update`). Without it a describe pass inside a boot-time reconcile saw profile entries
   vanish, which `settings.Describe` bookkeeps as a removal: `namespaces[*].revision` reached 2
   instead of 0 in the empty-home first-screen trace (`make e2e-boot`). The lock only serializes
   readers with tree mutations; values, order, and fields are unchanged.

## 未移植（非宿主行为）

- 无。`tests/profile-rows.spec.ts`、`tests/profile-fixture.ts` 的每个用例都对应一个 Go 用例；
  TypeScript 的类型断言与 `assertNever` 分支属类型层，Go 用具体类型表达。

## 测试

`go test -tags purego -count=1 -p 1 ./packages/boot/config-editor/` → ok（32 个用例）；
`-race`（CGO_ENABLED=1）→ ok。
