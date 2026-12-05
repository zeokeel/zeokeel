status: done

# PARITY — packages/preset/agent-preset

DSH: `packages/preset/agent-preset` (`@deepseek-ai/dsh-agent-preset` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-agent-preset` → `&Plugin{}` (name `agent-preset`, inject `agentPresets`; Config
`{id: string (required), name?: string, description?: string, order?: number, plugins: any[] (required)}`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Plugin`, `ConfigSchema`, `Definition`) |
| `skills/`, `package.json`, `LICENSE` (npm payload) | the same files, embedded via `embed.FS` in `skills.go` |
| `tests/skills.spec.ts` | `skills_test.go`, `materialize_test.go` |
| — | `agent_preset_test.go` (the registry spec's malformed-YAML case; register / re-register / unregister) |

## Embedded package files (HANDOFF §7 D3)

The published payload is embedded byte for byte (46 files: `package.json`, `LICENSE` and the 44 files
of `skills/dsh-doc/`, 125,945 bytes) and materialized to

```
os.UserCacheDir()/zeokeel/agent-preset/<version>-<sha12>/
```

where `<version>` is the `package.json` version and `<sha12>` is the first 12 hex digits of SHA-256 over
path, NUL, byte length, NUL and the bytes of every file, in sorted path order. Directories are created 0700, files 0644.
An existing directory is reused only when it is private to the current user (owner check, no group/other
write bit) and every embedded file still matches byte for byte; a mismatching file is rewritten, a
directory another user owns is refused, and there is no fallback to a shared location such as `/tmp`
(audit #14). `skills_test.go` pins the embedded bytes against `frontend/node_modules`; `materialize_test.go`
pins the materialized tree, the reuse and repair rules and the failure without a per-user cache directory.

`!!js` resolution: `third_party/loader/packages.go` resolves
`createRequire(baseUrl).resolve('@deepseek-ai/dsh-agent-preset/package.json')` to that materialized
`package.json`, so the shipped presets' `skill-filesystem` `customSkillDirs` expression yields
`<root>/skills` unchanged.

## Pending rows (deviation: skipped instead of reported, HANDOFF §7 D2)

The shipped presets declare rows for plugins this build does not link yet. The registry skips exactly
these names (`pendingPortRows` in `packages/preset/agent-preset-registry/mount.go`) instead of reporting
the presets broken; every other unresolved row still breaks its preset, which is what DSH's `auditRows`
does with a row that has no fiber. Each entry must be removed as its package is ported and linked
(`TestAgentPresetSkipListsDoNotRot` in `apps/cli` fails when a listed name starts resolving).

**The list is now empty** (2026-12-03): every shipped preset row resolves in this build.
`@deepseek-ai/dsh-tool-fs`, `@deepseek-ai/dsh-tool-jobs`, `@deepseek-ai/dsh-command-compact`,
`@deepseek-ai/dsh-compaction-basic`, `@deepseek-ai/dsh-compaction-tool-result-pruner`, `tool-bash`,
`@deepseek-ai/dsh-plugin-manager/tools`, `@deepseek-ai/dsh-tool-web` and `@deepseek-ai/dsh-tool-schedule`
were each removed from the list as its package was ported and linked into `apps/cli/plugins.go`; the
anti-rot test (`TestAgentPresetSkipListsDoNotRot`) enforces that as each row lands.

Deliberately not implemented and therefore skipped rather than recorded as pending: the optional bundle
layer `@deepseek-ai/dsh-experimental-plugin-market-bundle` (bundle packages are patch data, not Loader
rows). `@deepseek-ai/dsh-plugin-market` now resolves (D4 revision: the market service is ported, install
and uninstall still return the plugin manager's "unsupported" shape per D6).
`@deepseek-ai/dsh-cordis-host-runner` used to be skipped as well; per D5 its Remote face is now
implemented (`packages/extensions/cordis-host-runner`, empty inventory), so the row resolves and was
removed from the list.

## Deviations

1. **Tree carrier.** DSH `[EntryGroup.key] = true` keeps child `!!js` nodes raw; the Go row implements
   `loader.TreeCarrier`, so the Loader skips interpolation. A config change calls `UpdateConfig`, which
   unregisters and re-registers the definition (DSH restarts the row, with the same effect).
2. **`createRequire` is only the shape the shipped bundles use.** Go has neither Node's module loader nor
   `createRequire`'s full semantics: there is no `main`/`exports` lookup for a bare name, no
   `node_modules` walking, and relative specifiers are not resolved against the `parent` argument. What
   exists is `createRequire(parent).resolve('<pkg>/<subpath>')` for packages registered with
   `loader.RegisterPackageRoot`, resolving `<subpath>` to a file inside that package's materialized root
   and refusing `..`, absolute and symlinked paths. No Node `WeakMap` is involved in this package's
   behaviour, so nothing corresponding to one is ported.
3. **Materialization is Go-only.** DSH reads these files straight out of `node_modules`; ZeoKeel has no
   `node_modules` at runtime, so the files are embedded and installed into the per-user cache directory
   described above.

## 未移植（非宿主行为）

- `tests/skills.spec.ts` "leaves repository skills without a second dsh-doc and wraps the packaged
  tool-design reference": it asserts against DSH's own `.agents/skills/` checkout (the `agent-experience`
  wrapper skill), which ZeoKeel does not carry.
- `tests/skills.spec.ts` "publishes template metadata through the same package check as CI": it calls the
  DSH repository's `scripts/verify-package-meta.ts` and `jsdom`, neither of which is ported. The Go port
  covers the same manifest/patch/locale/skill-name assertions in
  `TestShipsDiscoverableExportedPackagedDisplayResourcesWithEveryTemplate`.
- `tests/skills.spec.ts` "locates checkout documentation from the shipped skill directory": it walks up
  from the package to the DSH repository root; the materialized copy has no checkout above it.
  `TestDocumentsShellCommandsThatLocateAPackageAndListUpgradeIndexSections` keeps the shipped commands
  themselves under test.
- `node --check` of the template JavaScript runs only when `node` is on `PATH`; the Go test skips that
  half otherwise (DSH always has Node).

## 测试

`go test -tags purego -count=1 -p 1 ./packages/preset/agent-preset/` → ok（20 个用例，含内嵌产物逐字节、
物化/复用/修复、`!!js` 解析与模板元数据断言）；`-race`（CGO_ENABLED=1）→ ok。
