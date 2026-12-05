status: done

# PARITY — packages/sandbox/sandbox-policy

DSH: `packages/sandbox/sandbox-policy` (`@deepseek-ai/dsh-sandbox-policy` v0.2.3-alpha.3). Loader row →
`&Plugin{}` (inject `sessionProjections`; optional `systemPrompt`, optional `workingDirectory` read
at resolve time; Config `{mode = 'read-only', workspaceRoot?, additionalWritableRoots = []}`),
service `sandboxPolicy` (`Key`, `*SandboxPolicyService`). No Remote methods. Projection
`sandboxMode` (stateVersion 1, host-only); runtime context `sandbox:policy`
(order `SANDBOX_POLICY`); log-only event `sandbox/mode`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Resolve`, `RegisterWritableRoot`, `OverrideOf`, `DefaultMode`/`WorkspaceRoot`/`AdditionalWritableRoots`, `RenderPolicyContext`, `ModeDefinition`, `Plugin`) |
| `src/session-mode.ts` | `session_mode.go` (`EventMode`, `ModeData`, `SANDBOX_MODES`, `SetSandboxMode`) |
| `tests/policy.spec.ts` | `policy_test.go` (every case) |
| `tests/workspace-root.spec.ts` | `policy_test.go` (both cases, real git worktree + fs-local + working-directory) |
| `tests/admission.spec.ts` | — (needs the unported agent loop; see "Not ported") |

## Deviations

1. `Resolve(SandboxPolicyRequest{Session, Mode})` returns `(policy, error)`; `Mode == ""` means no
   approved override. The invalid-session-root failure is `*sandbox.SandboxInvalidRootError`.
2. "Frozen" root lists become detached copies: every resolved policy carries its own slice.
3. `RegisterWritableRoot(owner, session, directory)` takes the owning context explicitly (DSH: the
   Cordis caller proxy) and returns the effect's `*cordis.Disposer`.
4. The per-Session registration `WeakMap` is a map whose entries vanish when the last grant is
   disposed (grants are always effect-owned, so they cannot outlive their owners).
5. `SetSandboxMode` returns the append error.
6. A `Resolve` failure inside the `sandbox:policy` text provider panics (DSH: throws out of the
   provider).

## 未移植（非宿主行为 / not host behavior）

- `Object.isFrozen` assertions in `tests/admission.spec.ts` (the streamed request's messages, and every
  message, being frozen) — JavaScript immutability semantics; Go has no `Object.freeze` and messages are
  value types (see Deviation 1). The substantive half of that listener — the streamed request carrying
  exactly `Session.DeriveMessages()` — is asserted instead.

## Ported since the agent-loop landed

`admission_test.go` ports the whole of `tests/admission.spec.ts`:
`describe.each(['pre-step', 'prepareCall']) × it.each([false, true])('admits current directory and
permissions with optional context')` — four cases. Each one boots the loop (dependencies mounted
directly rather than through `packages/test-support/agent-loop-testkit`, because this package is
imported by `core/tool-registry-ptc` and the testkit imports that package) with
`workingDirectory: true`, changes the working directory, the sandbox mode and the approval policy
either in `agent/pre-step` or inside the adapter's `prepareCall`, and asserts on the request the model
actually received: one `runtime-context` snapshot naming the *selected* directory (not the header cwd)
and, only when `includeRuntimeContext` is on, the fresh `danger-full-access` policy and the "approval
prompts are enabled" sentence (never the stale `read-only`/disabled ones); plus
`workingDirectory.get(session) == selected`, the session header cwd unchanged, exactly one user
message, and `turn/end` reason `completed`.
