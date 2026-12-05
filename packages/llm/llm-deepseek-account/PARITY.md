status: done

# PARITY — packages/llm/llm-deepseek-account

DSH: `packages/llm/llm-deepseek-account` (`@deepseek-ai/dsh-llm-deepseek-account` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-llm-deepseek-account` (DSH `name` `llm-deepseek-account`). It injects
`llm` and `deepseekAuth` and owns the route `deepseek-account`. No service, no Remote methods.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`, `package.go` |
| `src/config.ts` | `config.go` |
| `src/account-tasks.ts` | `account_tasks.go` |
| `tests/config.spec.ts` | `config_test.go` (all cases) |
| `tests/account-tasks.spec.ts` | `account_tasks_test.go` |
| `tests/provider.spec.ts`, `account-quota.spec.ts`, `account-signout.spec.ts` | `provider_test.go` (selected cases, httptest deployment) |

## Deviations

- `settingsNs` is the Loader entry id (`loader.Locate(ctx.Fiber())`), falling back to `name`
  (DSH `ctx.fiber.entry?.options.id ?? name`), as in llm-deepseek-api-key.
- `deepseekAuth.connect` takes the plugin context as owner (no labeled effect).
- `agents` and `deepseekAccount` are read through structural interfaces (`AgentLister`,
  `RunningTaskReporter`) under the DSH service names, like deepseek-auth's `AccountCredentials`.
- `onRequestError` is synchronous (`credential.Reject()` is synchronous in Go); `instanceof LlmError`
  is a direct `*llm.LlmError` type check.
- `modelOverrides` resolve in sorted id order (a Go map has none); the first invalid id reported
  can differ from DSH when several are invalid. The "is invalid" message keeps JS `String(error)`'s
  `Error: ` prefix.
- `console.warn(LOG_TAG, problem)` → one stderr line `"[llm-deepseek-account] <problem>"`
  (`warnLine` seam). `HTTPClient` / `listingLoader` are test seams; tests never contact the API.

## Not ported (not host behavior / covered elsewhere)

- `tests/provider.spec.ts` — `publishes an account badge removal after the default idle refresh
  interval` and `aborts an in-flight listing request when the plugin is disposed`: **covered
  elsewhere** by the listing cache's own tests in `packages/llm/llm-deepseek`
  (`TestListingCacheAutomaticRefresh`, `TestListingCacheCallerAbortAbandonsOnlyItsWait`,
  `TestListingCacheDisposeAndInvalidate`, `TestListingCacheStaleRefreshAndFailingStreak`); this
  package only forwards the cache to the provider directory.
- `tests/account-signout.spec.ts` — `ends an open request at sign-out in a composition without
  Agents, which has no task to end` and `does not send a request whose credential was signed out
  before dispatch` — **covered elsewhere** by `TestWithdrawnCredentialEndsResponse`,
  `TestPreWithdrawnCredentialIsTransportFailure` and `TestConsumerStopAbortsResponse` in
  `packages/llm/llm-deepseek/adapter_test.go`.
- `tests/account-signout.spec.ts` — `reports a provider failure that arrives after the sign-out as the
  sign-out, without rejecting the token` and `ends the running account tasks when the rejection of its
  token signs the account out` — **covered here** by
  `TestProviderFailureAfterSignOutReportsTheSignOutAndEndsTasks` (asserts
  `ACCOUNT_SIGN_IN_REQUIRED`, that `rejected` stays empty, and that only the running account task gets
  the `deepseek-account/signed-out` cancel) and `TestCancelsRunningAccountTasksAndDetachesWithOwner`.
- `tests/account-quota.spec.ts` — `reports an in-band account balance stream error as ACCOUNT_QUOTA`:
  **covered at both levels** — the in-band `insufficient_balance` classification by
  `ProviderError`'s case in `packages/llm/llm-deepseek/stream_test.go`, and the account-route mapping
  (`402` → `ACCOUNT_QUOTA`, `401` → `ACCOUNT_TOKEN_INVALID` plus credential rejection) by
  `TestAccountQuotaAndTokenRejection` here.
- README/locale files (descriptive metadata only; served from the npm build).
- `settingsNs` is the owning entry's own `options.id`
  (`loader.LocateLocalID(ctx.Fiber())`), falling back to `name` — DSH's
  `ctx.fiber.entry?.options.id ?? name`. 运行时对照（`docs/REMOTE-MATRIX.md`）发现早先用的
  `loader.Locate`（uid）在 `include` 里会带出 `include:` 前缀，于是
  `llm/listConfigurableProviders` 的 `settingsNs` 是 `include:llm-deepseek` 而不是
  `llm-deepseek`，连带 `session/initializeDefaultModel` 在「有环境凭据」时误判为没有 key
  而报 `session/provider-models-unavailable`（DSH 成功）。
