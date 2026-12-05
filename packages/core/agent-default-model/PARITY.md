status: done

# PARITY — packages/core/agent-default-model

DSH: `packages/core/agent-default-model` (`@deepseek-ai/dsh-agent-default-model` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-agent-default-model` → `Plugin{}`; service `agentDefaultModel`
(`Key`, `*AgentDefaultModelConfig`). No Remote methods.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (+ `package.go`) |
| `tests/agent-default-model.spec.ts` | `agent_default_model_test.go` (all three cases) |

## Deviations

- The Service class is a plain struct provided by `Plugin.Activate`; `ctx.fiber.entry` is the
  Loader entry bound through `loader.EntryAware` (nil when mounted outside a Loader → saves are
  no-ops, as DSH's `entry === undefined`).
- `saveSelection` is synchronous and returns the edit's error; saves are chained FIFO in
  submission order (DSH promise chain), a failed save does not block later ones.
- Absent `reasoningEffort` is `""` in `agent.ModelSelection` (the Go convention for absent).
- `settings.configure({ auto: false })` → `settings.ConfigurePresentation`.
- `editConfig` is a package-level test seam standing in for the spec's `vi.spyOn(editor, 'edit')`.

## Not ported (not host behavior)

- README/locale files (descriptive metadata only; served from the npm build).
