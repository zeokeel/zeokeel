status: done

# @deepseek-ai/dsh-environment-ssh-config → `packages/experimental/environment-ssh-config`

读用户的 `~/.ssh/config`，把其中的具体 `Host` alias 惰性变成可选的 SSH 执行环境，并跟随配置文件
（含 `Include`）变化重新发现。不评估 `Match exec`、不打开网络连接。

Loader 行名 `@deepseek-ai/dsh-environment-ssh-config`，插件名 `environment-ssh-config`，
`inject: ['environments']`。

## 文件映射

| DSH `src/` | Go | 说明 |
| --- | --- | --- |
| `discover.ts` | `discover.go` | `DiscoverHosts`、ssh 配置解析（`parseSSHConfig`/`splitWords`）、`Include` glob 与目录收集、`existingDirectory` |
| `watch.ts` | `watch.go` | `DirectoryWatch`（按 dev:ino:ctime 键控、stale 重建） |
| `watch.ts`（`node:fs.watch`） | `watch.go` + `identity_unix.go`/`identity_other.go` | 用 `internal/fswatch` 的 depth-0 watcher 代替 `fs.watch` |
| `index.ts` | `index.go` | `Config`/schema、settings 校验、`reconcile`（`ctx.Plugin` 子 fiber）、防抖重扫 |

## 测试映射

| DSH | Go | 覆盖 |
| --- | --- | --- |
| `discover.spec.ts` | `index_test.go` | 具体 alias 收集（忽略通配/否定/`Match`/`Host "*"`）、顶层 `Include` glob、非通配 Host 内的 Include 不跟随、`Host *` 内跟随、Include 环、可选缺失文件、必填文件缺失、解析错误、引号切词 |
| `watch.spec.ts` | `index_test.go` | 首次注册、未变化不重建、目录内新增文件触发、移除目录关闭 watcher、不可监视目录走 `failed` |
| `loader-composition.spec.ts` | `index_test.go` | schema 默认值（`file`/`handlePrefix`/`debounceMs`/共享 `ssh` 字段来自 SSH provider 的 schema）、`ssh` 不得含 alias 字段或未知字段 |

## 偏差

1. **没有 `ssh-config` npm 库。** DSH 用 `SSHConfig.parse` 得到指令树；Go 侧 `parseSSHConfig` 只实现发现
   需要的子集：两层的指令/块结构（`Host`/`Match` 开启块，块到下一个 `Host`/`Match` 结束）、单引号/双引号/
   反斜杠转义、`#` 注释。用户可见后果：发现结果相同；超出该子集的语法（如 `Match exec` 的条件求值）
   DSH 也不求值，因此无差别。
2. **Include 的相对路径按 `~/.ssh/` 解析**（DSH 的 `resolve(homedir(), '.ssh', expanded)`），与配置文件
   所在目录无关；这是 OpenSSH 的用户配置规则，测试里因此用绝对 Include 路径。
3. **`fs.watch` → `internal/fswatch`（inotify/轮询）。** DSH 每个目录一个 `fs.watch`，以 dev/ino/birthtime
   键控；Go 用 depth-0 的 fswatch 订阅同一目录，以 dev/ino/ctime 键控，事件里出现目录自身或其 basename 时
   标记 stale、下次 update 重建。用户可见后果：变化仍被侦测（轮询兜底时以轮询间隔为延迟）；
   birthtime 在部分文件系统上取 ctime 代替（重建目录仍会重建 watcher）。
4. **子 fiber 用 `ctx.Plugin(&environmentssh.Plugin{}, config)`**（DSH `ctx.plugin(SshEnvironment, config)`），
   等待就绪用 `Fiber.AwaitSettled`，移除用 `Fiber.Dispose`；加载期失败向上抛，运行期失败只 warn 并回滚该
   alias（与 DSH 相同）。
5. **防抖重扫**：DSH 用 promise 链 + `setTimeout`；Go 用 `time.AfterFunc` + 互斥量，串行化由"同一时刻只有一个
   timer 在跑 + reload 内部顺序执行"保证。用户可见后果：同样的"变化后 `debounceMs` 毫秒重扫一次"。
6. **`logger.warn` 的格式化**：DSH 用 `%s` 占位符插值，Go 用 `fmt.Sprintf` 生成同样的文本。

## 未移植（非宿主行为）

- `locale/`、`README*`、`package.json` 导出映射：构建/发布元数据。
- `loader-composition.spec.ts` 中"真实挂载 environment-ssh 子插件并连到假远端"的用例：Go 侧在
  `discover.go`/`watch.go`/配置校验层覆盖；需要真实 sshd 的旅程见 `environment-ssh/PARITY.md` 的「未移植」。
