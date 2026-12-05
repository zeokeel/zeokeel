status: done

# PARITY — packages/ssh/ssh-helper-runtime

DSH: `packages/ssh/ssh-helper-runtime` (`@deepseek-ai/dsh-ssh-helper-runtime` v0.2.3-alpha.3), a
private library (no Loader row): the SEA carrier that dispatches the helper or a managed worker.

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/index.ts` (`runSshHelperRuntime`) | `index.go` (`RunSshHelperRuntime(args, stdin, stdout, stderr) int`) |
| `scripts/build-exe-for-ssh-helper.ts`, SEA/native packaging | — (Go builds a static executable: `apps/ssh-helper`) |
| `tests/fixtures/sshd/*`, `driver.ts`, `direct-helper.ts` (Docker sshd artifact suite) | covered by `packages/ssh/ssh/live_e2e_test.go` (a real loopback `sshd` + the packaged `apps/ssh-helper`) and `packages/ssh/ssh/inspector_signal_test.go` (the artifact's handshake and digest without a host); the Docker image and `direct-helper.ts` are not used |
| — | `index_test.go` (Linux/macOS dispatch rules), `runtime_windows_test.go` (`//go:build windows`: the packaged artifact on a Windows runner + both worker selections) |
| `tests/fixtures/sshd/*` executable suite checks — `executable-handshake`, `guarded-files-and-streams`, `managed-process-output`, `process-cancellation`, native PTY | `live_e2e_test.go` (`verifies the installed helper identity`, `shares guarded file mutations…`, `pipes stdin…`, `owns a remote terminal…`) run the same surfaces against the packaged executable over a real sshd |
| `driver.ts` checks that need Node inside the artifact — `embedded-ptc-and-deadline`, `native-flock`, `scoped-repl-retention`, `target-has-no-node` | not portable: the Go artifact carries no Node runtime, no native addon and no PTC worker (see 按产品决定不做) |

## 未移植

无。宿主行为（分发、两个 worker 选择、错误与退出码、环境清理）已全部移植，`index_test.go` /
`runtime_windows_test.go` / `live_e2e_test.go` 覆盖；余项只有下面两节的 B 类（Windows runner 证据）
与 C 类（SEA / 内嵌 Node worker 的机制），逐条写了用户可见后果。

## 平台或环境限制（B 类）：Windows runner 上的 SEA 语义

DSH ships this carrier only for POSIX hosts (its notes exclude Windows from the packaging matrix), so
nothing exercised the dispatch decisions on Windows. The Go carrier is one static executable on every
platform, so the worker-selection contract must hold there too. `runtime_windows_test.go`
(`//go:build windows`) runs on a Windows runner (`.github/workflows/windows-parity.yml`,
`CGO_ENABLED=0 -tags purego`):

- it **builds the real `apps/ssh-helper` artifact** and runs it from an empty directory with a
  scrubbed `PATH` (no Node, no npm, no module search path): with no arguments it reaches DSH's
  `runSshHelper` platform gate and refuses with exit 127 and `dsh-ssh-sandbox: SSH helper requires a
  POSIX host` (same as DSH — the helper itself is POSIX-only; real-runner evidence 2026-12-04), and a command argument is refused
  with exit 127 and `dsh-ssh-sandbox: SSH helper accepts no command arguments` — the user-visible SEA
  promise ("one self-contained file, no Node runtime, no native addon, no files beside it") verified
  instead of asserted;
- both worker selections are consumed and refused with exit 127 plus one signature line
  (`PTC worker requires a Node runtime` / `subprocess runner "windows" is not part of this helper
  build`);
- the in-process contract: the selections are removed from the environment before any entry runs,
  and with no selection the real helper is dispatched.

## 按产品决定不做（C 类）：SEA / native addon 与"无内嵌 Node worker" —— 用户可见后果

The two C items are DSH's SEA bootstrap (`isSea()`, the native manifest `statsSync`, the
`@deepseek-ai/node-addon-system-<platform>-<arch>` resolve hook) and the managed workers
(`DSH_PTC_RUNTIME_NODE=1` → the embedded PTC worker; `DSH_SUBPROCESS_RUNNER` → the private
subprocess-local runner). A Go binary has no virtual filesystem, no Node runtime and no native
addon, so those mechanisms cannot be ported. What a **user** experiences:

1. **Install shape.** DSH's `executable` deployment ships a whole archive directory: the helper plus
   `native/system/package.json` and real Landlock / macOS-PTY launcher files beside it, because the
   SEA virtual filesystem cannot execute paths. ZeoKeel installs **one self-contained executable**
   (Landlock is compiled in on Linux). Consequence: simpler installation, and the integrity check
   (`helperHash`) covers the single executable instead of an archive tree — there is no separate
   landlock/macOS-launcher file to verify, and no module-resolve hook that could be tampered with.
2. **`isSea()` precondition.** DSH refuses to run outside its packaged executable ("SSH helper
   runtime must run from its packaged executable"); the Go carrier runs from wherever the binary is
   copied. Consequence: that failure cannot occur; the binary can be deployed by plain file copy.
3. **Remote PTC / `-e <js>`.** DSH's `executable` deployment carries a Node runtime and the embedded
   PTC worker, so a remote session can evaluate JavaScript (persistent REPL, `-e`-style launches).
   ZeoKeel's helper has **no JavaScript engine**: if the worker is selected,
   `DSH_PTC_RUNTIME_NODE=1` makes the helper print
   `dsh-ssh-helper-runtime: the embedded PTC worker requires a Node runtime, which this helper build
   does not include; configure the SSH connection with launch.kind=node-script and a Node executable
   on the remote host`
   and exit 127. **User-visible consequence: a remote connection installed as `launch.kind=executable`
   has no remote PTC / `-e <js>` capability; remote PTC requires `launch.kind=node-script` with a real
   Node on the remote host plus the verified `bootstrapPath`/`bootstrapHash`.** Note
   `SshConnection.PtcLaunch()` still returns `{Kind: "embedded"}` for an executable deployment — the
   API shape stays 1:1 with DSH (asserted by `live_e2e_test.go` and `index_test.go`); the limitation
   surfaces on the worker launch, as the line above.
4. **`DSH_SUBPROCESS_RUNNER`.** DSH runs `subprocess` children in a separate private runner process.
   ZeoKeel's subprocess-local contains them itself (Linux user-systemd scope + bootstrap subcommand,
   darwin `setsid`, Windows in-process Job objects), so this build never sets the variable; an external
   deployment that injects it is refused with exit 127 and
   `subprocess runner "<value>" is not part of this helper build; process containment is built in, so
   unset DSH_SUBPROCESS_RUNNER`. **User-visible consequence: remote sessions (sandbox and subprocess
   tools) are contained by the helper itself — normally nothing to configure, and there is no separate
   runner process to observe, restart or attribute. The variable is still consumed and removed from the
   environment, so it never leaks to the helper or its children.**

Implemented Go equivalents (this is the "可用 Go 等价实现就实现" part): the worker-selection
semantics (read order, removal from the environment, signature line, exit 127), actionable failure
text for both selections, and the "self-contained, no runtime needed" guarantee verified against the
real artifact on a Windows runner (section above). Not implementable: the SEA/native-addon bootstrap
itself (no Node runtime exists to bootstrap) and `-e <js>` (no JavaScript engine).
