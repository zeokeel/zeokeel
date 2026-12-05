status: done

# PARITY — packages/ssh/ssh

DSH: `packages/ssh/ssh` (`@deepseek-ai/dsh-ssh` v0.2.3-alpha.3). Loader row `@deepseek-ai/dsh-ssh`
(`Plugin`, name `SshConnection`), not in any bundled profile. Service key `ssh.Key`
(`*SshConnection`, service name `ssh`). Subpaths `./helper`, `./protocol`, `./schemas` are
libraries in the same Go package (not registered).

Transport is the system OpenSSH client (`ssh -T -M -S …`, `-O forward/cancel`), exactly as DSH;
no Go SSH library and no `golang.org/x/crypto` is needed.

| DSH file | Go file |
| --- | --- |
| `package.json` (name, exports) | `package.go` |
| `src/index.ts` | `index.go` |
| `src/protocol.ts` | `protocol.go` |
| `src/schemas.ts` | `schemas.go` |
| `src/stream-security.ts` | `stream_security.go` |
| `src/helper.ts` | `helper.go` |
| `src/helper-processes.ts` | `helper_processes.go` |
| `src/helper-entry.ts` | `helper_entry.go` (`HelperMain`) |
| `tests/protocol*.spec.ts`, `identifiers.spec.ts`, `management-capacity.spec.ts` | `protocol_test.go` |
| `tests/stream-timeout.spec.ts` (+ TLS-PSK profile/Node interop) | `stream_security_test.go` |
| `tests/startup-behavior.spec.ts`, `connection-disposal.spec.ts` (subset) | `index_test.go` |
| `tests/fixtures/helper.ts`, `helper-boundaries`, `helper-runtime`, `collection`, `stream-capability` (subset) | `helper_test.go` |
| `tests/helper-lifecycle.spec.ts`, `tests/helper-cleanup-join.spec.ts` (subset) | `helper_lifecycle_test.go` (capacity reservation before allocation, close joins the prepared directory and closes its listeners, preparation expiry releases both, idempotent close) |
| `tests/stream-lifetime.spec.ts` | `stream_lifetime_test.go` (post-authentication cancellation destroys the stream and its transport, arbitrary caller reason preserved and the socket destroyed) |
| `tests/stream-rebind.spec.ts` | `stream_rebind_test.go` (a replaced stream pathname relays the channel but never reads the capability or the payload; the child still receives the authenticated bytes) |
| `tests/inspector-signal.spec.ts` | `inspector_signal_test.go` (the packaged executable reports its own digest and keeps serving a same-user `SIGUSR1` with no debug surface) |
| `tests/helper-processes.spec.ts`, `helper-failure-settlement.spec.ts`, `helper-cleanup-join.spec.ts`, `helper-finalization.spec.ts` (observable cases) | `helper_processes_test.go` (a failed launch returns its capacity and keeps the original result, close joins completed-process finalization, live collection never waits for a snapshot reader, the native control channel is destroyed when its authenticated transport ends) |
| `tests/live.e2e.ts` (executable deployment subset) | `live_e2e_test.go` (opt-in `ZEOKEEL_SSH_LIVE=1`: real loopback `sshd` + real OpenSSH master, helper identity, guarded files with physical symlink identity, confined processes, control bytes, terminal, foreign capability, disconnect cleanup, mismatched digest) |

Not ported: the `live.e2e.ts` cases that need a `node-script` deployment or a remote Node runtime
(the remote PTC worker in both execution modes, the remote TypeScript language server, the
`hello.executable -e <js>` fixtures, and the systemd/cgroup scope of a managed process — see
"Live acceptance" below) and the residual `helper-processes` / `helper-finalization` cases whose
only observable is Node promise ordering; the behaviours they pin that are observable over the
protocol are covered by `helper_test.go` (prepare/start/done/terminate/wait, stream auth, capacity,
expiry), `helper_lifecycle_test.go` and `helper_processes_test.go`. README/locale files are
documentation only.

## Live acceptance (`live_e2e_test.go`)

DSH gates `live.e2e.ts` on `DSH_SSH_TEST_CONFIG` and a `node-script` deployment. The Go port gates
on `ZEOKEEL_SSH_LIVE=1`, builds the packaged `apps/ssh-helper` executable (D10) and starts a
disposable `sshd` that listens on `127.0.0.1` only, with a throwaway host key, a 0600
`authorized_keys`, key authentication only (`PasswordAuthentication no`, `UsePAM no`) and
`PermitRootLogin yes` for the invoking user; it is killed when the test ends. The client configuration is passed
with `-F` because OpenSSH resolves `~/.ssh/config` from the passwd home directory, not `$HOME`;
`Spawn`/`Exec` therefore wrap the real `ssh` binary with that one extra argument, and everything
else (master socket, `-O forward`/`-O cancel`, forwarded unix streams, TLS-PSK) is unmodified.

Cases that cannot be ported, and why:

| DSH case | Status |
| --- | --- |
| per-call / scoped-REPL remote PTC | needs a remote Node runtime; this build's helper carries neither (ssh-helper-runtime PARITY) |
| remote TypeScript language server | needs a remote Node runtime for `LspStdio` |
| `hello.executable -e <js>` fixtures (legacy-stream attack, symlink identity, cgroup scope) | the helper executable is Go, not Node; the same assertions run through POSIX fixtures, `sandbox`/`fs` calls and a real `ln -s` (symlink identity: `link/..` resolves to the physical path) instead |
| `expect(facts.cgroup).toMatch(/dsh-subprocess-.*\.scope/)` | the port's subprocess runtime now creates the same transient user scope on a host with a user manager, but this case needs the remote Node runtime's own scope observation; the same containment is pinned in `packages/subprocess/subprocess-local` (`linux_scope_e2e_test.go`, which reads the target's `/proc/self/cgroup`) |
| `Reflect.get(ssh, 'child').kill('SIGKILL')` | the harness keeps the real `*exec.Cmd` and kills it (same transport loss) |

The systemd-scope case is replaced by asserting that a killed transport makes `done`/`wait` fail
and that the remote managed process group is gone; the local scope itself (unit name, cgroup
membership, `--kill-who=all` reaping) is asserted on the real provider in
`packages/subprocess/subprocess-local/linux_scope_e2e_test.go`.

## Helper distribution (D10)

DSH does **not** download the helper: `SshConnection` takes a deployment-owned absolute `helper`
path plus `helperHash`, and the helper reports its own digest in `hello`, so a mismatch refuses the
connection (`SSH helper digest differs from the configured artifact`). The port keeps exactly that
contract; what was missing was the publishing side, now `make ssh-helper`:

- cross-compiles `apps/ssh-helper` for linux/darwin x amd64/arm64 (CGO off, `-tags purego`,
  `-trimpath`) into `bin/ssh-helper/<os>-<arch>/ssh-helper`, and writes `bin/ssh-helper/SHA256SUMS`;
- the deployment copies the matching artifact to a fixed remote path and configures
  `helper: <path>`, `helperHash: <digest from SHA256SUMS>`;
- the artifact is self-contained (the `executable` launch kind) and dispatches through
  `sshhelperruntime.RunSshHelperRuntime`, the counterpart of DSH's SEA carrier. The `node-script`
  launch kind remains supported for deployments that install a Node runtime plus the bundled
  entry, including the PTC `bootstrapPath`/`bootstrapHash` pair.

`sandbox-ssh` consumes the same connection: `packages/ssh/subprocess-ssh/helper_e2e_test.go` runs
the helper's host sandbox (bwrap/Landlock) end to end over the SSH subprocess provider, and the
`sandbox-ssh` provider tests pin the `facts` handshake.

## 剩余项（环境与测试机制）

1. A 类（纯测试缺口）为零：`helper-processes` / `helper-finalization` /
   `helper-cleanup-join` 里没有逐条翻译的用例，其唯一可观察量是 Node 的 promise 顺序与
   `vi.mock` 的内部接线（DSH 自己在 `it` 里靠 `await` 的先后区分"清理已开始/已完成"）。Go 侧所有
   owner future 由 channel 结算、cleanup 由 join 保证，**可观察的等价断言**逐条落在
   `helper_processes_test.go`（失败启动归还容量且保留原结果、close 等待已完成的进程 finalization、
   live collection 不等快照读者、认证传输结束时销毁原生控制通道）与
   `helper_lifecycle_test.go`（分配前预留容量、准备过期释放目录与监听器、close 关闭已准备的监听器、
   close 幂等且可取消）里；同族用例见上表 `helper_test.go`。
2. `tests/live.e2e.ts` 里需要 `node-script` 部署或远端 Node 运行时的用例（远端 PTC worker 两种模式、
   远端 TypeScript 语言服务器、`hello.executable -e <js>` 夹具、managed process 的 systemd/cgroup
   scope）属于环境限制（D10/远端 Node），见"Live acceptance"表。
3. `tests/inspector-signal.spec.ts` 需要 Node inspector；Go 侧的等价断言是
   `inspector_signal_test.go`（打包产物自报摘要、同用户 `SIGUSR1` 继续服务且无调试面）。
4. 每架构制品由 `make ssh-helper` 产生；把它们嵌进桌面二进制并经 ssh 上传属于打包里程碑
   （M6，`apps/desktop`）。

## Deviations

1. TLS 1.2 PSK-AES256-GCM-SHA384 (identity `dsh-stream`) is not in Go's `crypto/tls`; it is
   implemented by hand in `stream_security.go` from stdlib primitives (PRF-SHA384, RFC 4279
   premaster, GCM records, Finished checks, renegotiation_info, close_notify half-close).
   Interop with Node/OpenSSL is tested in both directions (skipped when `node` is absent).
2. RPC request handlers run in goroutines, so handler completion order is not arrival order;
   the fragmented-chunk test compares sorted values.
3. `hello` reports `nodeVersion = runtime.Version()` and `executable = os.Executable()` (symlinks resolved, like Node's
   `process.execPath`) since the helper is a Go process.
4. `NewSshConnection` takes an `*Internals` test seam (spawn/exec/dial/mkdtemp/platform) in place
   of DSH's `vi.mock` of `node:child_process`/`node:net`/`node:fs`.
5. `Plugin.Activate` blocks until `Ready()` and then provides the service (DSH awaits the
   connection inside `apply`).
6. Abort signals become `context.Context` causes; optional fields are pointers.
7. fs-ssh–only schemas (info/entries/write results) are left to the fs-ssh port.
8. `stream-security.ts` keeps its `abort` listener attached to the TLSSocket until the socket
   closes; the port links the caller's context to the authenticated stream the same way
   (`pskConn.stopCancel`, released by `Close`), so a caller cancellation after a successful
   handshake destroys the stream and its transport exactly as DSH.
9. `inspector-signal.spec.ts` is about Node's inspector; a Go helper has no debugger, but its
   remaining exposure is the opposite one. `HelperMain` consumes `SIGUSR1` through a discarded
   `signal.Notify` channel so a confined same-user process cannot kill the helper, and the
   registration is deliberately *not* `signal.Ignore`, which exec would leak into every managed
   child as `SIG_IGN` (DSH's remote processes keep the default disposition). The call sits in a
   `//go:build unix` file (`helper_signals_unix.go`) with a no-op counterpart for the other
   targets: Windows has no `SIGUSR1`, and this package is linked into every build of the shell,
   so `GOOS=windows go build/vet -tags purego` (D24's cross-build path, and `make package-cross`)
   must compile it.
10. The `stream-rebind` harness runs its relaying listener in the test process instead of a
    confined child (no process-local sandbox backend is mounted for a fixture); the path
    replacement and the wire bytes are identical.
11. The `live.e2e` harness supplies the client configuration with `-F` and lives in `package
    ssh_test`, so it mounts the exported plugins exactly as a deployment does; DSH's file also
    asserts DSH-internal `Reflect` access to the child process.
