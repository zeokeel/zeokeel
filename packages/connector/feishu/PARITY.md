status: done

# PARITY — packages/connector/feishu

DSH: `packages/connector/feishu` (`@deepseek-ai/dsh-feishu` v0.2.3-alpha.3). Loader row `@deepseek-ai/dsh-feishu` →
`Plugin` (inject `cliAccounts`, `skills`, `subprocess`; Config `binDir`). `Apply(ctx, Config, *LarkCli)`
(a nil cli builds one; the parameter is the test seam).

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/types.ts` | `types.go` |
| `src/account.ts` | `account.go` (link app, sign-in incl. exit 3 with missing scopes, check) |
| `src/cli.ts` | `cli.go` (`LarkCli`, `NewLarkCli`, `Installed`, `Install`, `ParseJSON`) |
| `src/skills.ts` | `skills.go` (`FeishuSkillProvider`) |
| `src/presentation.ts` | `presentation.go` |
| `src/locales.ts` | `locales.go` (generated verbatim) |
| `src/index.ts` | `index.go` |
| `skills/feishu/SKILL.md` | `skills/` (embedded, materialized via `internal/packaged`) |
| `tests/*.spec.ts` | `feishu_test.go` |

Not ported: `cordis.patch.yml`, `docs/*`, `icon.svg`, `locale/*` and README (front-end/npm build metadata), `tsconfig.json`. `src/locales.ts` is generated verbatim into `locales.go` (`textKeys`, `dictionaries`).

## Deviations

1. **lark-cli location and installation (HANDOFF.md §7 D7).** DSH resolves `lark-cli` from the npm
   `@larksuite/cli` package and, when its binary is missing, runs that package's install script
   (downloading the release archive). ZeoKeel never downloads and bundles no npm packages: with
   `binDir` the file must be there, otherwise `lark-cli` is looked up on `PATH`, else the Host cache
   path `cache/feishu/bin/<file>` is reported. The install step (`prepare.run`) therefore reports
   DSH's own remedy text — `feishu: <path> is not executable; set binDir to a directory containing
   an executable lark-cli` — and logs DSH's warning `feishu: could not download lark-cli`; the
   account stays `not-installed` until the user provides the CLI. `download.spec.ts`'s download
   cases are exercised through the installer seam with a fake that creates the file, which is how a
   user installation appears to the plugin.
2. Packaged skills embedded and materialized to a temp dir.
3. Go idioms: errors, `context.Context` signals.
