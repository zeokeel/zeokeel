status: done

# @deepseek-ai/dsh-environment-local → `packages/experimental/environment-local`

本地执行环境 provider：向 `ctx.environments` 注册一个名为 `local`（可配置）的执行环境，
连接在首次使用时打开。DSH 启动一个受管理的 Node 进程跑 `daemon.js serve --stdio`；
Go 侧该 daemon 在本进程内运行（`environment.ServeConnection`），配置 schema、注册与
`ended` 文案与 DSH 一致。

Loader 行名 `@deepseek-ai/dsh-environment-local`，插件名 `environment-local`，
`inject: ['environments', 'subprocess']`。

## 文件映射

| DSH | Go |
| --- | --- |
| `src/index.ts`（`name`/`inject`/`Config`/`Config` schema/`apply`） | `index.go`（`Name`/`Inject`/`Config`/`ConfigSchema`/`Apply`） |
| `src/index.ts`（`transport.open`） | `index.go`（`openLocal` + `stream` 内存双向流） |
| `tests/loader-composition.spec.ts` | `index_test.go` |

## 偏差

1. **没有 Node 子进程，daemon 在进程内。** DSH `ctx.subprocess.spawn({ argv: [node, daemon, 'serve',
   '--stdio'], cwd, graceMs, env: { ELECTRON_RUN_AS_NODE: '1' } })`，并用 `child.stdout`/`child.stdin`
   作为通道；Go 侧用两条内存流接到 `environment.ServeConnection`。用户可见后果：连接与执行语义相同，
   但没有需要回收的子进程，也没有 `maxStderrBytes` 的 stderr 收集面。
2. **`ended` 文案保留、语义按进程形状调整。** DSH 的 `ended` 是子进程退出：`Local environment exited
   with <signal|code>: <stderr>` 或 `Local environment failed: <message>: <stderr>`。本端口没有进程，
   正常结束报 `Local environment exited with code 0: `（stderr 段为空），协议失败报
   `Local environment failed: <reason>: `。用户可见后果：文本形状一致，"退出码/信号"在正常结束时总是 0。
3. **`node`、`daemon`、`maxStderrBytes` 三个配置项保留但不生效。** 它们必须留在 schema 里（设置页与
   config-sync 按 DSH 的 schema 渲染），但 Go 不需要 Node 可执行文件，也没有 daemon 产物路径与
   stderr 缓冲。用户可见后果：填 `node`/`daemon` 不会改变行为（不报错），`maxStderrBytes` 不产生效果。
4. **`cwd` 只做校验，不改变 daemon 的进程目录。** DSH 用 `cwd` 作为子进程的工作目录，因此 `env.cwd`
   就是它；Go 的 daemon 与本进程同目录，`env.cwd` 报告的是本进程工作目录。用户可见后果：函数里读
   `env.cwd` 得到的是 ZeoKeel 的工作目录；需要别的目录时用 `env.exec(argv, { cwd })`。
5. **`payload` 中的 `killing grace` 计算**（`context.killGraceMs + config.killGraceMs`，含 Node 定时器上限
   检查）没有对应物：没有子进程就没有终止升级。用户可见后果：无。
6. **`inject` 仍声明 `subprocess`。** DSH 需要它解析 `node` 并 spawn；本端口不启动子进程，但保留声明以
   保持启动图与 DSH 一致（同样的行依赖顺序）。

## 未移植（非宿主行为）

- `src/client/**`（本包没有）。
- `tests/loader-composition.spec.ts` 中"daemon 进程被 SIGKILL 后连接关闭""stderr 收集"一类用例：
  测的是子进程生命周期（见偏差 1、2）；Go 侧由 `TestLocalEnvironmentReportsProcessEnd` 固定同一 `ended`
  文案，`environment` 包的连接断开路径由 `TestRpcPeerDisconnectRejectsPendingRequests` 覆盖。
- `locale/`、`README*`、`package.json` 的子路径导出：构建/发布元数据。