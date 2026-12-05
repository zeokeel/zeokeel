status: done

# PARITY — packages/identity/anonymous-user-id

DSH: `packages/identity/anonymous-user-id` (`@deepseek-ai/dsh-anonymous-user-id` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `tests/anonymous-user-id.spec.ts` | `index_test.go` |

On disk: `<home>/.anonymous-user-id`, one lowercase v4 UUID + `\n`, created exclusively (0o666 before
umask), overwritten when corrupt — identical to DSH, so ZeoKeel and DSH sharing a home share the id.

## Deviations

1. The home comes from `homepaths.ResolveDshHome` and so follows its product deviation
   (`$ZEOKEEL_HOME` → `~/.zeokeel` instead of `$DSH_HOME` → `~/.dsh`).
2. `options.env` (a `process.env` record) → `homepaths.Env`; nil reads the process environment.
3. The memo is mutex-guarded; the whole create path runs under it, so goroutines of one process
   never mint two ids for one home.
