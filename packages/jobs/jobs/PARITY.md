status: done

# PARITY — packages/jobs/jobs

DSH: `packages/jobs/jobs` (`@deepseek-ai/dsh-jobs` v0.2.3-alpha.3). Abstract service seam
(`ctx.jobs`, `ServiceName`/`Key`); no Loader row (DSH's default export refuses to load directly —
compositions load `@deepseek-ai/dsh-jobs-local`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`JobRegistry` interface, `Provide`) |
| `src/archive-admission.ts` | `archive_admission.go` |
| `src/brand.ts` | `brand.go` |
| `src/error.ts` | `error.go` |
| `src/types.ts` | `types.go` |
| `src/view.ts` | `view.go` |
| `tests/error.spec.ts`, `tests/archive-admission.spec.ts`, `tests/service.spec.ts` | `jobs_test.go` |

Not ported: compile-time type probes in `service.spec.ts`, and the "mounting the abstract seam
directly fails" case (Go has no abstract class; there is nothing to mount).

## Deviations

1. **Abstract class.** `JobRegistry` is a Go interface. DSH's constructor (`super(ctx, 'jobs')` +
   `installJobArchiveAdmission`) is `Provide(ctx, registry)`, which every implementation calls.
2. `events` is the method `Events()`; `JobHooks.done` (a Promise) is `Done func() (JobOutcome, error)`;
   `JobOutputSource` is a struct with a `Read` func; `wait`'s `AbortSignal` is the leading
   `context.Context`. Methods return errors instead of throwing.
3. Optional strings (`reason`, `channel`) use `""` for absent; optional view fields are pointers.
4. A producer `kill` failure during archive stop is logged as `String(error)`; a panic is contained
   the same way.
