status: done

# PARITY — packages/connector/wecom

DSH: `packages/connector/wecom` (`@deepseek-ai/dsh-wecom` v0.2.3-alpha.3). Loader row `@deepseek-ai/dsh-wecom` → `Plugin`
(inject `cliAccounts`, `upstreamSkills`; Config `binDir`, `skillsDir`). `Apply(ctx, Config)` returns the
`*cliaccount.CliAccountHandle`.

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/types.ts` | `types.go` |
| `src/account.ts` | `account.go` (`Perform`, sign-in/out, status parsing) |
| `src/directory.ts` | `directory.go` (`ResolveCliExecutable`, `ExecutableFileName`) |
| `src/skills.ts` | `skills.go` (upstream skill set) |
| `src/presentation.ts` | `presentation.go` (`Operations`, `Copy`, `PresentAccount`) |
| `src/locales.ts` | `locales.go` (generated verbatim) |
| `src/index.ts` | `index.go` (`Plugin`, `Config`, `ConfigSchema`, `Apply`) |
| `skills/*/SKILL.md` | `skills/` (embedded, materialized to a private temp dir via `internal/packaged`) |
| `tests/*.spec.ts`, `tests/harness.ts` | `*_test.go` over `internal/cliaccounttest` (scripted subprocess) |

Not ported: `cordis.patch.yml`, `docs/*`, `icon.svg`, `locale/*` and README (front-end/npm build metadata), `tsconfig.json`. `src/locales.ts` is generated verbatim into `locales.go` (`textKeys`, `dictionaries`).

## Deviations

1. **wecom-cli location (HANDOFF.md §7 D7).** DSH resolves the vendor CLI `wecom-cli` (npm `@wecom/cli`)
   from its bundled npm dependency under `node_modules`. ZeoKeel bundles no npm packages and never
   downloads: without `binDir` the executable is looked up on `PATH`, and the failure texts are
   DSH's own — `<path> is not executable; reinstall the plugin or set binDir` and, when `PATH` has
   none, the platform-package text `@wecom/cli-<platform>-<arch> is not installed; @wecom/cli has no
   binary for this platform, or set binDir`.
2. **Packaged skills.** The SKILL.md directory is embedded and written to a temp dir removed on unload
   (DSH reads it from the package directory on disk).
3. Go idioms: errors instead of throws, `context.Context` signals, explicit caller context.
