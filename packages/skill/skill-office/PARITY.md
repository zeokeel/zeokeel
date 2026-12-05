status: done

# PARITY — packages/skill/skill-office

DSH: `packages/skill/skill-office` (`@deepseek-ai/dsh-skill-office` v0.2.3-alpha.3).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Plugin`, `Apply`, `ConfigSchema`, provider `dsh-office`) |
| `assets/office/SKILL.md` | `assets/office/SKILL.md` (verbatim, `go:embed`) |
| `tests/skill-office.spec.ts` | `skill_office_test.go` (all cases except the TS-Loader composition and the readFile-mock primitive-rejection case) |

Not ported: `tests/*.e2e.ts`, `tests/render-*.spec.ts`, `tests/progressive-loading.spec.ts`,
`tests/converted-pdf.spec.ts`, fixtures (they drive the document tools and real Office engines,
other packages); locales/READMEs.

Loader row `@deepseek-ai/dsh-skill-office` → `Plugin{}` (name `skill-office`, inject `skills`,
Config `{ assetRoot?: string.min(1), pythonEnvironment: 'workspace-dependencies'|'user' =
'workspace-dependencies' }`).

## Deviations

1. **Packaged assets.** DSH reads `assets/` from its npm package directory. The Go binary embeds
   them and, when `assetRoot` is unset, writes them to a private temporary directory at activation
   (removed on unload), so the skill's `resourceBase` is still a real directory the model can read.
2. Warnings render the failure as `Error: <Go error text>` (DSH `String(error)`; Node's `ENOENT: …`
   text differs). YAML errors are prefixed `YAMLParseError:` (gopkg.in/yaml.v3 instead of eemeli/yaml).
3. A missing path is `fs.ErrNotExist` or `ENOTDIR` (DSH `code === 'ENOENT' | 'ENOTDIR'`).
