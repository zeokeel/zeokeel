status: done

# PARITY — packages/account/deepseek-account

DSH: `packages/account/deepseek-account` (`@deepseek-ai/dsh-deepseek-account` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-deepseek-account`; service `deepseekAccount`, Remote namespace `account`,
inject `credentials`, `authorization` (+ webserver middleware for the sign-in callback).

| DSH file | Go file |
| --- | --- |
| `src/types.ts` | `types.go` (wire types, strict `AccountClientMetadata` codec, event names) |
| `src/protocol.ts` | `protocol.go` (+ Go-only `validate.go`, `search_params.go`) |
| `src/details.ts` | `details.go` |
| `src/notifications.ts` | `notifications.go` |
| `src/logout.ts` | `logout.go` |
| `src/client-metadata.ts` | `client_metadata.go`, `device*.go` (Node `os`/`process` stand-ins) |
| `src/index.ts` | `index.go` (service), `remote.go` (Remote registration) |
| `tests/account.spec.ts` | `account_test.go`, `spec_login_test.go`, `spec_lifecycle_test.go`, `spec_usage_test.go`, `spec_details_lifecycle_test.go`, `spec_deployment_test.go`, `spec_provider_test.go` |
| `tests/remote.spec.ts`, `client-headers`, `logout` | `remote_test.go` (+ e2e through the real gateway, `account/watch` frame byte-equal to `testdata/dsh/boot-empty-home.ndjson`) |
| `tests/notifications.spec.ts` | `notifications_test.go`, `notifications_race_test.go` |
| `tests/diagnostics.spec.ts` | `diagnostics_test.go` (every case) |
| `tests/details.spec.ts` | `spec_usage_test.go`, `remote_test.go` (`TestProfileProjection`) |
| `tests/origins.spec.ts` | `spec_origins_test.go` |
| `tests/account-stub.ts`, mocked service methods | `credentials_fixture_test.go` (a test-local provider over a real credentials-local provider) |
| `tests/authorization-response.spec.ts` | `remote_test.go` (`TestRecognizesInvalidAuthorization`) |

## Ported spec groups

- **Sign-in flow** (`spec_login_test.go`): the total sign-in deadline (expiry, cleared `authorizeUrl`,
  no exchange, remote cancel with the initialization payload ID), an exchange result received after
  the deadline, the attempt identity captured by its initiating call (client headers per request),
  a device record of the wrong kind (fails before the exchange), callbacks with a missing state and
  callbacks arriving during the exchange (400/410), an invalid `authorize_id` (protocol), the
  initialization/exchange payload field tables, a callback connection that closes during the
  exchange (the attempt still settles and the shared server keeps serving), the failed web tab
  (nonce-bound CSP, `window.close()`, a retry after the failure), and a sign-in whose shared
  callback server is absent (protocol).
- **Credential lifecycle** (`spec_lifecycle_test.go`, `spec_details_lifecycle_test.go`): a credential
  snapshot without a profile query, a snapshot while the profile read is pending, an identity read
  from a replaced credential withheld, a pending read dropped by sign-out, a cached identity kept
  only for its own grant, the last identity reused without another query, a pending sign-in cancelled
  when the stored grant is rejected, inference-rejected tokens (published `session-expired` then
  `signed-out`, no Platform request; a replacement login kept; a rejection while signed out ignored),
  no credentials after sign-out or disposal, identity watchers notified only when
  `includeIdentityChanges` is set, and the detail rejection matrix (HTTP 401 and code 40003 clear the
  grant for profile and balance; 403/500 retain it; simultaneous rejections coalesce into one
  removal and one `session-expired`; an older rejection never removes a replacement grant).
- **Badge/usage** (`spec_usage_test.go`): the big.js wallet grammar (`0E-16`, `1e+3`, `.5`, `1.`,
  `-0.00` and eleven rejected forms), malformed wallets failing independently of the profile, the
  balance deadline with profile queries still available, the profile returned while the balance is
  pending, the exchange user for the first profile read, masked contacts preserved verbatim, and
  the embedded frontend selector in the Platform session.
- **Notifications** (`notifications_test.go`, `notifications_race_test.go`): the whole
  `notifications.spec.ts` — the wire grammar (`next_poll_after` boundaries and polling delay, string
  IDs across list/content/events, action targets and business data, message expiry separate from the
  display deadline, the malformed-entry skip log with its `index`, an empty batch), the request
  shape (client identity headers without a profile preflight, grant and locale on list/content/events
  with their JSON body, the exact content query, no identity queries for notifications, no cached
  identity from another grant, identity left unknown), the outcomes (signed-out without a request,
  401 expiry for the read and the acknowledgement with one `session-expired`, 500 kept as a retryable
  network failure, the `NOTIFICATION_NOT_FOUND` envelope as protocol, an unacked `false` accepted,
  mismatched or malformed content, content 401/500), and the credential races (a queued credential
  change ahead of a later profile snapshot, an opening snapshot invalidated by a replacement or an
  abort during the read, list/content/display responses discarded when the credential changes during
  the response, a 401 ignored when a replacement overlaps the response).
- **Diagnostics** (`diagnostics_test.go`): every `diagnostics.spec.ts` case on its exact message and
  fields — browser-page mapping to the development origin with the query bytes preserved and the
  rejection table, the business-code / transport / invalid-envelope / oversized / invalid-JSON /
  missing-envelope / broken-stream rejections without any response value, the browser-URL rejection
  rule fields, silence on every successful request, the 401 and code-40003 error lines without the
  credential or body, the skipped-notification line without notification data, caller cancellation
  silence at every stage, request timeouts reported once without the raw exception, and the profile
  schema rejection without profile values.
- **Deployment headers and callbacks** (`spec_deployment_test.go`): reserved/duplicate/malformed
  header rejection without disclosing values, deployment cookies on every Platform request and never
  in account state, the account-header cookie overlay on detail requests only, cookie merging
  without base cookies, the redirect that must not forward cookies, caller metadata winning over
  deployment identity headers (with the deployment values kept in the session), and a login
  completed through a local TCP forward on the browser-visible port.
- **Origins** (`spec_origins_test.go`): only notification APIs use the Harness origin while account
  APIs, portal links, the session and the grant stay on the Platform origin; a private origin with a
  notification override (grant kept, deployment and account headers on the notification request); an
  invalid notification origin rejected during initialization.
- **Test-local credential provider** (`spec_provider_test.go`, `credentials_fixture_test.go`): the
  cases whose DSH fixture replaces methods of the mounted credentials service — a failing credential
  commit (callback 204, attempt `storage`), a failing local expiry removal (grant retained, retry
  succeeds), the grant re-check before expiry removal (invalidated / missing / other kind / other
  token / other issuer / profile), reads invalidated before the grant lookup returns, a cached
  identity withheld from a grant it was not read with, a held local sign-out that the next
  authorization waits for, disposal during local removal (no remote logout), a held commit that
  cancellation and disposal wait for, a completed login cleared from snapshots while deletion
  settles, two sign-outs sharing one removal and one remote logout, a restart settling the previous
  attempt (and a refused restart after disposal), a credential released just before its sign-out
  being withdrawn, and bounded failed logout retries that neither restore the grant nor delete a new
  login.

## 未移植

无。

## 未移植（非宿主行为）

- vitest module/object mocks (`vi.spyOn` on the mounted credentials service, on
  `account.getState`, on `globalThis.fetch`, on a `Response` body reader) are test装置 only. Their
  behaviours are ported through Go seams: `credentials_fixture_test.go` provides the `credentials`
  service with a real credentials-local provider behind one intercepting fake, `diagnostics_test.go`
  replaces the package `httpClient` with a scripted transport, and the reader-cleanup ordering DSH
  mocks is guaranteed structurally (`platformRequest` closes the response body before the caller's
  post-check).
- the `authorization.begin` spy (`rejects unsupported interaction`): the account's interaction
  surface is asserted directly (`rejectingInteraction` drops notices and refuses prompts with
  `protocol`) and an unexpected authorization failure is covered by the absent-callback-server case.
- the `new URL(req.url)` failure branch of the callback route: net/http rejects or normalizes an
  invalid request line before the router, so only the delegated-path and duplicated-parameter
  outcomes are reachable; both are asserted.

## Deviations

- zod schemas are hand-written strict readers (`validate.go`); issue projection `{path, code}` matches
  the diagnostics but zod messages are not reproduced.
- Promises/AbortControllers become mutex-guarded state, goroutines, channels and `context.Context`
  (`lifetime`); `removing ??=` is the shared `removal` struct.
- The DSH case "a sign-out listener that throws rejects signOut" is not portable: the kernel contains
  listener panics, so signOut resolves.
- Diagnostics are JSON lines on stderr through a replaceable `diagnostics` func.
- URL handling uses a WHATWG-subset helper (`parseURL` etc.) over `net/url`.
- A 200 response without a body is `network` in DSH (`response.body === null`) but `protocol` here:
  net/http always presents a body, so an empty 200 body reaches the JSON reader. Bodyless statuses
  (204/205) and HEAD remain `network`, as in DSH. The diagnostics "missing body" row is therefore
  the one row of that table without a Go counterpart.
- The `expires the attempt while initializing|waiting-browser` case is asserted once at the attempt
  deadline: the Go attempt has one deadline timer, and the phase it interrupts is not observable
  state.
- **`account/getProfile` 的 `value.avatarUrl` 总是发送**（没有图片时为 `null`）：DSH 的 `projectProfile`
  展开为 `{id, avatarUrl: identity?.picture || null, name, contact}`，即键恒在、无图时值为 `null`；
  Go 的 `AccountProfile.AvatarURL *string`（无 `omitempty`）同值同键（键恒在、`null` 表无图）；
  字段声明顺序按描述符（`id, name, contact, avatarUrl`，`jsonSchema.properties` 的顺序），DSH 实现里的
  字面量顺序（`avatarUrl` 在第二）不影响客户端读取。Typert 描述符把 `avatarUrl`
  标成可选（`string | null` 之外还允许缺失），`wireaudit` 因此留一条提示项，属描述符比实现宽松，
  不是线格式差异。
- Tests drive the real webserver, credentials-local and authorization services instead of vitest
  module mocks; the fixture in `account_test.go` carries the same knobs (hold/release, detail
  status and code, exchange overrides, client headers, wallet payloads, attempt/balance deadlines,
  held logout), and `spec_provider_test.go` adds the intercepting credentials provider.