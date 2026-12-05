status: done

# PARITY — packages/goal/command-goal

DSH: `packages/goal/command-goal` (`@deepseek-ai/dsh-command-goal` v0.2.3-alpha.3). Loader row →
`&Plugin{}` (name `command-goal`, inject `commands`, `goals`): registers `/goal` (input hint
`[<objective>|clear|edit <objective>|pause|resume]`, attachments allowed). No service, no Remote.
The web-app profile disables this row (`command-goal: disabled: true`); the base bundle enables it.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `tests/command-goal.spec.ts` | `command_goal_test.go` |

## Deviations

1. The handler reads `ctx.goals` through a small `goalDomain` interface (the methods it calls);
   DSH's `vi.spyOn(goals, 'get')` cases use a wrapper over it.
2. The attachment cases drive the handler with already-admitted attachment blocks; the executor's
   admission (attachment store, file receipts) belongs to `commands` and is tested there.
3. The closed-union `assertNever` backstops have no Go counterpart; an unknown parsed kind returns
   an error.
