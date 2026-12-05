status: done

# PARITY — packages/boot/app-boot

DSH: `packages/boot/app-boot` (`@deepseek-ai/dsh-app-boot` v0.2.3-alpha.3). Host glue: it
registers no Loader row.

| DSH file | Go file | Status |
| --- | --- | --- |
| `src/index.ts` | `index.go` | partial: `reconcileProfilePatches` (`ReconcileProfilePatches`), `loadOptionalPatches`, `loadOverlayPatches`, `parsePatchList` (+ inserted-name anchoring), `mountRootInclude`, `auditStartupEntries`, `StartupError`, diagnostics, `boot` |
| `src/profile.ts` | `profile.go` | partial: templates, `resolveProfileDir`, `initProfile`, manifests, retired/installation-owned bundle normalisation, `loadProfileDirectory`, `loadProfile`, `bundlePatchFiles`, `reportSkippedBundles`, `composeEntries` |
| `src/profile-context.ts` | `profile_context.go` | ported |
| `src/index.ts` `ctx.provide('dshHomePath', dshHomePath)` / `ctx.provide('dshPath', dshPath)` (`mountRootInclude`) | `home_paths.go` | ported: `DshHomePathKey`/`DshPathKey` (`loader.HostFunc` 值)、`ProvideHomePaths`，在 `Boot` 里先于 Loader 提供（与 DSH 在 `ctx.plugin(Loader)` 之前的顺序一致）；Loader 的 `!!js` 名字解析先查这两个服务，再回落到 `Env.HomePath`/`Env.CategoryPath`（既有宿主钩子）。测试 `home_paths_test.go`。 |
| `src/startup-diagnostics.ts` | `startup_diagnostics.go` | ported (plugins); service providers not observable |
| `src/index.ts` `loadEnv` / `readEnvLayer` / `loadLayeredEnv` / `parseEnv` | `env.go` | ported: the inherited → invoking-directory → Harness-home `.env` layers, DSH's refusal of bootstrap-only names, its home-layer proxy/endpoint exemption, and a port of Node's `util.parseEnv` dialect pinned by `testdata/parse-env.json` |
| `src/index.ts` `installFailLoud` | `failloud.go` | ported in Go shape: `Recover`/`Go`/`LoadFailure`/`UncaughtException` replace `unhandledRejection`/`uncaughtException`, with DSH's labels, latch, 2 s release bound, and exit 1 |
| `src/index.ts` `renderConfigDump` / `groupedDump` / `ConfigDumpLayer` | `config_dump.go` | ported, with a Go-only YAML emitter (see deviations 6–7) |
| `tests/app-boot.spec.ts` (`loadEnv`, `loadLayeredEnv`, `installFailLoud`), `tests/config-dump.spec.ts` | `env_test.go`, `failloud_test.go`, `config_dump_test.go` | |
| `src/bundle-platform.ts` | `bundle_platform.go` | ported (WSL detection inlined) |
| `src/include-filename.ts` | `include_filename.go` | ported |
| `src/compatibility-preflight.ts` | `compatibility_preflight.go` | ported: `PrepareProfileEntries`, `PrepareProfilePatches` (preflight, denial reporting, native-Include walk, `#` imports resolution) |
| `src/plugin-compatibility.ts` | `plugin_compatibility.go` | ported: `EvaluatePluginCompatibility`, `PluginCompatibilityWarning`, `DshRuntimeVersion`; `getDshRuntimeVersion()`'s package.json read replaced by the constant |
| `src/profile-compatibility.ts` | `profile_compatibility.go` | ported (reader half): `ReadProfileCompatibility`, `IsExactPluginVersion`; the writer (`setProfileVersionExemption`) is `packages/boot/plugin-manager/version_exemption.go` |
| `src/package-meta.ts` | `package_meta.go` | ported: `ReadPluginMeta`, `PluginMeta`, icon rules, locale dictionaries, and the `exports` subpath resolver (exact key, `*` pattern, condition order, escaping targets) |
| `src/profile.ts` `createRuntimeResolution` + `collectInstallationScopePackages` / `dependencyClosure` / `collectProfileScopePackages` / `installedProfilePackageNames` / `linkedProfileRoots` / `mergeBundlePlugins` / `bundlePluginConflict` / `packageDirFromAnchor` / `resolveBundleDir` / `reportBundlePluginWarnings` | `profile_resolution.go` | ported (read-only): `CreateRuntimeResolution`, `RuntimeResolution` (entries, `LocalPackageNames`, `LinkedRoots`, `BundlePlugins`, `BundlePluginWarnings`), `ReportBundlePluginWarnings`, `ResolveBundleDir`, `PackageDirFromAnchor`, and `PackageDirFor` — the `RuntimeInterception.packageDir` routing `PluginPackages.packageOf` consults |
| `src/profile-resolution/service.ts` (`PluginPackages`) | `package_meta.go` | ported as a service value: `PluginPackagesKey` (`pluginPackages`), `PackageOf`, `MetaOf`, `UseResolution` (the table above answers every lookup); `replace`/`refresh` generations and `installRuntimeInterception` are not ported (see below) |
| `src/profile-plugins.ts` (`readProfilePlugins`, `writeProfileBundles`), `src/profile-resolution/resolver.ts` (`barePackageName`), `legacy-links.ts` | `profile_resolution.go` | reader half ported (`ReadProfilePlugins`, `ProfilePluginInventory`, `WriteProfileBundles`); install paths (`reconcileProfilePlugins`, `installRuntimeInterception`, `registerWorkerResolution`, link projections) not ported (D6: no installs; Go has no module loader to intercept) |
| `src/profile-plugins.ts` (`reconcileProfilePlugins`), `worker-bootstrap.ts`, `src/profile-sanitize.ts` | — | not ported (post-install bundle reconciliation, D6; worker resolution) |
| `tools` | `semver.go` | Go-only glue: the npm `semver` 7 subset (`valid`, `satisfies` with `includePrerelease`) that plugin compatibility uses, with a 403-pair golden matrix recorded from `semver` 7.8.5 |
| `tests/compatibility-preflight.spec.ts`, `plugin-compatibility.spec.ts`, `profile-compatibility.spec.ts` (reader half), `package-meta.spec.ts` | `compatibility_preflight_test.go`, `plugin_compatibility_test.go`, `profile_compatibility_test.go`, `package_meta_test.go`, `semver_test.go` | |
| `src/config-schema/**` | `configschema_*.go` | delivered by the `--dump-config-schema` work (companion agent `cli-cmds2`): types/native identity, collect, document, projector, JSON/pattern/Ajv subset, and the `--dump-config-schema` CLI mode |
| `tests/app-boot.spec.ts`, `bundle-platform.spec.ts`, `include-filename.spec.ts` (host cases) | `app_boot_test.go` | |
| `tests/bundle-plugins.spec.ts`, `profile-resolution.spec.ts` (resolution table), `profile-resolution-service.spec.ts` | `profile_resolution_test.go` | real temporary installation/profile/node_modules layouts |
| admission on the Boot path (`tests/compatibility-preflight.spec.ts`, `mountRootInclude` half) | `boot_preflight_test.go` | denied rows never activate; the prepared patch shape; DSH's denial wording |
| `tests/package-meta.spec.ts` (`exports` cases) | `package_exports_test.go` | |

Also from `@deepseek-ai/dsh-official-bundles` (`src/bundles.ts`): `ProfileTemplates`,
`InstallationOwnedProfileTuples`, `RetiredBundles` live in `profile.go` until that package is ported.

## 按产品决定不做（D6：本构建无运行时安装与模块加载器）

**用户可见后果**：插件来自编译期注册表与内嵌 bundle，profile 的 `node_modules` 里的额外 bundle 仍会被读取；但没有任何路径会 `pnpm add` 或重建 bundle，所以「期待宿主动手安装后就生效」的 profile 不会被自动修复，而是照实报告缺包（启动诊断行不变）。

- `src/profile-resolution/resolver.ts` 的 `installRuntimeInterception`/`registerWorkerResolution`、
  `ProfileRuntimeResolution.replace`/`refresh`、`profile-resolution/legacy-links.ts` 的链接投影、
  `profile-plugins.ts` 的 `reconcileProfilePlugins`：Node 模块加载器拦截与安装后重建（Go 的插件是
  编译期注册表加内嵌 bundle，没有运行时安装这一步；D6 不做安装）。**按产品决定不做。**

（2026-12-04 能力影响审计：此处原先还列着四项"未移植"，复核后都是过时条目，不再是缺口——
`compatibility-preflight.ts`/`plugin-compatibility.ts`/`profile-compatibility.ts`（读半边）/
`package-meta.ts` 已移植并有测试（见上表 `compatibility_preflight.go`、`plugin_compatibility.go`、
`profile_compatibility.go`、`package_meta.go`，`compatibility_preflight.go:145` 的
`EvaluatePluginCompatibility` 真的被启动预检调用）；`config-schema/**` 已由 `configschema_*.go` 交付
（`--dump-config-schema` 已接进 CLI）；`recomposeProfile` 的等价路径是 `ReconcileProfilePatches`，
由 HMR 服务在运行时解析变化时调用。）

## Deviations

1. **Bundle resolution.** DSH resolves a bundle package from the installation anchor, then the
   profile directory, through Node's `node_modules` lookup. Go resolves from the installation's
   embedded bundle files (`frontend.FS` `dist/bundles/<name>`, collected by `tools/dshfrontend`
   with every `dsh.bundle.patch` file), then `<profile>/node_modules/<name>` on disk. Embedded patch
   files are labelled `embedded:dist/bundles/<name>/<file>` in diagnostics, and their inserted
   relative names are not anchored to file URLs (they have no directory).
2. **Unresolved rows are not startup failures.** DSH treats a row whose module cannot be imported as
   a failed entry (fatal when required). In Go many rows have no implementation yet; the audit skips
   rows the Loader marked unresolved, and `UnresolvedDiagnostic` (Go-only) lists them all, marking
   rows whose browser half is served. Required-id policy still applies to every resolved row.
3. **Missing services.** The kernel exposes no fiber inject map, so a pending entry's missing
   services are its implementation's `Inject()` plus the row's `inject` option, filtered by what its
   context can see. `StartupServiceState.Providers` is always empty (no service registry reflection).
4. **Errors.** Go errors carry no stacks: diagnostics render the message chain (`Unwrap`), and the
   kernel's `plugin failed: <msg>` wrapper is unwrapped to the plugin's own message. Group-rejected
   options (`rejectedOptions`) and throwing `disabled` expressions are not separately reported (the
   Go Loader logs them).
5. **`.env` names.** DSH refuses `DSH_`-prefixed bootstrap names; this build refuses
   `ZEOKEEL_`-prefixed names too (HANDOFF D15 renamed the non-home switches) and resolves the
   Harness home through `homepaths` (`ZEOKEEL_HOME`). The refusal texts are DSH's, and the
   Harness-home file keeps DSH's proxy/endpoint exemption.
6. **No switch disables the `.env` layers.** DSH v0.2.3-alpha.3 has no `--no-env`-like flag: both
   layers are read on every launch, the inherited environment always wins, and a lookup outside a
   file is simply absent. The only ways a file's values are refused are the bootstrap-name rules
   above (DSH's own), so this port adds no flag either; deleting the file is the switch.
7. **Config-dump key order.** DSH stringifies with eemeli `yaml.stringify` over objects whose key
   order is the source order. Go's Loader entry maps are unordered, so the dump prints entry keys
   in a canonical order (`id`, `name`, `group`, `isolate`, `disabled`, `config`, then the rest
   alphabetically) and config-object keys alphabetically, and never folds long plain scalars. The
   document parses to the value boot mounts; only a row whose source key order differed prints
   differently.
8. **Fail-loud and panics.** Go has no process-level rejection events, so the guard reports at the
   two places a Go process fails unhandled: a deferred `Recover` (a panic in the boot path is
   `fatal load failure`) and a goroutine started through `Go`. The diagnostic renders the value's
   message plus the stack rather than `util.inspect`.
9. **Boot.** `Boot` creates (or takes, `BootOptions.Root`) a root context, starts the Loader with
   `Env.HomePath` bound to the Harness home (`dshHomePath(...)`), runs `Prepare`, **runs the
   launcher-side `PrepareProfilePatches`** (the compatibility admission DSH performs inside
   `mountRootInclude`, before the Include imports anything), mounts the pinned `include` row with the
   prepared patch, waits for `WhenIdle`, and audits. A preflight failure is labelled
   `plugin tree failed to load`, as DSH's `boot` labels a `mountRootInclude` throw. No fail-loud
   hooks, log collection into `StartupError.startup.messages`, or `recomposeProfile` (runtime
   resolution).
7. **`ReconcileProfilePatches`** (the `withResolution: false` path of `recompose`) takes the
   `*loader.Loader`, updates the root Include's `patches`, waits for `WhenIdle`, and judges with the
   `Auditor`: an inactive entry in `requiredIDs` (pending included) or a new/changed failure rejects
   with the activation diagnostic; otherwise it emits `app-boot/config-reload` and returns the
   per-entry diagnostics. A failure is "the same" by entry, options JSON and diagnostic — not fiber
   identity, because the Go Loader retries a failed row on every group update — and an import
   failure's diagnostic is not exempted (Go rows have no import step). The patch list **is**
   re-prepared (`prepareProfilePatches`, from the root Include's own resolution base), so a plugin
   that became incompatible after a package change is denied on reload too; no `running` rows are
   resumed.
6. **Manifest writes.** `WriteProfileManifest` writes keys sorted (Go maps); `InitProfile` keeps
   DSH's key order. Link projections (`removeLinkProjections`) and version exemptions do not apply.
8. **Package resolution without Node.** DSH installs `createRuntimeResolution` as an interception on
   Node's ESM and CommonJS resolvers. Go computes the same table (`CreateRuntimeResolution`) and
   consults it directly (`RuntimeResolution.PackageDirFor`): the active-profile importer routes a
   bundle-bound name from that bundle's directory, a profile-local name to its physical copy, search
   positions below the profile to their physical content, then installation-scope entries, then
   Node's lookup above the profile; a linked root reads peer declarations at ancestor positions.
   With no table installed, `PluginPackages.packageOf` keeps its metadata-only chain (bundle
   selections, `node_modules` from the base upward, the profile's `node_modules`, the installation's
   embedded browser halves, the Loader's registered package roots). A build that provides no
   `pluginPackages` service keeps DSH's "service absent" behaviour.
   Two Go limits: an installation whose anchor is not a readable manifest (this build's plugins are
   compiled in, so the anchor is `embedded:dist/bundles`) supplies no installation-scope packages,
   and a traversed manifest's dependency maps are read unordered, so each field's names are sorted —
   that only changes the order of entries within one manifest (the profile's own dependency list
   keeps its file order via the ordered JSON reader). A bound name that its bundle
   does not reach falls through to the resolution entries here, where DSH's routing can answer
   nothing; server-side this affects only which on-disk copy a metadata reader names.
   A package location this build materializes instead of installing is an `embedded:` marker
   (e.g. `embedded:dist/bundles/@x/y`) and is never opened as a path: one predicate,
   `namesNoDirectory`, is asked before every filesystem lookup (package lookup, bundle manifests,
   the compatibility preflight's upward walk and `#alias` import). A readable marker is read through
   `frontend.FS` — `packageIn` and `PluginPackages.packageOf` return the embedded package with the
   same `Name`/`Version`/`Dir`/`ManifestPath` a DSH installation's on-disk copy would have, and their
   file accessors read `dist/bundles`/`dist/packages`; a marker this build cannot read (a tree it
   stopped shipping) reports that instead of a syscall error. The marker parser accepts `/` and `\`
   because a Windows build re-spells the root through `filepath.Join`. Opening the marker as a path
   fails on every platform (the colon is `EINVAL` on Windows), so this is platform-independent
   behaviour rather than a Windows workaround. The plugin manager's bundle listing reads each
   bundle's manifest where the profile declares it (the profile's `node_modules` first, then the
   layer directory) instead of asking the resolver "where could this be loaded from".
9. **Compatibility admission runs at both DSH entry points.** `PrepareProfileEntries` runs wherever
   DSH calls it for a preset (`agent-preset-registry`'s `MountPreset`), and the launcher-side
   `PrepareProfilePatches` now runs on the Boot path (deviation 9) and before every patch reload
   (deviation 7). A profile composition becomes one insertion patch over the profile's empty root,
   exactly as DSH returns it, so the profile's override patches are not lost. Composition-stage
   diagnostics (the compatibility file's warnings) go to stderr verbatim, as DSH writes them from
   `preflight` before any plugin-owned logger exporter exists.
10. **Semver subset.** `SemverSatisfies` is the subset plugin compatibility needs: strict versions,
    comparators, `||`, hyphen ranges, caret/tilde/x/stars, `includePrerelease`. The golden matrix is
    `semver_matrix_test.go`.
11. **Metadata resources resolve from the package directory.** `ReadPluginMeta` honors the package's
    `exports` map as the gate for `<specifier>/locale/*.json` (a subpath plugin sees metadata only when
    the package declares it at that address) but reads the matched files from the package's locale
    directory instead of re-resolving each mapped target, and an icon stays inside the package
    directory. Diagnostics keep DSH's wording.
12. **Admission test observation.** The DSH specs observe which plugin *modules* were imported (each
    fixture appends to a file). This build links plugins at compile time, so `compatibility_preflight_test.go`
    asserts the admission decision (denied rows, untouched siblings, wording, exemptions) and
    `mount_test.go` counts fixture activations instead.
13. **`dshHomePath`/`dshPath` 的值闭包在 boot 解析出的 home 上**（`home_paths.go`）。DSH 提供的是
    `@deepseek-ai/dsh-home-paths` 的模块函数本身，每次调用重新读 `$DSH_HOME`；本构建在 `Boot` 里解析一次
    （`BootOptions.Home`，缺省 `ZEOKEEL_HOME`/`~/.zeokeel`）并闭包进服务值。同一进程内两者的答案恒等
    （启动环境不变量）；差别只在"启动后改 `ZEOKEEL_HOME` 环境变量"这种病态情形——DSH 会看到新目录，
    Go 保持 boot 时的目录，与树内其他行写盘的位置一致（这是更安全的一侧）。`dshPath` 的
    `{category, dshHome}` 位置对象在该表达式面上只接受 `category`，带 `dshHome` 覆盖时明确报错
    （DSH 的表达式从不传它；那是库调用者的重载）。

## Config schema (`configschema_*.go`)

Port of DSH `src/config-schema/` (index.ts, collect.ts, document.ts, projector.ts, pattern.ts,
native.ts, types.ts) behind `--dump-config-schema`.

| DSH file | Go file | Status |
| --- | --- | --- |
| `config-schema/index.ts` (`generateConfigSchema`) | `configschema_collect.go` (`GenerateConfigSchemaDocument`) | done |
| `config-schema/collect.ts` | `configschema_collect.go` (`walk`, `walkInclude`, `indexTargets`) | done |
| `config-schema/document.ts` | `configschema_document.go` (`BuildConfigSchemaDocument`) | done |
| `config-schema/projector.ts` | `configschema_projector.go` (`CreateConfigProjector`, `LoaderExpressionSchema`), `configschema_helpers.go`, `configschema_validate.go` (Ajv subset), `configschema_json.go` | done |
| `config-schema/pattern.ts` | `configschema_regex.go` (`createConfigPatternCheck`) | done: a small ECMAScript-pattern parser replaces `@eslint-community/regexpp` |
| `config-schema/native.ts` | `configschema_types.go` (`IsNativeConfigSchema`) | done |
| `config-schema/types.ts` | `configschema_types.go` | done: the document is built from ordered JSON (`session-format`'s `*Object`), because `JSON.stringify(dump, null, 2)` prints member order |

Deviations (the projector answers every question the way DSH's does; these are the inputs DSH
gets from Node that Go must supply differently):

1. **Row resolution is compile-time.** DSH imports the row's module and reads its `Config`
   export; this build instantiates the registry's factory and reads `ConfigSchema()`. The identity
   rule that gives two rows of one package one shared `$defs.configN` is therefore "the same
   `*schemastery.Schema` pointer", which every ported package satisfies by declaring its `Config`
   as a package-level value. A row the registry does not carry reports DSH's Node wording
   (`Cannot find package '<name>' imported from <baseURL>`), and an unknown `cordis:` builtin
   reports `unknown Cordis builtin "<name>"`.
2. **Custom tree carriers are refused, as DSH refuses them.** `carrier()` keeps DSH's identity
   rule: only `cordis:group` and `cordis:include` are carriers, and any other plugin that carries
   the group marker (the four `@deepseek-ai/dsh-agent-preset` rows of the shipped web profile)
   produces `unrecognized Loader tree carrier; use cordis:group or cordis:include for native child
   collection` and is not walked. DSH's boot treats such a plugin as a group; its schema dump does
   not, so the incomplete document and exit 1 are reproduced deliberately (HANDOFF §0 D1). Fixing
   it belongs upstream.
3. **`Ajv` → a keyword subset.** `configschema_validate.go` implements exactly the keywords the
   projector can emit (`type`, `const`, `enum`, `properties`, `patternProperties`,
   `additionalProperties`, `propertyNames`, `required`, `items`, `prefixItems`, `minItems`,
   `maxItems`, `minLength`, `maxLength`, `pattern`, `minimum`, `maximum`, `multipleOf`, `anyOf`,
   `allOf`, `not`). Ajv is asked one question — does a literal default satisfy the projected core
   schema — and never fills defaults or coerces input, matching the projector's Ajv options
   (`strict: false`, `validateFormats: false`).
4. **`regexpp` → a pattern parser.** `configschema_regex.go` parses the ECMAScript pattern in both
   modes and applies DSH's predicates (`bmpOnly`, `broadSet`, `portableAlternative`, AST
   signature equality). Constructs it does not model (`\p{…}`, `\u{…}` beyond 4 hex digits,
   astral escapes) answer "not portable", which only withholds a constraint and adds the same
   limitation diagnostic DSH adds for unrecognized syntax.
5. **`meta.pattern.source` is normalized.** DSH emits `RegExp.prototype.source`, which escapes `/`
   as `\/`; the ported configs carry the raw Go string, so the projector renders the source the
   way JavaScript does (`jsRegExpSource`).
6. **Go map order.** A `meta.default`/`meta.extra` value built from a Go map prints its keys
   sorted, because Go maps do not preserve insertion order. Every other annotation is byte-equal.

The projector is byte-equal on 113 of the 116 projections the golden covers. The three remaining
rows differ for reasons outside the projector, and `apps/cli/config_schema_test.go` lists each one
with its reason:
`dsh-llm-deepseek-api-key` and `dsh-permission-presets` build a `meta.default` from a Go map, whose
keys print sorted (deviation 6 above; the runtime default is a map, so the order is not
recoverable), and `dsh-host-product-telemetry-otel` ships an empty telemetry endpoint by product
decision (HANDOFF §0.5).

The two environment-derived annotations — `dsh-fs-sandbox`'s `cwd` default (the process working
directory) and `dsh-office-kit`'s `outputDirectory` default (the Harness data root) — are recorded
in the golden as `{{CWD}}`/`{{HOME}}`, exactly as `tools/dshgolden/config-schema.mjs` does for the
whole command document, so those rows compare byte for byte.
