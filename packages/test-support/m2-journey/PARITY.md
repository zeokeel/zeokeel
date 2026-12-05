status: done

# PARITY — packages/test-support/m2-journey

**Go-only test glue: this directory has no DSH counterpart.** DSH keeps the
equivalent end-to-end expectations in its per-package host specs and in
`apps/web/tests/*.e2e.ts`, which drive a composed host from outside. Here the
same job is done once, at the milestone level: HANDOFF.md §3 阶段 1.8
("M2 端到端").

## What this package is

One composition of the **real** host and three journeys over it:

| Layer | What is mounted |
| --- | --- |
| Transport | `internal/gatewaytest` — real webserver, launch-token login, credentials-local, client-connection, typert registry, api-gateway (real HTTP + real `/api/remote.mux` WebSocket) |
| Session | `core/session`, `session/session-projection`, `session/session-persistence-jsonl`, `session-query`, `session/working-directory`, `session/session-title` |
| Agent | `core/agent`, `core/agent-loop`, `core/agent-default-model`, `core/system-prompt` |
| Tools | `core/tools`, `core/tool-registry-native`, `shell/tool-bash-persistent` (real `bash` tool) |
| Shell | `terminal`, `terminal/terminal-bash` (real PTY), `subprocess/subprocess-local`, `shell/bash-sandbox` (`ctx.shell`) |
| Sandbox | `sandbox/sandbox-local` (real bubblewrap / Landlock), `sandbox/sandbox-policy` |
| Approval | `interaction/user-approval` (`policy: ask`), `interaction/permission-presets` (base bundle's preset table) |
| Remote | `api/session-controller`, `api/remote-access`, `interaction/commands`, `client/file-upload` |

Only the model is scripted (`scriptedAdapter`, the shape of DSH
`packages/test-support/agent-loop-testkit`'s mock adapter, written for this
package): DSH decision D13 requires the no-key path to run a fake adapter.

## Tests

| Test | What it asserts |
| --- | --- |
| `journey_test.go` `TestM2JourneyCreatePromptBashApprovalTurnEnd/compression={zstd,none}` | `session/create` → `session/follow` (attached first) → `session/prompt` → streamed reply → `bash` tool call → approval rejected (command must not run) → approval granted (command runs, file lands) → `turn/end`; the follow wire shape (`snapshot` opening, gap-free `event` frames, `assistant-stream` start/chunk/end, `assistantStream` baseline); the `approval/asked` → `approval/decided` audit pair in session order; the durable artifact exists, and a **fresh** `session-persistence-jsonl` instance reopens it and replays every event and both messages; `session/state` afterwards |
| `sandbox_test.go` `TestM2JourneyBashRunsConfinedByTheRealSandbox` | the model's `bash` call runs on a real PTY whose argv was confined by the **real** `sandbox-local` at `workspace-write`: a write inside the workspace lands, the same command's write beside it is refused by the kernel (`Read-only file system`), leaves no file, and the tool result carries `[Command finished with exit code 1]` |
| `live_test.go` `TestLiveM2Journey` (`//go:build live`) | the same journey against the real `llm-deepseek` provider (`deepseek-official`). Skips when `DEEPSEEK_API_KEY` is unset; the key is only read from the environment and never logged, written or echoed |

`tools/e2e/dsh-reads-zeokeel-session.sh` (optional, outside `go test`) proves
the disk-face interoperability: the **published** DSH binary boots with
`DSH_HOME` set to the home this journey wrote, lists the session through
`session/list` (`blank: false`, `formatStatus: current`) and replays it through
`session/events`.

## Deviations

1. **The approval ask comes from a test-support `tools/pre-execute` gate.** In
   DSH the tool that owns per-call escalation approval for `bash` is
   `@deepseek-ai/dsh-tool-bash` (`packages/shell/tool-bash`, escalation +
   `ctx.approval`), which is not ported yet (HANDOFF §3 阶段 3).
   `tool-bash-persistent` has no approval by design. The gate returns the
   pipeline's own `{kind:'ask'}` decision — the mechanism DSH's policy hooks
   use in production (`experimental/auto-review`, `hooks-claude-code`) — so
   everything downstream of the ask is real: `core/tools`
   `ToolExecutionPipeline.serviceAsk`, the real `user-approval` service and its
   turn-enclosed `approval/asked`/`approval/decided` audit pair, the real
   preset-owned approval policy, and the real dispatch refusal
   (`the user rejected tool "bash"`, `APPROVAL_REJECTED`). What is therefore
   **not** covered: a `sandbox_permissions` per-call **escalation** widening
   (`sandbox.WIDER_MODES` → wider retry), which needs `tool-bash`.
2. **`bash` is the persistent PTY tool, not the foreground tool.** The task
   allows either. The sandbox is still real: `terminal-bash` resolves the
   Session's policy from `sandboxPolicy` and confines the PTY argv through
   `ctx.sandbox` (`sandbox-local`), so the shell runs under bubblewrap (or
   Landlock when bwrap is unavailable) for its whole lifetime —
   `TestM2JourneyBashRunsConfinedByTheRealSandbox` proves it.
3. **Scratch directories are not under `/tmp`.** `bwrap --tmpfs /tmp` replaces
   `/tmp` for a `workspace-write` shell, so the journey writes into
   `t.TempDir()` (GOTMPDIR) and skips with a clear message when the harness
   puts it under `/tmp`.
4. **Both artifact encodings are covered.** DSH's shipped default is
   `compression: zstd`; an uncompressed `.jsonl` artifact is rejected by the
   published host ("configured for compression zstd"). The journey therefore
   runs `zstd` (what `tools/e2e` hands to DSH) and `none` (readable evidence)
   as subtests; both replay identically through the persistence API.
5. **The host locale is `zh_CN`**, so the sandbox test pins `LC_ALL=C` before
   the confined command to keep the kernel's refusal text ASCII, as DSH's own
   bash suites do.

## Not ported

No host behavior is missing: this directory adds no product code. Its scope is
the milestone's end-to-end evidence, not a feature.