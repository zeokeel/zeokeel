status: done

# PARITY — packages/client/modules

DSH: `packages/client/modules` (`@deepseek-ai/dsh-client-modules` v0.2.3-alpha.3). Only the Host
half is ported; the browser half (`src/client/**`) ships as the embedded DSH build
(`frontend/dist/packages/@deepseek-ai/dsh-client-modules`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (registry, combos, maps, chunks, `/plugins` resource, boot injections, plugin) |
| `src/client/manifest.ts` (shared wire types + parsers the Host also uses) | `manifest.go` |
| `src/assets.ts` | `assets.go` |
| `src/chunks.ts` | `chunks.go` |
| `src/config-sync.ts` | `config_sync.go` |
| `src/config-projection.ts` | `config_projection.go` |
| `src/types.ts` | — (re-exports only) |
| — | `jsjson.go` (JS-exact `JSON.stringify`/ordered `JSON.parse`), `node_exports.go` (Node `exports` resolution subset), `synced_source.go` (the synced-config facts from the live Loader) |
| `tests/node-half.client.spec.ts`, `chunk-deps`, `isolation` (Host cases) | `index_test.go` |
| `tests/package-assets.client.spec.ts`, `tests/assets.client.spec.ts` | `assets_test.go` |
| `tests/entries.client.spec.ts`, `loader.client.spec.ts` (manifest parser cases) | `manifest_test.go` |
| `tests/synced-config.client.spec.ts` (projection, owner/guest values) | `config_projection_test.go` |
| — | `artifact_test.go` (the recorded bundle identity reproduces the reference revisions), `apps/cli/web_boot_graph_test.go` (the whole `pluginEvents/follow` baseline frame against `testdata/dsh/boot-graph.json`) |

## 未移植（非宿主行为）

- `src/client/**`（浏览器半边，随 DSH 的发布产物内嵌为 `frontend/dist/packages/@deepseek-ai/dsh-client-modules`）、
  `document-module`/`main-realm` 的浏览器 spec、locale、README。

## Public API

`New(ctx, Options) (*ClientModuleRegistry, error)`; `Graph()`, `GraphFor(*webserver.Principal)`,
`MarkDirty(names...)`, `Flush()`, `ClientPath(id)`, `ArtifactBaseline(id)`, `Rebuilt(id)`,
`OnRebuilt`, `OnGraphChanged(fn) (unsubscribe)`, `RepublishSyncedConfig`, `FetchBundle(method, target,
ifNoneMatch) BundleResponse`, `Resource` (webserver resource), `Dispose`; free functions
`OrderByModuleGraph`, `BootInjections(graph)`, `LoaderEntries(*loader.Loader)`, the manifest parsers
(`ParseDshClient`, `ParseBootManifest`, `ExactPackageSpecifier`, `StripClientSuffix`, …), the asset
helpers (`PackageAssetMediaType`, `PackageAssetRevision`, `PackageAssetRevisionedPath`,
`PackageAssetReference`), `SyncedValues`/`HasSyncedFields`, `LoaderSyncedConfig(*loader.Loader)`,
`ReleaseCommit` (build override), and `Plugin` (Loader row
`@deepseek-ai/dsh-client-modules`, service `clientModules`, route prefix `/plugins`, anonymous).

## Deviations

1. **Package manifests come from the embedded FS.** DSH resolves each row's `package.json` with Node
   from the row's tree `baseUrl`; Go reads `Options.FS` (default `frontend.FS`) at
   `dist/packages/<package>/package.json`, the collector's copy of every `dsh.client` package. A bare
   package specifier is required (DSH also accepts file/relative rows; those have no Go loader path).
   Bundle files and assets are served from the same FS.
2. **Browser-only rows.** The Go Loader marks a row without a Go implementation `unresolved` (no
   fiber). A row counts as a client source when it is `(started || unresolved) && !disabled` and its
   package has a `dsh.client` manifest, so packages whose Host half is not ported yet still enter the
   graph exactly where DSH would put them. Browser-only packages (empty DSH `apply`) are not
   unresolved: `internal/browseronly` registers them as no-op plugins, so they start like in DSH. The
   Loader emits the Go-only `loader/entry-unresolved` event (third_party/loader PARITY §8a) so these
   rows mark the registry dirty like `internal/plugin` does for started rows.
3. **Revisions reproduce DSH's artifact identity.** DSH hashes each bundle's filesystem identity:
   `framedHash("plugin-artifact", [mtimeMs, ctimeMs, size])` (`artifactRevision`,
   `captureArtifactBaseline`). The embedded FS carries no timestamps, so `tools/dshfrontend` records
   the *released* bundle's identity — `[seconds, nanoseconds]` pairs and the size — next to the
   package manifest in `dist/packages/<pkg>/artifact.json`, and Go recomputes the same
   `mtimeMs/ctimeMs` doubles libuv produces (`sec*1000 + nsec/1e6`, `String()`-formatted) and the
   same sha1. On the pinned npm install this reproduces DSH's revisions exactly (checked against
   `testdata/dsh/boot-graph.json`). A bundle without a recorded identity (a frontend collected on a
   platform without the stat fields, or a fixture FS) falls back to
   `framedHash("plugin-artifact", [sha256(bytes), size])`. Entry, batch, and graph revisions are then
   derived exactly as DSH does (`shortHash` over the JS-exact `JSON.stringify` of the same
   structures). Note the DSH consequence this inherits: a *re-collected* frontend (`make frontend` on
   a different npm install) yields different revisions, exactly as DSH would on that install.
4. **Row order follows the Loader, not fiber arrival.** DSH publishes rows in the order its
   flush first saw a package: `internal/plugin` arrives per fiber, its Loader imports rows
   asynchronously, and a row that restarts is re-inserted at the end of the table. The observed
   reference order is therefore *not* the `cordis.patch.yml` row order (its first row,
   `dsh-api-gateway`, sits after `dsh-typert-registry` in the tree and declares
   `inject: [typert, remoteAccess]`, while `dsh-typert-registry` — which injects nothing — is
   published 82nd of 87). Go inserts rows in Loader order and keeps a row's position across
   restarts, so the sets and every row's fields match while the sequence does not. No row declares
   `dsh.client.external` (the only edge `orderByModuleGraph` follows), so the sequence carries no
   module-graph meaning: the same batches, URLs and revisions are published, partitioned at
   different points. Recorded in the end-to-end comparison
   (`apps/cli/web_boot_graph_test.go`).

5. **Reconciliation.** DSH flushes dirty names on a microtask. Go marks names (or "all", a full
   rescan) from `internal/plugin`, `internal/status`, `loader/entry-init`, `loader/partial-dispose`,
   `loader/entry-unresolved` and `app-boot/config-reload`, flushes on a goroutine, and every read
   (`Graph`, `ClientPath`, `/plugins`, index injection) first settles: it waits for an in-flight
   flush and runs pending work. Marks are taken before the Loader is enumerated, so a mark made during
   a flush is never lost.
6. **Synced config comes from the registry and the fiber.** DSH reads the schema from
   `fiber.runtime.Config` and the values from `fiber.effectiveConfig`. The Go kernel keeps no
   Schemastery schema on a fiber, so `LoaderSyncedConfig` (Go-only, `synced_source.go`) takes the
   schema from the compile-time registry (a fresh instance of the row's plugin, whose
   `ConfigSchema()` is the package-level schema) and the values from the entry's
   `ActiveConfig()` — the config the Loader interpolated, validated and default-filled for the
   running instance, i.e. the same object DSH's effective config holds (`Fiber.Config()` is the
   kernel's pre-validation copy). `Options.SyncedConfig` still overrides the source (tests); without
   `loader` the rows carry no `config`, which is what DSH publishes for plugins without top-level
   volatile fields. `RepublishSyncedConfig` is the hook a `loader/volatile-update` listener calls.
   Schemas are `third_party/schemastery` nodes (`*schemastery.Schema`, meta `role`/`volatile`); a
   volatile field value is detected structurally by a `Get()` method as DSH does (`*cosmokit.Volatile`).
   Two projection details. (a) Go's validated config holds an absent optional volatile field as a
   reference to `nil`, where DSH holds a reference whose `get()` is `undefined`; both are projected as
   *absent* (the row omits the key), so an explicitly `null`-valued volatile field is published as
   absent rather than as `null` (no DSH schema currently distinguishes the two). (b) The synced
   object's members are published in the schema's declaration order, exactly as DSH builds it (a
   plain JS object, not a sorted Go map); nested members of a `dict` schema follow sorted key order
   because the validated Config holds them in a Go map, where DSH keeps the config source's order
   (no current row has a synced dict).
   The `dsh.client` declaration type is `packages/util/package-manifest`'s `DshClientManifest`.
7. **Release identity.** DSH publishes `{ version, commit }`: its own `package.json` version plus
   `process.env.DSH_CLIENT_COMMIT_HASH` fixed into the built Host artifact. `internal/buildinfo`
   reads both from the embedded published frontend (`dist/manifest.json`'s `version` and the
   `clientCommit` the collector extracted from the published client-modules Host lib, where the same
   constant is baked as `const commit = "<sha>"`); `-ldflags
   "-X …/internal/buildinfo.Version=… / .Commit=…"` and the older
   `-X …/packages/client/modules.ReleaseCommit=<sha>` override either field.
8. **Node `exports`.** `node_exports.go` implements the subset of Node's `exports` resolution the
   asset route needs (pattern keys and their ordering, `null` exclusions, `require`/`node`/`default`
   conditions, invalid-segment and encoded-separator rejection, `#`/`?` truncation).
9. **Numbers.** `JSON.stringify` number formatting follows `Number#toString` for float64; integers
   beyond 2^53 are not representable either way.
10. **HTTP shape.** `/plugins` answers through the webserver `Resource` contract; files stream from
   the FS (`BundleResponse.File`). Headers, `ETag` (the raw asset path in quotes), 304, 404/405
   behaviour and texts follow DSH.
