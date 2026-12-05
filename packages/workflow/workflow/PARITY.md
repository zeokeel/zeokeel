status: done

# PARITY — packages/workflow/workflow

DSH: `packages/workflow/workflow` (`@deepseek-ai/dsh-workflow` v0.2.3-alpha.3). Abstract service
seam (`ctx.workflowEngine`, `ServiceName`/`Key`); no Loader row.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`WorkflowEngine`, `WorkflowError`, `IsFatalWorkflowError`, event names, `EmitWorkflowEvent`, typed `On*` listeners, `Provide`) |
| `src/types.ts` | `types.go` |
| `src/runtime-types.ts` | `runtime_types.go` |
| `tests/workflow.spec.ts` | `workflow_test.go` (every case but the default-export identity check) |

## Deviations

1. **Abstract class.** `WorkflowEngine` is an interface; `super(ctx, 'workflowEngine')` is
   `Provide(ctx, engine)`. The protected `emitWorkflowEvent` is the package function
   `EmitWorkflowEvent(engineCtx, name, args...)`.
2. **Containment.** Listeners registered through `OnStart`/`OnPhase`/… are contained per listener:
   a panic logs `workflow: <name> listener threw: …`, a returned error (DSH: a rejected Promise)
   logs `… listener rejected: …`, and a value whose rendering panics logs
   `[unrenderable thrown value]`. Raw `ctx.On` listeners are outside this containment.
3. `WorkflowRun.result` (a Promise) is the blocking `Result()`; `cancel(reason?)` takes `""` for
   absent; `WorkflowError`'s `{ fatal }` option is the `Fatal` field (default true).
4. Optional strings in the vocabulary use `omitempty` (`""` = absent).
