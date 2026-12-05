status: done

# PARITY — packages/account/deepseek-auth

DSH: `packages/account/deepseek-auth` (`@deepseek-ai/dsh-deepseek-auth` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-deepseek-auth`; service `deepseekAuth`; optional `credentials`, `deepseekAccount`,
`launchEnvironment`. No Remote methods (host-only, carries secrets).

| DSH file | Go file |
| --- | --- |
| `src/types.ts` | `types.go` |
| `src/index.ts` | `index.go` |
| `tests/harness.ts` | `auth_test.go` (`mount`, `planes`) |
| `tests/destinations.spec.ts`, `candidates.spec.ts`, `authorize.spec.ts` | `auth_test.go` |

## Deviations

- `connect(kind, route, connection)` takes the owner `cordis.Context` explicitly
  (`Connect(owner, kind, route, fn)`), since Go has no implicit current fiber; the connection is
  removed by an effect on that owner, as in DSH.
- The `DeepSeekAuthCandidate | DeepSeekAuthUnresolved` union is one struct with `Unresolved`/`Error`.
- The account dependency is the `AccountCredentials` interface under the `deepseekAccount` key (the
  real `*DeepSeekAccount` satisfies it), so tests stub it like `account-stub.ts`.
- Without a credentials service the API key falls back to the process environment through the
  credentials package resolver (DSH reads `process.env` directly); messages are verbatim.
- An aborted lookup returns `context.Cause(ctx)` instead of rejecting with `signal.reason`.
