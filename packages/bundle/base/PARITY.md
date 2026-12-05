status: done

# PARITY — packages/bundle/base

DSH: `packages/bundle/base` (`@deepseek-ai/dsh-base` v0.2.3-alpha.3). Its `src/index.ts` is
`export {}`; the substance is `cordis.patch.yml` (570 lines: one `insert` of 102 rows over the empty
profile root).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go` (package doc + `PackageName`; no runtime API, no Loader row) |
| `cordis.patch.yml` | `rows.go` (`Row`/`Rows`, generated from the published patch, declaration order) |
| `tests/base.spec.ts` | `rows_test.go` (the table is pinned to the published patch when the npm packages are installed; row ids are unique) |

## Deviations

1. **The patch stays YAML for the host.** `apps/cli`/app-boot read DSH's original `cordis.patch.yml`
   from the installed package (CONVENTIONS §2), because a patch carries `!!js` expressions and
   `config` objects that must reach the Loader byte-identically. `Rows` is the same insert list as
   data so Go tools and tests can enumerate it without a YAML dependency; the two are pinned together
   by `rows_test.go`.
2. **`tests/base.spec.ts` composes the patch in a real Loader tree.** The Go test checks the table's
   invariants instead: composing 102 rows needs the whole base profile (and rows this build does not
   implement), which `apps/cli`'s profile boot already exercises.

## 未移植（非宿主行为）

- Nothing host-behavioural: the package owns no host code, so there is nothing to list here.
