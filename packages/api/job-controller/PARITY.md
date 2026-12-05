status: done

# PARITY — packages/api/job-controller

DSH: `packages/api/job-controller` (`@deepseek-ai/dsh-api-job-controller`), Host half. Loader row
`@deepseek-ai/dsh-api-job-controller` → `&Plugin{}` (service `jobController`, inject `jobs`,
`typert`). It stays pending until a `jobs` implementation (`@deepseek-ai/dsh-jobs-local`) is
composed, exactly as in DSH; both rows are blank-imported in `apps/cli/plugins.go`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`job/list`, `job/follow`, `job/kill`) |
| `src/types.ts` | `types.go` (job vocabulary aliased from `packages/jobs/jobs`) |
| `src/rows.ts` | `rows.go` |
| `src/observe.ts` | `observe.go` |
| `src/wake.ts` | `wake.go` |
| `tests/{rows,observe,kill}.host.spec.ts` | `job_controller_test.go` (selected cases, e2e) |

Not ported: `src/client/**`, `*.client.spec.ts`, `tests/built-lib.e2e.ts`.

## Deviations

1. Registry `get`/`readAt`/`kill` return errors instead of throwing; `job/not-found` messages use
   JavaScript `String(error)` (`<ErrorName()>: <message>`, else `Error: <message>`).
2. Byte lengths are Go string lengths (UTF-8), matching `Buffer.byteLength`.
