status: done

# PARITY — packages/connector/cli-account

DSH: `packages/connector/cli-account` (`@deepseek-ai/dsh-cli-account` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-cli-account` → `Plugin` (name `CliAccounts`, inject `subprocess`, `systemPrompt`;
Config `commandTimeoutMs` number 1..MAX_TIMER_DELAY_MS, default 30000). Service `cliAccounts`
(`Key`, `*CliAccounts.Register(caller, CliAccountRegistration) (*CliAccountHandle, error)`).

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/index.ts` | `index.go` (`CliAccounts`, `Register`, `CliAccountHandle`, Config) |
| `src/context.ts` | `context.go` (`CliPathContextText`, `RegisterCliPathContext`) |
| `src/executor.ts` | `executor.go` (`CliCommandExecutor`) |
| `src/runtime.ts` | `runtime.go` (`CliAccountRuntime`, `FailureDetails`) |
| `src/text.ts` | `text.go` (`AccountText`) |
| `src/types.ts` | `types.go` |
| `tests/harness.ts` | `harness_test.go` (scripted `subprocess.Runtime` over `io.Pipe`) |
| `tests/{text,context,executor,runtime,service}.spec.ts` | `{text,context,executor,runtime,service}_test.go` |

Not ported: `locale/*.json` (front-end metadata from the npm build), README.

## Deviations

1. **No type parameters.** `Account` is `any`, `Kind`/`Phase`/`Command`/`Key` are `string`; the
   view is `uiconnectoraccount.ConnectorAccountView` with `Result.Failure` a `CliCommandFailure`
   (`exitCode` is `*int`, JSON `null` when absent). Dictionaries are `map[lang]map[key]string`.
2. **Caller context is explicit.** DSH reads the calling plugin's `this.ctx`; Go takes it as
   `Register(caller, …)`. Subprocess and systemPrompt are resolved from `caller`.
3. **Errors instead of throws.** `CliOperationControl.Stage` returns the cancellation cause;
   `CliRunOptions.OnLine` returns an error (DSH: what `onLine` throws); `Perform`/`Prepare.Run`
   return errors. Cancellation signals are `context.Context`; a caller's deadline surfaces as
   `context.DeadlineExceeded` (DSH `TimeoutError`).
4. **Concurrency.** Operations run on a goroutine, so phases a body enters (e.g. the prepare
   phase) appear shortly after `Start` returns rather than synchronously. OnLine calls for the two
   pipes are serialized. Observer panics are recovered and logged.
5. **Logging.** Messages drop the `%o` directive: `<name>: account operation failed` with fields
   `{id, kind, phase, command?, exitCode?}`; `<name>: account observer failed` with `{error}`.
6. **UTF-8 decoding.** Pipes are decoded like Node's StringDecoder (an incomplete trailing
   sequence waits for the next read), but each invalid byte becomes one U+FFFD (WHATWG replaces a
   maximal subpart). Byte limits count UTF-8 bytes of the decoded text as DSH does.
7. **Link trust.** `offer` parses with the repository's WHATWG URL parser
   (`pluginmarketindex.ParseWHATWGURL`, i.e. DSH's `new URL`/`URL.canParse` and `url.href`),
   including the URL Standard's UTS #46 ToASCII hostname; the trust check compares that
   normalized hostname with `authorizationHosts` as written (lowercase ASCII, IDN in punycode),
   exactly like DSH's `url.hostname` comparison. HTTPS only, no user/password, host or subdomain
   match. `TestTrustedLinkIDNAHosts` pins the IDNA cases (`bücher.example.com` →
   `xn--bcher-kva.example.com`, fullwidth ASCII mapping, a punycode configured host).
8. **`prepare.unprepared` identity.** DSH compares with `===`; Go uses `==` on comparable
   values (pointers, strings, structs); a non-comparable account (map, slice) never matches.
9. **Platform text.** `process.platform` is `win32` on Windows (`runtime.GOOS` otherwise);
   `path.win32/posix.dirname` and `JSON.stringify` are ported locally.
