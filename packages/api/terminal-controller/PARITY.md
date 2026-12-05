status: done

# PARITY — packages/api/terminal-controller

DSH: `packages/api/terminal-controller` (`@deepseek-ai/dsh-api-terminal-controller`), Host half.
Loader row `@deepseek-ai/dsh-api-terminal-controller`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (nine Remote methods; `OpenForAgent`, `ReadScreen`, `InspectActivity`) |
| `src/agent.ts` | `agent.go` (`AgentTerminalError`, `AgentTerminalRequest`, `AgentTerminal`) |
| `src/screen.ts` | `screen.go` |
| — (`@xterm/headless`) | `vt.go` (Go-only minimal VT emulator, see 1) |
| `src/types.ts` | `types.go`, `screen.go` (screen request/page/mark) |
| `src/terminal.ts` | `terminal.go` |
| `src/stream.ts` | `stream.go` |
| `src/retention.ts` | `retention.go` |
| `src/shells.ts` | `shells.go` |
| tests (`controller`, `stream`, `retention`, `screen`, `terminal`) | `terminal_test.go`, `agent_test.go`, `screen_test.go` (selected + e2e on a real PTY); `TestDrainWaitsForReceivedOutput` is a Go-only regression for deviation 4 |

Not ported: `src/client/**`, `*.client.spec.ts`.

## Deviations

1. **Screen emulator.** No VT emulator dependency is allowed, so `vt.go` implements the subset that
   `screen.ts` reads from an xterm buffer: printable cells (East Asian wide via `x/text/width`,
   combining marks), auto-wrap with `isWrapped`, CR/LF/TAB/BS, cursor movement (CUU/CUD/CUF/CUB/
   CNL/CPL/CHA/VPA/CUP), ED 0–3, EL, ICH/DCH/ECH, IL/DL, SU/SD, DECSTBM, IND/NEL/RI, DECSC/DECRC,
   DECAWM, alternate screen (`?47`, `?1047`, `?1049`), bounded scrollback and markers that follow
   trimming. SGR/OSC/DCS/APC/PM/SOS are consumed and dropped; DSR queries are not answered (as in DSH,
   where emulator replies are not wired to the PTY). Resizing does not reflow: narrower rows keep their
   cells (same logical-line text), added rows come from scrollback first. Character widths follow the
   Unicode tables in `x/text`, not xterm's Unicode 6 table (emoji may differ). `tailWithin`
   approximates grapheme clusters (base rune + combining marks/variation selectors/ZWJ sequences).
2. **Snapshot screen.** DSH sends `@xterm/addon-serialize` output as `snapshot.screen`. The Go emulator
   drops attributes, so the snapshot stays a replay of the newest raw output (≈ `(scrollback + rows) ×
   (cols + 1) × 4` bytes, at least 64 KiB, cut on a UTF-8 boundary). A cut can fall inside an escape
   sequence of very long histories.
3. **Execution providers.** `subprocess` (`subprocess.Key`), `sandboxPolicy` (presence of
   `sandboxpolicy.Key`), `workingDirectory` (`workingdirectory.Key`: `Get(agent.Session())`,
   `Ensure(signal, agent)`) and `sandbox` are read from the Agent context at call time as in DSH;
   `Inject` is reduced to `typert`. Without a `sandboxPolicy` provider creates fail with DSH's
   "requires subprocess and sandbox policy providers" error; the e2e test mounts the real
   sandbox-policy and working-directory and creates a terminal.
4. **Async → blocking.** `changed` takes a `context.Context`; `release` is `func()` and logs its own
   failure. Operation ordering (DSH promise chain) is a mutex; Go mutexes are not strictly FIFO.
   `drain` is *stronger* than DSH's queue join: DSH's event loop delivers a PTY chunk in the same task
   that applies it, so joining the queue covers every chunk the process already wrote, while Go's
   reader goroutine can be descheduled between the provider read and the queue. `Drain` therefore also
   waits (bounded, `drainSettleBudget` = 100 ms) until the provider reports no output it has received
   but not delivered (`OutputPending`, the probe the persistent shell uses for its readiness poll), so
   `readScreen` never misses output written before the call. Providers without the probe keep DSH's
   exact join-only semantics. `agentWrite` keeps DSH's ordering (behind applied output) and does not
   wait for undelivered provider output.
   Consequence for the real-PTY tests: a shell emits a command's output and its newline in separate
   writes and the line discipline echoes typed input at the current cursor column, so input typed
   while the shell is still writing a line is echoed into the middle of it — exactly the hazard DSH
   avoids in its command-oriented path by typing only at the readiness prompt
   (`terminal-bash`: controlled `PS1` marker + `startup()`/send readiness). The controller has no such
   gate (an agent terminal is interactive: input must also reach a running command), so the e2e test
   synchronizes on the shell prompt (`waitPrompt`) instead of on output text, mirroring that contract
   with a `PS1` fixture marker.
5. **`agent` lookup.** Remote methods take the real `packages/core/agent` `Agent` resolved through the
   canonical `agent` lookup (wire `agentId`). Tests mount the real registry with `internal/agenttest`.
6. Agent terminal ids use `util/crypto.RandomUUID`.
