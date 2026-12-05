status: done

# @deepseek-ai/dsh-environment-ssh → `packages/experimental/environment-ssh`

通过 OpenSSH 为某台目标机提供执行环境：每个连接先在目标机装好并校验 daemon，再用
`ssh -T -o BatchMode=yes -o StrictHostKeyChecking=yes` 起一个 stdio 通道。host key 严格校验，
未知 host key 只由 pinned 指纹或人的确认接受（`ssh -T ... accept-new` 取回后由 `ssh-keygen -lf -` 指纹化）。

Loader 行名 `@deepseek-ai/dsh-environment-ssh`，插件名 `environment-ssh`，
`inject: ['environments', 'subprocess']`。

## 文件映射

| DSH `src/` | Go | 说明 |
| --- | --- | --- |
| `errors.ts` | `errors.go` | `SshEnvironmentError` + 六个码（含 `ENVIRONMENT_SSH_HOST_KEY_UNTRUSTED`） |
| `openssh.ts` | `openssh.go` | `ssh -G` 解析、known_hosts 查询/扫描/指纹、POSIX 引用、`remoteCommand`、`describeEnd`、`commandRunner` |
| `bootstrap.ts` | `bootstrap.go` | 制品 banner + SHA-256、probe/upload 两个阶段、安装锁与原子替换、版本/摘要比对 |
| `bootstrap.ts`（制品格式） | `artifact.go` | 自解压 sh stub 生成（`BuildStub`/`BuildArtifactFromFile`）、banner 解析（`ArtifactMetadataOf`）、`ArtifactVersion`（`-ldflags -X` 注入） |
| `tests/bootstrap.e2e.ts` | `bootstrap_e2e_test.go` | **真实回环 sshd + 真实 ssh + 真实安装 + 一次 `run`**（见下） |
| `index.ts` | `index.go` | 配置与 schema、`trust`（pinned → 询问 → `SshHostKeyUntrustedError`）、`record`、`connectionArgs`、`connect` |

## 测试映射

| DSH | Go | 覆盖 |
| --- | --- | --- |
| `openssh.spec.ts` | `index_test.go` | `shellQuote`/`sshOptionQuote`、`remoteCommand`、`ssh -G` 解析（含 `[host]:port` 与 `HostKeyAlias`）、known_hosts 逐文件查询、`ssh-keygen` 指纹、`describeEnd` |
| `bootstrap.spec.ts` | `index_test.go` | 缺失→上传、已匹配不动作、更新过低版本（带 previousVersion/Digest）、拒绝更高版本、安装器错误码透传、`loadDaemon` 的 banner/摘要、版本比较 |
| `loader-composition.spec.ts` | `index_test.go` | 配置 schema 默认值、host 不能以 `-` 开头、工具前缀不得带选项、pinned/询问/未信任三条信任路径、已记录 host 不再联系 ssh |
| `bootstrap.e2e.ts` + `artifact.go` | `artifact_test.go` | stub 的两行形态、偏移指向 payload、DSH `//` 与 Go `#` 两种 banner、stub 真解压并执行 payload、空 payload 拒绝、从文件构建 |

## 偏差

1. **制品是"自解压 sh stub + 原生 ELF"，不是 Node ESM bundle。** DSH 的 `daemon.js` 是 JS，
   首行 `// dsh-environment-daemon {…}` 恰好是注释，`bootstrap.ts` 原样安装后用 `node` 启动。
   Go 产物是原生 ELF：首行不可能是 banner，前置 banner 又会让内核拒绝 exec。因此 `artifact.go` 生成
   stub：第 1 行 `#!/bin/sh`，第 2 行 `# dsh-environment-daemon {"version":…,"protocol":N}`，随后是
   "首次启动时用 `tail -c +<offset>` 解出同目录 payload、`chmod 700`、`exec`"的脚本，ELF 以原始字节
   追加在末尾（`offset` 由 `BuildStub` 迭代到自洽的定宽字段）。banner、SHA-256、原子发布、安装锁、
   版本比较、错误码与文案全部保留；远端仍只是一次 `sh -c` 的普通安装动作。
   **用户可见后果**：目标机不再需要 Node，但需要 `sh` 与 `tail -c +N`（POSIX），以及目标机的
   `sha256sum` 或 `shasum -a 256` 做摘要复核；制品首次启动会在自身目录写一个 payload 文件。
   构建侧调用 `BuildArtifactFromFile(payloadPath, outputPath, StubOptions{Version: …})`（`apps/environment-daemon`
   为 payload，版本用 `-ldflags -X …ArtifactVersion=<version>` 注入，保证 banner/包版本/PARITY 单一事实）。
2. **`inspect()` 的 banner 位置放宽到"第 1 行或第 2 行"**，接受 `// ` 与 `# ` 两种注释前缀（分别对应
   DSH 的 JS 形态与 Go 的 stub 形态）；`LoadDaemon`（`ArtifactMetadataOf`）同一规则。其余判定一条未动：
   非普通文件、符号链接、banner 缺失/超长、版本或协议字段缺失、摘要不符、并发锁、替换语义、错误码与文案。
3. **`ENVIRONMENT_SSH_NODE_NOT_FOUND` 与 `ENVIRONMENT_SSH_NODE_UNSUPPORTED` 不再出现。** 码与文案保留在
   `errors.go`，但没有"远端 Node 缺失/版本不符"这一前置条件，因此这两条失败路径不可达；同样地 `node`
   配置项保留在 schema 里但不生效（设置页按 DSH 的 schema 渲染，行为不受影响）。
4. **不再校验 Node engines 范围**（DSH 用 `semver.satisfies(response.nodeVersion, bundle.node)`）。
   Go 侧改用 `olderVersion`：只比较数字段，用于"低于期望版本才升级、同版本必须摘要一致、更高版本不替换"
   这三条判定，语义与 DSH 的 `semver.valid + semver.lt` 在这三条上是等价的。
5. **`daemonPath` 默认值** 从 `~/.cache/dsh/environment/daemon.js` 改为
   `~/.cache/zeokeel/environment/daemon`（数据根目录换代，PRODUCT 偏差）。
6. **`AbortSignal` → `context.Context`**：每个远程阶段前与每个阶段结算后检查取消（与 DSH 相同的位置）。
   用户可见后果：取消点相同。
7. **`fetchHostKeys` 的错误处理** 在 Go 里把 runner 的错误与 ssh 的非零退出区分开：DSH 先捕获 `run`
   的 rejection（本地依赖缺失），Go 用 `errors.As(*SshEnvironmentError)` 透传同类错误。
8. **known_hosts 名字**：`HostKeyAlias` 优先，否则端口非 22 时用 `[host]:port`，与 DSH 相同；`splitFiles`
   会展开 `~/`（老版本 OpenSSH 输出未展开路径）。

## 真实 sshd 端到端证据（`bootstrap_e2e_test.go`）

`TestE2EDaemonBootstrapAndRunOverLoopback` 在本机跑完整旅程，全部为真实进程：

1. `ssh-keygen` 生成主机密钥与用户密钥，`ssh-keygen` 写 `authorized_keys`；
2. 随机高端口、`ListenAddress 127.0.0.1`、`StrictModes no`、临时 `AuthorizedKeysFile`/`PidFile`/`HostKey`、
   `LogLevel VERBOSE` 的临时配置，`sshd -f <cfg> -D -e` 启动，`t.Cleanup` 杀进程；
3. `t.Setenv("HOME", <临时>)`，本旅程不读不写真实 `~/.ssh`；
4. 用 `go build` 出 `apps` 同源的 daemon payload，`BuildStub` 打成制品，经 `ZEOKEEL_ENVIRONMENT_DAEMON` 指给 provider；
5. 真实 `ssh`（`-T -o BatchMode=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile="…"`）执行安装器的
   probe/upload：目标路径初始不存在 → `missing` → 上传 → 摘要校验 → 锁 + 原子发布 → `ready`；
6. `RemoteCommand` 复核摘要后 `exec /bin/sh <stub> serve --stdio`，daemon 解出 payload 并起服务；
7. 握手 `auth` → `run` 一次（函数在 daemon 侧 `exec echo`）→ 结果回传；
8. 再装一次同版本：`existing`，文件字节未被改写；
9. 同版本不同摘要：`ENVIRONMENT_SSH_DAEMON_INCOMPATIBLE`；
10. 清空目标后再上传一个"字节与摘要不符"的制品：`ENVIRONMENT_SSH_BOOTSTRAP_FAILED` +
    `Upload SHA-256 mismatch`，且目标路径没有被写出来。

机器缺 sshd/ssh/ssh-keygen/Go 时以 `testenv.SkipDependency` 跳过并打印原因（不静默通过）。

## 未移植（非宿主行为）

- `tests/fixtures/fake-openssh.ts`：DSH 的替身 fixture；Go 侧等价物是每个测试函数里的注入式
  `CommandRunner`（`index_test.go`）。
- `locale/`、`README*`、`package.json` 导出映射：构建/发布元数据。
