status: done

# PARITY — packages/ssh/sandbox-ssh

DSH: `packages/ssh/sandbox-ssh` (`@deepseek-ai/dsh-sandbox-ssh` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-sandbox-ssh` (`Plugin`, name `SshSandboxProvider`, inject `ssh`), provides
`ctx.sandbox` (`sandbox.Key`). Not in any bundled profile.

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/index.ts` (incl. the strict `factsSchema`) | `index.go` |
| `tests/provider.spec.ts` | `provider_test.go` (all cases) |

Real confinement is exercised end to end in `packages/ssh/subprocess-ssh/helper_e2e_test.go`: the
helper selects the host backend (bwrap/Landlock via sandbox-local), the confined argv runs through the
SSH subprocess provider, read-only denies a workspace write and workspace-write permits it.

## Deviations

1. `Connection` interface is the Go seam for DSH's `ssh` test double; `Plugin.Activate` uses the real
   `*ssh.SshConnection`.
2. Cancellation returns `context.Cause(ctx)` (DSH `signal.throwIfAborted()`); every other failure is
   `SandboxUnavailableError(policy.mode, message)`. A non-Error rejection (DSH's string case) cannot
   occur in Go.
3. `allowedExitCodes` is validated element by element: DSH's schema is
   `z.array(z.number().int())`, so `null` (or a non-number) member is rejected
   with `Invalid input: expected number at allowedExitCodes`. Decoding straight
   into `[]float64` would have accepted `[null]` as `[0]` (AUDIT-2026-12-03 #16);
   `TestRefusesNullAllowedExitCodes` covers `[null]`, `[1, null]`, `["1"]` and a
   `null` array.
