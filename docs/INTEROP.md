# 互通终验：ZeoKeel ↔ 已发布 DeepSeek Harness

本文记录**盘面与会话格式的双向可用性**终验：同一份数据目录既能让已发布的 DSH 打开，
也能让 ZeoKeel 打开；两边写的会话互相可读，事件逐值相等；文档 §5 的三种编码形态
（zstd 默认、明文 `.jsonl`、以及两者互配时的 `encodingMismatch` 拒绝）在两边的行为一致。

- 被测 DSH：`@deepseek-ai/dsh` **0.2.2-rc.5**（`/root/.nvm/versions/node/v24.16.0/bin/dsh`，node v24.16.0）
- 被测 ZeoKeel：本仓库 `master` 上 `CGO_ENABLED=0 go build -tags purego ./cmd/zeokeel` 的产物
- 依据：`docs/PORTING.md` §6（盘面字节兼容）、`docs/HANDOFF.md` §1/§5、`packages/session/session-persistence-jsonl` 与
  `session-format-*` 的 PARITY
- 一键复跑：`make e2e-interop`（脚本 `tools/e2e/interop.sh`，失败非零退出）

## 1. 结论

| # | 检查 | 结果 |
| --- | --- | --- |
| 1 | 已发布 DSH 列出并回放 **ZeoKeel 写**的 zstd 会话 | ✅ 30 个事件、`turn/end completed`、批准对 `rejected`+`allowed-once`、最终答案原文一致 |
| 2 | **DSH 写**的 zstd 会话被 ZeoKeel 读回，并与 DSH 自己读到的逐值相等 | ✅ 两边各 20 个事件，`seq/type/data` 深比较相等，`cursor` 相等 |
| 3a | zstd（DSH 默认）双向 | ✅ 两个方向的产物都是 `session.v4.jsonl.zstd`，各被对方读回 |
| 3b | 明文 `.jsonl`（两边都配 `compression: none`）双向 | ✅ ZeoKeel 写 → DSH 读 30 事件；DSH 写 → ZeoKeel 读 20 事件 |
| 3c | 两种 `encodingMismatch`（明文配 zstd 后端、zstd 配明文后端） | ✅ 两边报**逐字相同**的消息，且都拒绝服务该会话 |

最近一次本机运行（2026-12-04，UTC+8）的最后一行：

```
== interop: 3/3 checks green (zstd both ways, plaintext both ways, both refusals identical)
```

## 2. 怎么跑

```bash
make e2e-interop                       # 等价于 bash tools/e2e/interop.sh
KEEP=1 tools/e2e/interop.sh            # 保留中间产物（默认结束即删）
ZEOKEEL_BIN=/path/to/zeokeel tools/e2e/interop.sh   # 用已有二进制，省一次构建
DSH_BIN=/path/to/dsh tools/e2e/interop.sh           # 指定已发布 DSH
ZEOKEEL_INTEROP_DIR=/tmp/zi tools/e2e/interop.sh    # 指定 scratch 根
```

环境（与本机约定一致，脚本自带同样的缺省）：

```bash
export HOME=/data/zeokeel/.local/home GOTMPDIR=/root/.cache/zeokeel-tmp TMPDIR=/root/.cache/zeokeel-tmp \
       GOCACHE=/data/zeokeel/.gocache CGO_ENABLED=0
```

- **不需要网络、不需要 API key**：模型往返由本机假的 Anthropic Messages 端点
  （`tools/e2e/fake-messages-server.py`，只监听 `127.0.0.1:0`）承担，key 是测试内假值
  `DEEPSEEK_API_KEY=interop-dummy` + `DEEPSEEK_BASE_URL=<假端点>`。
- **没有已发布 DSH 包 / 没有 node ≥ 22 / 缺 go·python3·curl 时**：打印 `skipped: …` 并以 **0** 退出
  （CI 里没有 npm 包，所以这一步不进 `go test ./...`，也不当门槛）。
- 每条检查都会写证据文件到 scratch（见 §6），失败时打印出问题的断言。

## 3. 检查 1：已发布 DSH 读 ZeoKeel 写的会话（zstd）

复用了既有的 `tools/e2e/dsh-reads-zeokeel-session.sh`（它自己拥有那套断言），interop.sh 只负责
编排与汇总：

1. 跑真实 M2 旅程（`packages/test-support/m2-journey`，`compression=zstd`），把 home 留在磁盘上；
2. `DSH_HOME=<同一个 ZeoKeel home> dsh --profile web` 起**已发布**宿主；
3. 用启动 token 登录后调用 `session/list`、`session/events`；
4. 断言：会话被列出（`blank=false`、`formatStatus="current"`）、批准对是
   `['rejected','allowed-once']`、两次 `bash` 工具调用、`turn/end` 为 `completed`、
   最终答案含 `m2-approved.txt`。

证据（本机一次运行）：

```
session/list: {"sessionId":"session-…","updatedAt":…,"formatStatus":"current","blank":false,
               "cwd":"…/forward/workspace"}
session/events: cursor 29, 30 events
journal: permission/preset sandbox/mode approval/policy agent/inbox/spliced turn/start … turn/end
approval outcomes: ['rejected', 'allowed-once']
final answer: The approved command ran and wrote m2-approved.txt.
PASS: the published DSH listed and replayed the ZeoKeel session (.../session.v4.jsonl.zstd)
```

## 4. 检查 2：ZeoKeel 读已发布 DSH 写的会话，事件逐值相等

1. 空 home + 假 Messages 端点，`dsh headless "say hi"`：DSH 走**真实**的 agent 循环与工具装配，
   把 `session.v4.jsonl.zstd` 落盘（本机约 10.4 KB）。假端点记下两次请求（主对话 + 标题）。
2. 记下产物 sha256。
3. 分别用 `dsh --profile web` 与 `zeokeel --profile web`（同一 `*_HOME`）读同一个文件：
   `session/list` + `session/events`。
4. 断言：
   - 两边 `session/list` 行都 `formatStatus="current"`、`blank=false`、`cwd` 相同、`sessionId` 相同；
   - 两边回放出的**每个事件**（`seq`/`type`/`data` 全字段）深比较相等，`cursor` 相等；
   - 日志里有 `turn/start`、`user/message`、`request/header`、`assistant/message`、`turn/end`，
     `turn/end.reason.kind == "completed"`；
   - 最终 assistant 文本 == 假模型的固定回答 `Interop reply: the fake model answered.`；
   - 读完之后产物 sha256 **不变**（两边都是只读打开）。

证据：

```
PASS: check 2: dsh persisted a v4 session (session.v4.jsonl.zstd, 10393 bytes)
dsh     session/list: formatStatus='current' blank=False cwd=…/reverse/workspace
zeokeel session/list: formatStatus='current' blank=False cwd=…/reverse/workspace
dsh journal: 20 events, cursor 19
zeokeel journal: 20 events, cursor 19
assistant answer: Interop reply: the fake model answered.
equal journals: both hosts replay the same 20 events
```

## 5. 检查 3：三种编码（zstd / 明文 / 两种拒绝）

「三种编码」按**产物编码 × 后端配置**展开：

### 3a. zstd —— 两边的默认值

DSH 的缺省 `compression` 是 `zstd`（`session.v4.jsonl.zstd`）。检查 1、2 已经证明两个方向都能读，
本条只把「两个产物确实是 zstd 帧」钉住：`…/forward/…/session.v4.jsonl.zstd`（DSH 读）与
`…/reverse/…/session.v4.jsonl.zstd`（ZeoKeel 读）。

### 3b. 明文 `.jsonl` —— 两边都配 `compression: none`

profile 覆盖层（`--patch`，两边语法相同）：

```yaml
- id: session-persistence-jsonl
  config:
    root: !!js dshHomePath('sessions')
    compression: none
```

- **3b-i**：ZeoKeel 的 M2 旅程写明文（`session.v4.jsonl`，本机约 10.8 KB）→ 已发布 DSH 用
  `--patch` 配 `none` 起 web，`session/list` 为 `current`，回放 **30 个事件**、最终答案
  `The approved command ran and wrote m2-approved.txt.`，且读操作**没有改动产物字节**（sha256 前后相同）。
- **3b-ii**：`dsh headless --patch <none> "plain hi"` 写明文 → ZeoKeel 用 `--patch` 配 `none` 起 web，
  回放 **20 个事件**、答案 `Interop reply: the fake model answered.`。

### 3c. 配错编码 —— 两边必须报同一句话

`encodingMismatch` 由 `packages/session/session-persistence-jsonl` 在两个宿主里各自实现，
文案是 DSH `index.ts` 的模板（路径 JSON 引号、对侧后缀、当前 compression）：

- **3c-i** 明文产物 + 默认 zstd 后端：

  ```
  session artifact "<…>/session.v4.jsonl" uses .jsonl, but this backend is configured for
  compression "zstd"; use a separate root or select the matching compression mode
  ```

- **3c-ii** zstd 产物 + 明文后端：

  ```
  session artifact "<…>/session.v4.jsonl.zstd" uses .jsonl.zstd, but this backend is configured for
  compression "none"; use a separate root or select the matching compression mode
  ```

脚本对这两种场景分别断言：两边提取出的消息**逐字相等**、都命中 DSH 的模板、且两边的
`session/list` 都是 `ok=false`（都不假装能服务这个根）。**注意两边把这个错误送出去的
信封不同**，见 §7.1。

## 6. 证据文件布局

默认在 `$ZEOKEEL_INTEROP_DIR`（缺省 `$TMPDIR/zeokeel-interop`），`KEEP=1` 时保留：

| 路径 | 内容 |
| --- | --- |
| `check1.log` | 检查 1 的完整输出（由 `dsh-reads-zeokeel-session.sh` 产出） |
| `forward/` | 检查 1 的 ZeoKeel home 与 `summary.json`（会话 id、产物路径、journal） |
| `reverse/home/` | 检查 2 的 DSH home（`dsh headless` 写入，含 `session.v4.jsonl.zstd`） |
| `rev-dsh-list.json` / `rev-dsh-events.json` | DSH 读回该会话的原始响应 |
| `rev-zk-list.json` / `rev-zk-events.json` | ZeoKeel 读回同一会话的原始响应 |
| `fake-port.txt` (+`.requests.log`) | 假 Messages 端点的地址与每次请求的摘要 |
| `plain/` | 检查 3b-i 的 ZeoKeel plaintext home（`summary-none.json`） |
| `plain-dsh-home/` | 检查 3b-ii 的 DSH plaintext home |
| `mm-dsh.log` / `mm-zk.log` | 3c-i：两边配 zstd 后端时的启动诊断 |
| `mm2-dsh.log` / `mm2-zk.log` | 3c-ii：两边配 none 后端时的启动诊断 |

## 7. 已知限制

### 7.1 破根时两边的 RPC 信封不同（文案与启动诊断相同）

同一个「根里的产物编码与后端配置不符」的 home：

- 两边启动诊断里都打出**逐字相同**的 `encodingMismatch` 行，并且 pending 行**完全相同**
  （2026-12-04 起：`session-controller` 的 `Inject()` 补齐为 DSH `static inject` 的全部 13 项，
  含 `workspaceRegistry`/`typertGateway`，workspace 挂掉时控制器与 DSH 一样停在 pending）：
  `session-controller … pending (waiting for service: workspaceRegistry)`、
  `workspace-controller … pending (waiting for service: workspaceRegistry)`、
  `ui-deliverables … pending (waiting for service: sessionController)`。
- 仍不同的只有 `session/list` 的信封：DSH 回
  `{"ok":false,"error":{"code":"gateway/service-unavailable","message":"typert gateway: session/list: active Service \"sessionController\" is unavailable",…}}`；
  ZeoKeel 回 HTTP 层的 `not found`。

根因：DSH 的 Remote 描述符随模块图静态进入 `typert.local`，控制器未激活时 gateway 仍认得
`session/list`，于是在「取接收者」一步回 `service-unavailable`；ZeoKeel 的方法表在 `Activate`
里注册，控制器不激活时端点不存在。要逐字节对齐，需要把各命名空间的方法描述符改为随行
静态注册、接收者调用时解析（gateway 层重构，涉及 47 个命名空间），已列入 HANDOFF §5。

`tools/e2e/interop_refusal.py` 断言：文案逐字相等、pending 诊断相同、两边都不服务该根；
信封差异作为 KNOWN DEVIATION 打印，不计失败。

### 7.2 zstd 压缩字节不同源

ZeoKeel 用 klauspost/compress 写帧，DSH 用 node 的 zstd；**帧结构、帧数、每帧明文**一致，
压缩后的字节不必相同（`session-persistence-jsonl` PARITY 偏差 1）。互通验证的判据是
「对方能不能读」与「事件是否逐值相等」，不是压缩字节相等。

### 7.3 假模型只覆盖文本流

`tools/e2e/fake-messages-server.py` 只实现 Anthropic Messages 的文本流
（`message_start` → 文本块 delta → `message_delta(end_turn)` → `message_stop`），
不覆盖工具调用 chunk、推理块、refusal、usage 细节。这些线形状由
`packages/session/session-log-deepseek` 的金标与 `make e2e-chat` 的浏览器旅程覆盖。

### 7.4 平台

本脚本在本机 POSIX 宿主上跑；Windows 的命名信号量互斥、`MoveFileExW` 发布等由
`session-persistence-jsonl` 的 `win32_test.go`/交叉 vet 覆盖，不在本终验范围内。

### 7.5 两边可以同时打开同一 home，但本脚本串行跑

锁与租约互斥（同一路径、同一机制）已由 `twoprocess_test.go`、
`lease_interop_test.go`（含 DSH 持锁时 Go 写入被拒）覆盖。本脚本刻意串行：每台宿主独占
一个端口/pid/日志，避免证据互相污染。

### 7.6 启动期会写非会话状态

两台宿主的 web 启动都会在 home 下写各自的 `storages/`、`sessions/*/session.lock` 等运行期状态；
脚本只断言**会话产物**字节不变（sha256），不要求整个 home 不变。

## 8. 复跑与排错

- 先单独跑检查 1 的原始脚本定位问题：`KEEP=1 tools/e2e/dsh-reads-zeokeel-session.sh`。
- 假端点日志在 `$SCRATCH/fake-port.txt.requests.log`（每次请求的 path/model/消息数/工具数）。
- 直连读一个 home（不经过脚本）：

  ```bash
  DSH_HOME=/path/to/home dsh --profile web --host 127.0.0.1 --port 0 --no-open   # 打印带 token 的 URL
  ZEOKEEL_HOME=/path/to/home bin/zeokeel --profile web --host 127.0.0.1 --port 0 --no-open
  # 登录后：POST /api/session/list {"_request":{}} ；POST /api/session/events {"request":{"address":{…}}}
  ```

- 配错编码时先看启动诊断行（`workspace (@deepseek-ai/dsh-workspace): … session artifact …`），
  那行就是 `encodingMismatch` 的原文。