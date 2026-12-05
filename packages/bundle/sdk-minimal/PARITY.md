status: done

# PARITY — packages/bundle/sdk-minimal

DSH: `packages/bundle/sdk-minimal` (`@deepseek-ai/dsh-sdk-minimal` v0.2.3-alpha.3). Its `src/index.ts`
is `export {}`; the substance is `cordis.patch.yml` (37 insert rows: JSON-RPC, one DeepSeek adapter,
persistent shell, JSONL sessions).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go` (package doc + `PackageName`; no runtime API, no Loader row) |
| `cordis.patch.yml` | `rows.go` (`Row`/`Rows`, generated from the published patch, declaration order) |
| `tests/sdk-minimal.spec.ts` | `rows_test.go` (table pinned to the published patch; unique row ids) |

## Deviations

1. Same as `bundle/base`: the patch stays YAML for the host (it carries `!!js` config expressions);
   `Rows` is the same insert list as data, pinned by the test.
2. `sdk-minimal` is a standalone profile (no `dsh-base` layer), so its rows include the JSON-RPC server
   and startup entries this stage ports — `packages/sdk/server` and `packages/bundle/sdk-app`.

## 未移植（非宿主行为）

- Nothing host-behavioural: the package owns no host code.
