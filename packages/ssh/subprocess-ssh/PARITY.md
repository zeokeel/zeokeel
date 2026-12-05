status: done

# PARITY — packages/ssh/subprocess-ssh

DSH: `packages/ssh/subprocess-ssh` (`@deepseek-ai/dsh-subprocess-ssh` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-subprocess-ssh` (`Plugin`, name `SshSubprocessRuntime`, inject `ssh`), provides
`ctx.subprocess` (`subprocess.Key`). Not in any bundled profile.

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/index.ts` | `index.go` |
| — (Node `PassThrough`/`Duplex`) | `stream.go` |
| `tests/process-behavior.spec.ts`, `tests/stream-wait-lifecycle.spec.ts` | `process_behavior_test.go` |
| `tests/terminal-behavior.spec.ts`, `tests/lifecycle.spec.ts`, `tests/shell-discovery.spec.ts` (scripted) | `terminal_behavior_test.go` |
| `tests/shell-discovery.spec.ts` (real helper, via `ssh/tests/fixtures/helper.ts`) | `helper_e2e_test.go` |
| — (test double of the `ssh` service, `duplexPair`) | `fake_test.go` |

`helper_e2e_test.go` runs a real `ssh.SshConnection` whose OpenSSH master is replaced (through
`ssh.Internals`) by the in-process Go helper over pipes, `-O forward` mapped to direct unix-socket
dials, and real TLS-PSK stream authentication. It mounts fs-ssh, sandbox-ssh and this plugin, and
covers the PTY (TERM, resize, `stty size`), an ordinary process (stdin pipe, stdout pipe, collected
stderr, exit code), remote filesystem round trips and remote sandbox confinement. No host is contacted.
Tests are `linux || darwin` (socketpair and the POSIX helper).

## Deviations

1. `Connection` interface (`Request`, `ConnectStream`, `Dispose`) is the Go seam for DSH's `ssh` test
   doubles; `*ssh.SshConnection` implements it.
2. Node streams become a buffered pass-through: writes to stdin/control never block before the SSH
   stream exists (as PassThrough buffering). `Control()` additionally implements `CloseWrite()`
   (Duplex `end()`); `Close()` destroys both directions.
3. `drainOutput` waits for piped/inherited output to finish *arriving* (or a consumer `Close`), bounded
   by `graceMs`; DSH waits for the readable `end` event, which also requires consumption. Buffered
   output stays readable after `Done`.
4. A remote output stream that closes without EOF ends the public stream (Node leaves it open until
   the done path destroys it).
5. Disposal is the effect cleanup `Dispose() error`; unconfirmed cleanups return
   `*ssh.AggregateError("SSH process cleanup could not be confirmed")`, which `Apply` logs through
   `ctx.Logger().Error` (DSH: the rejected effect is logged by cordis). `RemoteCleanupError` embeds
   `ssh.AggregateError`.
6. Not ported: DSH's "non-Error transport rejection" normalization (Go errors are always errors; the
   test checks that stream consumers receive the done error instead) and the `getEventListeners`
   listener-leak assertions (Go uses goroutines/`context.AfterFunc`, nothing to count).
7. **The terminal's merged abort signal is released** (AUDIT-2026-12-03 #16).
   DSH builds `AbortSignal.any([spec.signal, lifetime])` and detaches its
   `abort` listener when the terminal terminates; a Go `WithCancelCause` child
   plus `context.AfterFunc(lifetime, …)` would instead stay attached for every
   terminal ever spawned. `mergeTerminalSignal` returns the composite with a
   release that stops the lifetime watcher and cancels the child; it is installed
   on the handle before publication and run once from the successful
   `Terminate` path (or immediately when allocation fails).
   Tests: `TestMergedTerminalSignalWatchesBothSourcesThenReleases`,
   `TestTerminationReleasesTheMergedTerminalSignal`,
   `TestTerminalWithoutCallerSignalSharesTheProviderLifetime`.
8. A terminal that is never terminated and whose caller never aborts keeps the
   composite alive until the provider lifetime ends: the handle only releases it
   on `Terminate`, matching DSH, whose listener also lives until one of the
   sources aborts.
