status: done

# PARITY — packages/interaction/action-cards

DSH: `packages/interaction/action-cards` (`@deepseek-ai/dsh-action-cards` v0.2.3-alpha.3). Loader row
(web-app profile, id `action-cards`) → `&Plugin{}` (inject `agents`, `sessionProjections`,
`remoteAccess`; Config `{enabled: boolean = true, volatile}`), service `actionCards` (`Key`,
`*ActionCards`), Remote `actionCards/act` (`agent` lookup → wire `agentId`, `cardId`, `verb`,
optional `payload`; result union `accepted|settled|refused|unconfirmed`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`ActionCards`: `Register`, `Record`, `View`, `Act`, `SkillProvider`, `StatusMessages`; `agent/pre-step` listener; `Plugin`) |
| `src/projection.ts` | `projection.go` (`InitState`, `ApplyEvent`, `WireView`, `DecodeState`; `Projection()` definition) |
| `src/fence.ts` | `fence.go` (`ActionCardFences`) |
| `src/types.ts` | `types.go` |
| `tests/fence.spec.ts` | `fence_test.go` (every case) |
| `tests/projection.spec.ts` | `projection_test.go`, `checkpoint_test.go` (every case; checkpoint/restore over the real registry) |
| `tests/act.spec.ts` | `act_test.go` (every case except the remoteAccess spy: owner access is exercised instead) |
| `tests/status.spec.ts` | `status_test.go` (every case, through the real `agent/pre-step` waterfall; snapshot text verbatim) |
| `tests/skills.spec.ts` | `skills_test.go` |
| `tests/fixture.ts` | `fixture_test.go` (real `agents` and `sessionProjections`; `internal/agenttest` stub Agents instead of the agent-loop testkit) |
| — | `e2e_test.go` (real Gateway and `agent` lookup) |

## Dependencies

`agents`, the `agent` lookup and `agent/pre-step` come from `packages/core/agent`; the projection is
registered with the real `sessionProjections` registry. Writing verbs read the optional
`sandboxpolicy.Key` and refuse as `read-only` when `Resolve({session}).Mode` is `read-only`; a
`Resolve` failure is returned from `Act` (DSH: thrown).

## Deviations

1. Kind details are validated by a Go func (`Details(raw) (typed, ok)`, DSH: zod schema); fields are
   `json.RawMessage`, so member order survives into the Session log.
2. Methods take explicit context (`Register(ctx, kind)`, `Act(invocation, …)`) and return errors
   instead of throwing; messages are verbatim.
3. Proposal/decision maps are Go maps (DSH: insertion-ordered objects); the status notice orders
   receipts by their record seq.
4. `loader/volatile-update` is not emitted by the Go loader; `InvalidateSkills()` is the hook, and
   `enabled` is read through its `*cosmokit.Volatile` on every listing.
5. Stopping check: the owner fiber's own state plus the drain flag (DSH also walks ancestors).
6. The `agent/pre-step` listener is prepended as in DSH (kernel v0.1.3 `EventOptions.Prepend`).
7. A kind's `Reconcile`/`Act` receive a `context.Context` carrying the Agent's initiator scope
   (`coreagent.RunWithInitiator`; DSH: AsyncLocalStorage). Coalesced operations start from
   `context.Background()`, so one caller's cancellation does not end the shared operation.
8. `ActionCardState.View` is a pointer shared across internal-only changes, so the wire view keeps its
   identity (DSH `view: state => state.view`). `DecodeState`/`validateView` hand-check DSH's zod
   `stateSchema`/`viewSchema`.
