status: done

# @deepseek-ai/dsh-environment → `packages/experimental/environment`

执行环境服务：把"某个远端/本机机器上的执行能力"做成连接，工具函数在该连接的 daemon 里运行，
`env.origin` 把需要宿主状态的动作回传给宿主。DSH 用 `node:v8` 分帧 + `node:worker_threads` +
`node:vm`；Go 侧保留完全相同的帧格式、握手、限额、取消与失败分类，只把"执行任意 JS 源码"换成
"执行该 source 对应的 Go 实现"。

Loader 行名 `@deepseek-ai/dsh-environment`（DSH 默认导出 `EnvironmentRegistry` 服务类），
提供 `ctx.environments` 服务，事件 `environments/change`。

## 文件映射

| DSH `src/` | Go | 说明 |
| --- | --- | --- |
| `handle.ts` | `handle.go` | `Handle` 品牌字符串；空串报 zod 原文 `String must contain at least 1 character(s)` |
| `errors.ts` | `errors.go` | `EnvironmentError` + 六个 `ENVIRONMENT_*` 码 |
| `types.ts` | `types.go` | `Limits`/`Info`/`ExecResult`/`HostHandler`/`Channel`/`Confirmation`/`Transport`… |
| `protocol.ts` | `protocol.go` | 版本 3、`MIN_LIMIT_BYTES`、`HANDSHAKE_LIMITS`、`DefinitionHash`、`RpcPeer`（分帧、`part` 重组、取消、限额、失败文案） |
| `protocol.ts`（`serialize`/`deserialize`） | `value.go` | `node:v8` 结构化克隆的 Go 实现（见下） |
| `protocol.ts` 的对象字面量 | `object.go` | 允许 `undefined` 成员、保持 JS 自有键序的对象 |
| `index.ts` | `index.go` | `EnvironmentRegistry` 服务：注册/列举/连接生命周期/`define`+`call`/`serve`/`dispose`/`Deadline` |
| `daemon.ts` | `daemon.go` | `ServeConnection`：`auth` 握手、定义表、`run`、`exec`（进程组 + 退出码/信号） |
| `daemon.ts`（`signalTree`） | `daemon_exec_unix.go` / `daemon_exec_windows.go` | 进程组信号与退出事实 |
| `worker-loop.ts` | `worker_loop.go` | 运行侧环境（cwd/platform/signal/limits/exec/origin）与"source → Go 实现"注册表 |
| `daemon-entry.ts` | `daemon_entry.go` | `RunDaemonEntry`：`serve --stdio [--auth-timeout-ms <n>]` 的参数解析与退出码 |

## 测试映射

DSH `tests/*.spec.ts` → Go：

| DSH | Go | 覆盖 |
| --- | --- | --- |
| `protocol.spec.ts` | `protocol_test.go` | 分帧收发、`part` 重组、远端失败、关闭后拒绝、取消、文本通道拒绝、超限帧、不可解码帧、断线拒绝、`definitionHash`、`minPartBytes` |
| `protocol.spec.ts`（v8 用例） | `value_test.go` | 与 Node 自己产出的 `v8.serialize` 字节逐字节比对（`testdata/structured-clone.json`） |
| `daemon.spec.ts` | `daemon_test.go` | `auth` 前置、协议版本/机制不匹配文案、重复 `auth`、定义表（携带一次后按 hash 复用）、hash 不匹配、未知方法、`exec` 退出事实/缺命令、`origin` 回呼、入口参数解析 |
| `daemon-entry.spec.ts` | `daemon_test.go`（`TestDaemonEntryParsesArguments`） | 用法行与正整数校验 |
| `worker-loop.spec.ts` | `daemon_test.go`（`exec`/`origin` 用例） | 运行侧环境与按 source 解析 |
| `loader-composition.spec.ts` | `index_test.go` | 注册/列举/取用/重复/未注册文案/`environments/change`/`define`+`call`/`origin`/结果校验/远端失败/不可达/已释放/不可克隆实参/配置 schema |

## 偏差

1. **没有 JS 引擎：定义以 Go 实现承载。** DSH 的 `define(fn)` 取 `fn.toString()`，把源码送到 daemon 在
   `node:vm` 里求值；Go 不能执行任意 JS（禁 cgo、无内嵌引擎，PORTING §7 D19 同理）。本端口
   `Function` 接口给出 `Source()`（线路上的身份文本，参与 `definitionHash`）与 `Run(args, env)`（真正的实现），
   `define` 把实现登记进进程内注册表，daemon 按 `source` 取用。用户可见后果：一个 daemon 只能运行它认识
   的 source；远端 daemon 无法通过一次 `run` 获得新函数（DSH 可以）。协议字节、握手、限额、取消、失败分类
   与 DSH 完全一致。
2. **`node:v8` 换成本包实现的同一字节格式**（`value.go`）。已用 Node 自己产出的 golden 逐字节固定
   （整数 zigzag、单字节 latin1/双字节 UTF-16 字符串、`Date`、`RegExp` 位域、`Map`/`Set`、`ArrayBuffer`、
   类型化数组、标准错误名标签、容器终止符）。不编码：对象引用 `^`（有环值直接报错）、`BigInt`（只解码）。
   用户可见后果：ZeoKeel 两端互通；与 DSH 的 Node daemon 只在上述子集内互通，且因偏差 1 实际不会混用。
3. **`node:worker_threads` 线程池 → goroutine（每 run 一个）。** 因此 `Execution environment worker exited
   with code N during the run` 这条失败在 Go 里不会出现（没有可退出的 worker）；取消后"terminate worker"
   改成"停止等待该 run 并回报 `did not stop within N ms`"，文案照抄。用户可见后果：超时路径文案相同，
   少一条不可能的失败。
4. **`AbortSignal` → `context.Context`**；`PromiseWithResolvers` → 一次性 channel；`writeTail` 串行写 →
   `sync.Mutex`。取消竞态（"答复与取消同时到达"）按 Go 语义落在同一个提交点上，断言的是同一可观察结果。
5. **`ndjson`/zod 校验文案**：协议与配置的形状校验是手写的，错误文案尽量与 zod 一致（如
   `maxFrameBytes: Too small: expected number to be >=1024`），少数形状类错误的措辞为 Go 自写，不进用户可见路径。
6. **`object.go` 与 `sessionformat.Object` 并存**：D29 要求有序 JSON 只有一个实现，但
   `sessionformat.Object` 故意不支持 `undefined` 成员（那是 JSON 语义），而结构化克隆必须保留
   `{a: undefined}`。本包仍用 `sessionformat` 做所有 JSON（如 `definitionHash` 的 `JSON.stringify`），
   只有二进制克隆用 `Object`。
7. **`daemon.js` 产物**：DSH 把 daemon 打成单文件 JS 包并由 provider 启动。本端口的程序形状相同
   （`daemon_entry.go` 的 `RunDaemonEntry`，argv `serve --stdio`），程序本身是 `apps/environment-daemon`
   构建出的原生可执行文件，由 `environment-ssh` 的 `artifact.go` 包成自解压 sh stub 后安装到目标机
   （见该包 PARITY 偏差 1）。
8. **Go-only 导出 `RegisterFunction(source, fn)`**：DSH 的 daemon 收到函数源码即可执行，不需要注册；
   Go 没有 JS 引擎，所以 **daemon 进程**必须事先知道它要服务的实现（宿主进程里 `Define` 会自动登记）。
   用户可见后果：远端 daemon 的可用函数集合在它启动时就固定了。

## 未移植

无。

## 按产品决定不做（C 类：Go 侧没有对应形态）

- `daemon.ts` 的 `new Worker(WORKER_CODE, { eval: true })` 与 `worker-loop.ts` 的 `node:vm` 求值：
  把 `EnvironmentFunction` 的**源码文本**当作 JavaScript 执行。零 cgo（D24）下没有 JS 引擎，引入一个
  等于新增原生依赖，因此 Go 侧的等价物是**定义即实现**（`Function` 由 `Source()` 标识、`Run` 由 Go 代码
  承载，见偏差 1 与 8）。**用户可见后果**：远端 daemon 能服务的函数集合在它启动时固定（编译进来的 Go
  实现），不能像 DSH 那样把任意 JS 文本送上去即时执行；协议、帧格式、限额、取消与失败分类逐字一致。
  这是本项目 C 类的既有口径（同 `speech-to-text-sensevoice` 的本地推理，见 HANDOFF §7 D40）。

## 未移植（非宿主行为）

- 浏览器半边：本包无 `src/client/**`。
- DSH 的 `tests/built-daemon.e2e.ts`（构建产物 banner/单文件打包检查）与 `tests/fixtures/*`：
  测的是 Node 打包产物与 stdio 替身；Go 侧对应能力由 `daemon_entry.go` 的参数解析与
  `daemon_test.go` 的进程内连接覆盖。
- `tests/protocol-import.spec.ts`（导入该模块不编码任何东西）：Go 的 `partOverheadBytes` 用
  `sync.Once` 惰性测量，同一约束由实现保证。
- `locale/`、`README*`、`tsdown.config.ts`、`package.json` 的 exports 映射：构建/发布元数据。