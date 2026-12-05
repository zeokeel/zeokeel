status: done

# PARITY — packages/shell/shell-env

DSH: `packages/shell/shell-env` (`@deepseek-ai/dsh-shell-env` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-shell-env` → `&Plugin{}` (name `shell-env`, `inject: []`) providing service
`shellEnv` (`Key`, `*ShellEnvRegistry`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go`, `index.go` (`ShellEnvRegistry`, `BashEnvContributor`, `Config`/`ConfigSchema`, `Plugin`) |
| `src/error.ts` | `error.go` (`ShellEnvError`, `SHELL_ENV_CONTRIBUTION_INVALID`) |
| `tests/shell-env.spec.ts` | `shell_env_test.go` (all cases except the two below) |
| `locale/*`, `README*` | not ported (docs) |

## Deviations

1. **`DSH_HOME`.** The managed variable keeps DSH's name `DSH_HOME` (the namespace is `DSH_*`, and
   the executor strips ambient `DSH_*`). Its value is the Go home resolution
   (`homepaths.ResolveDshHome`: `dshHome` config → `$ZEOKEEL_HOME` → `~/.zeokeel`), not
   `$DSH_HOME` → `~/.dsh`. The spec's ambient/default case is ported against those names.
2. **`DSH_NODE_EXECUTABLE` is never set.** DSH sets it to `process.execPath` unless running as a
   Node single-executable application; the Go binary is always single-executable, so the
   "omits inside a SEA" case holds unconditionally and the "keeps it where `node:sea` is missing"
   case does not apply.
3. **`register(contributor)` → `Register(owner, contributor) (func(), error)`.** DSH resolves the
   calling plugin through `this.ctx`; Go takes the owner Context explicitly. Validation failures
   return an error instead of throwing from inside the effect.
4. **`collect` → `Collect(exec) (map, error)`**: the undeclared-key `ShellEnvError` is returned.
   Contributor values are `map[string]string`, so the "non-string value" branch and its spec case
   cannot occur in Go. The frozen, localeCompare-sorted object becomes a plain map;
   `SortedKeys` returns DSH's key order (ICU root collation via `x/text/collate`).
5. **Registration is atomic under one lock hold.** DSH validates and inserts inside one
   synchronous effect body, which cannot interleave on its single-threaded event loop. The Go
   port validates and inserts in `claim` while holding `r.mu`, and the effect only carries the
   cleanup, so two concurrent `Register` calls cannot both pass the ownership check
   (AUDIT-2026-12-03 #13; Go-only regression test
   `TestConcurrentRegistrationsCannotBothOwnOneKey`, run with `-race`).
