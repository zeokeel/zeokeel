status: done

# PARITY — packages/core/agent

DSH: `packages/core/agent` (`@deepseek-ai/dsh-agent` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-agent` → `&Plugin{}` (service `agents`, `Key`, `*AgentRegistry`; inject
`sessionProjections`). Declares the canonical `agent` lookup (`AgentLookup`, wire `agentId`) and
`agent` Context (`AgentContext`), and provides both while `typert` is live.

| DSH file | Go file |
| --- | --- |
| `src/types.ts` | `types.go` (`Agent`, lookup/context declarations, inbox and model-selection wire types) |
| `src/runtime-types.ts` | `runtime_types.go` (`AgentOptions`, `Model`, `Inbox`, `AgentStatus`, `PreStepDecision`, event names, payloads, typed `On*` helpers) |
| `src/dispatch.ts` | `dispatch.go` (`AgentCarrier`, `AgentEvents` Emit/Serial, `Waterfall`, `EmitAgentEvent`, `AssembleContextFor`, `OnEmit`/`OnSerial`/`OnWaterfall`) |
| `src/projection.ts` | `projection.go` (`turnBoundary` projection) |
| `src/model-selection.ts` | `model_selection.go` (`modelSelection` projection, `AgentModel`, `InstallModelSelection`) |
| `src/consumed-work.ts` | `consumed_work.go` |
| `src/archive-admission.ts` | `archive_admission.go` |
| `src/index.ts` | `index.go` (`AgentRegistry`, initiator scope, factory seam, `Plugin`), `package.go` |
| `tests/agent.spec.ts` | `agent_test.go` (all cases but two below; plus a scope-filter case) |
| `tests/agent-initiator.spec.ts` | `initiator_test.go` (all cases but the Promise ones below) |
| `tests/archive-admission.spec.ts` | `archive_admission_test.go` (every case, over the real workspace) |
| `tests/consumed-work.spec.ts` | `consumed_work_test.go` (every case; failure/stop/blocked claims are one table) |
| `tests/model-selection.spec.ts` | `model_selection_test.go` (every case) |
| — | `e2e_test.go` (the `agent` lookup over the real Gateway) |
| — | `internal/agenttest` (Go-only stub `Agent` and `Mount` for consumers' tests; DSH uses the agent-loop testkit) |

Not ported: `tests/verify-export-jsdoc.spec.ts` (TypeScript JSDoc lint), the agent.spec cases
"exposes the closed typed cancellation cause" (compile-time types) and "canonicalizes an already
traced Service" (JS Service tracing), the initiator cases about Promise identity, branded Promises,
`@@species` and cross-realm Promises, and `locale/*.json` (only `meta.title`).

## Deviations

1. **Initiator scope.** DSH uses AsyncLocalStorage. Go passes the initiator in a `context.Context`
   (`WithInitiator(c, agent, op)`, `RunWithInitiator[T]`, `CurrentInitiator(c)`). The drain waits on
   a `sync.Cond`; a teardown started from inside a boundary is recognised by goroutine id and
   excluded from its own drain, which mirrors DSH's "teardown initiator" exclusion.
2. **Explicit owners.** `Register(owner, agent)`, `SetFactory(owner, f)`, `Create(owner, opts)` and
   `Resume(owner, opts)` take the owning `cordis.Context` (DSH: the caller's traced `this.ctx`).
3. `Get(id)` returns `(Agent, bool)`. Methods return errors instead of throwing; messages are verbatim.
4. **Event containment.** `Emit` logs `agent event "<name>" listener threw|rejected: <error>`: a
   panic is "threw" and a returned error is "rejected".
5. **Waterfall prepend.** Prepended listeners use kernel v0.1.3 `OnWaterfallAsyncWithOptions`
   (`OnWaterfallWithOptions`, `OnPreStepPrepend`); `InstallModelSelection` is prepended as in DSH.
6. **Assembly context.** DSH augments `AssembleContext` with `agent`/`modelSelection`; Go stores them in
   `Extra["agent"]`/`Extra["modelSelection"]` (`AssemblyAgent`, `AssemblyModelSelection`).
7. The `model/selection` notice source is encoded without HTML escaping, so its bytes match DSH.
8. **Isolation bridge.** `OnEmit`/`OnSerial`/`OnWaterfallWithOptions` register through
   `scope.BridgeOptions`: the kernel listener is Global (the Go kernel compares isolation maps on
   dispatch and Cordis does not) while `admit` still applies DSH's carrier rule. Without it, an Agent
   preset row (`isolate` realm) never sees `agent/*` events; see `packages/core/scope/PARITY.md` 偏差 2.
