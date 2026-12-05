status: done

# PARITY — packages/experimental/cua-mcp

DSH: `packages/experimental/cua-mcp` (`@deepseek-ai/dsh-cua-mcp` v0.2.3-alpha.3). Computer Use as an
MCP stdio server: the standalone `cua-mcp` profile bundle. Its frontend row parses the profile
invocation, creates the workspace after readiness, creates one Agent per stdio connection and serves
`cua_get_api_reference`, the Agent's `cua_run_code` registration, and `cua_reset`; consent questions of
that Agent are approved unattended (`DSH_CUA_CONSENT=allow`) or forwarded as MCP form elicitations.

| DSH file | Go file |
| --- | --- |
| `package.json`, `cordis.patch.yml` | copied verbatim (the published package's files; `bundle_test.go` pins them to `frontend/node_modules` when installed) |
| `src/index.ts` | `index.go` (`Plugin`, `Config`/`ConfigSchema`, `Apply`, `CuaMcpHelp`, the commander program) + `package.go` |
| `src/server.ts` | `server.go` (`CreateCuaMcpServer`, the three tools, `INSTRUCTIONS`, `NO_PROVIDER`, queue/reset/dispose) |
| `src/consent.ts` | `consent.go` (`ApproveAll`, `ElicitAnswer`, `CreateConsentAnswerer`) |
| `src/projection.ts` | `projection.go` (`ProjectToolResult`) |
| `@modelcontextprotocol/server` 2.2.0 (`Server`, `StdioServerTransport`) | `mcp_protocol.go`, `stdio.go` (Go-only) |
| — | `json_util.go` (ordered JSON objects, JS `JSON.stringify` of strings) |
| `tests/consent.spec.ts` | `consent_test.go` (6/6) |
| `tests/projection.spec.ts` | `projection_test.go` (3/3) |
| `tests/server.spec.ts` | `server_test.go` (17/17) |
| `tests/startup.spec.ts` | `startup_test.go` (5/5) |
| `tests/bundle.spec.ts` | `bundle_test.go` (6/6, plus the published-file pin) |
| `tests/composition.spec.ts` | `composition_test.go` (the provider-less case, through the real profile boot; see below) |

Wire compatibility: method names, `initialize` result (server `dsh_cua` / `0.2.3-alpha.3`, capabilities
`{"tools":{"listChanged":false}}`, instructions), the three tool schemas (key order included), result
shapes, JSON-RPC error codes/messages, elicitation request params, and every user-visible text (help,
startup failures, tool failures, NO_PROVIDER, consent errors) are byte-for-byte DSH's.

## 偏差

1. **MCP SDK in-package.** DSH serves the SDK's low-level `Server` over `StdioServerTransport`; Go has no
   port of `@modelcontextprotocol/server`, so `mcp_protocol.go`/`stdio.go` implement exactly the surface
   DSH uses (2025-era version negotiation, `ping`, `tools/*`, `notifications/cancelled`, the outbound
   `elicitation/create` request with the SDK's 60 s timeout and cancellation notice, strict JSON-RPC
   message classification, newline framing with a 10 MB line bound, unparsable lines skipped). Compatible
   because the bytes on stdout and the reactions to every inbound message are the SDK's.
2. **Handlers run on the reader goroutine and return futures.** JS runs a handler's synchronous prefix
   in arrival order; Go does the same by admitting `tools/call` into the program queue (and marking a
   reset) synchronously in the read loop, then finishing on goroutines. Arrival order, queue order and
   "reset holds back later programs" are therefore identical.
3. **Process stdin.** DSH's transport and `internals.stdin` share Node's `process.stdin`. In Go the
   launcher installs no stdin, so the frontend wraps `os.Stdin` once in an `EndNotifyingReader`
   (implements `cmdline.AppStdin`) and installs it for the connection's lifetime; the transport and the
   stdin-EOF bounded exit observe the same stream, as in DSH.
4. **Commander.** The option-less commander 15 program is hand-written (help text, `unknown option` with
   `suggestSimilar`, excess-argument message, help-before-error order); outputs are commander's.
5. **Node error text.** A workspace `mkdir` failure is rendered as Node's `String(error)`
   (`Error: ENOTDIR: not a directory, mkdir '<path>'`) so the startup message matches.
6. **Test seams.** `vi.mock` of `createCuaMcpServer` / `StdioServerTransport` becomes the package
   variables `createServer` / `newTransport`; production uses the real constructors.
7. **Service doubles.** `server.go` reads the Agent registry, preset registry, tools, system prompt and
   attachment services through small interfaces (`servicesOf`), so `server_test.go` drives the spec with
   fakes as DSH does with plain objects; the composition test uses the real services.
8. **Elicitation validation.** The SDK validates accepted elicitation content with ajv; Go checks the one
   enum field the form declares and reports ajv's message shape. Same accept/reject outcomes.

## 未移植用例（非宿主行为 / 环境与测试机制）

- `tests/composition.spec.ts`, 14 of 15 cases (retained input/holds, cleanup after failure or
  cancellation, serialized programs, reset semantics, session consent across reset, uninterruptible
  program on reset, disposal during a nested call, elicitation/allow consent through the provider) —
  [测试机制] they compose DSH's `installCua` with the Node fixture desktop
  (`snapshots/session/cua-run-code/native-channel.mjs`) and `dsh-ptc-runtime-node`; that runtime and
  fixture belong to the `cua` package and its tests, which this package may only consume through
  `cua.CuaPrograms`/`cua.ProgramsKey`. The protocol-level behaviour of the same paths (queueing, reset
  ordering, cancellation, cleanup failure text, consent forwarding) is covered by `server_test.go` with
  service doubles; the provider-less case is ported in `composition_test.go` over the real profile boot.
- `tests/bundle.spec.ts`: the `locale/*.json` directory listing — [非宿主] locale catalogs are UI
  metadata not carried by Go packages.
