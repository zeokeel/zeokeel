status: done

# PARITY — packages/context/tmux-context

DSH: `packages/context/tmux-context` (`@deepseek-ai/dsh-tmux-context` v0.2.3-alpha.3). Loader row →
`&Plugin{}` (inject `agents`, `sessionProjections`; optional `shell` read per step; Config
`refreshIntervalMs?`). Projection `tmuxContext` (stateVersion 1, nullable `{state,time}`); a
step-1 `agent/pre-step` listener runs one read-only `tmux display-message` (tty-matched against
`os.Getpid()`) and prepends a `tmux-context` snapshot message when the state changed.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`TmuxCommand`, `Projection`, `FoldReading`, `Plugin`) |
| `tests/tmux-context.spec.ts` | `tmux_context_test.go` (scripted `shell` executor) |

## Deviations

1. The listener is prepended as in DSH (kernel v0.1.3 `EventOptions.Prepend`). The activation-race cases (registration awaited by an in-flight step) do not apply: projection
   registration is synchronous.
2. Executor failures (`Resolve`/`Execute`/`Result` errors) are logged as the DSH warning
   `tmux location query failed: <message>; injecting no location this turn`.
3. Interval tests drive the `now` seam relative to the recorded event time.
