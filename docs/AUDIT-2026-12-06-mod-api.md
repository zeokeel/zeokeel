# 审计 A：API 网关 / Remote 线协议 / 会话控制器（2026-12-06）

审计员 `aud-api`（session `c136a794-d033-4894-9027-92a49aff1780`），共享任务 `task-1`。
作用域：`packages/api/**`（gateway、remotes、session-controller、settings-controller、
workspace-controller、workspace-files、terminal-controller、job-controller、remote-access）、
`apps/web`、`packages/host/**`。

工作树：`master` @ `21bd724`，含 10 个未提交修改（已逐条核实，见 §4）。

---

## 结论摘要

**一句话判断**：本作用域与 DSH 的结构一致度很高（Remote 方法名/参数名/错误码文案、取消语义、
requestId 去重、CORS、WS 101 流式 mux 全部逐项对上），**没有发现 P0**。真正的问题是两类：
(i) **Remote 参数边界完全不校验类型约束**（DSH 由生成的 zod 描述符强制，Go 只做 `encoding/json`
弱解码），这是一处**系统性、未声明的偏差**，直接后果之一是非法输入以 `gateway/internal` 冒泡
（误导性错误）；(ii) 上一轮 runtime 审计标记为 P0 的「workspaceFiles 无围栏」经与 DSH 源码逐行
对照后**应改判为「与 DSH 一致的上游设计」**，但该设计把围栏责任推给上层鉴权，而 ZeoKeel 的鉴权面
与 DSH 等同——所以它是一个**需要记录、不需要修代码**的信任模型问题。

| 严重度 | 数量 | 编号 |
|---|---|---|
| P0 | **0** | — |
| P1 | **3** | F1（Remote 边界校验系统性缺失）、F2（非法输入 ⇒ 误导性 `gateway/internal`）、F3（`INVALID_PROMPT_CONTENT` 是 Go 自造码，DSH 无此码） |
| P2 | **3** | F4（workspaceFiles 读不围栏：与 DSH 一致但未声明信任模型）、F5（`session/create` 相对 cwd，同 DSH，但未在文档声明）、F6（无 uplink 的 stream 收 `item` 静默吞掉） |

**核实结论（上一轮遗留项的当前状态）**：

| 编号 | 上一轮结论 | 本轮核实结果 |
|---|---|---|
| workspaceFiles read/readBytes/stat 围栏 | 前一轮 runtime 记 **P0** | **改判 P1/P2**：DSH 本来就无围栏（`src/index.ts:521` `locateFile` 同构）。见 F4 |
| workspaceFiles 其余入口（write/list/search/watch/mkdir） | 待查 | **list / search / changes 均有围栏，且与 DSH 同构**；本模块**没有** write/mkdir/rename/remove 入口（只读服务） |
| `session/create` 相对 cwd（P2） | 未修 | **未修，且不应修**：DSH 同为 `mkdir(cwd,{recursive:true})`（`src/agent.ts:441`）。见 F5 |
| Prompt `{"type":"bogus"}` panic（P1） | 已有未提交修复 | **已修好，不再 panic**；但修复方式引入了新偏差（F1/F3）。见 §4 |

---

## F1（P1）Remote 参数边界不做类型约束校验，DSH 由描述符强制 —— 系统性未声明偏差

**位置**
- 根因：`packages/api/gateway/remote.go:566-577`（`typedDecoder`）
- 表现点（抽样）：`packages/api/session-controller/commands.go:705`（`request.Mode != "queue"`）
  / `:809`（`request.Mode == "steer"`）

**DSH 对照**
- `frontend/node_modules/@deepseek-ai/dsh-api-session-controller/lib/typert.host.js:1954-1975`：
  `session/prompt` 的参数 `mode` 是
  `z.union([z.literal("queue"), z.literal("steer")]).readonly()`（**必填**，且只允许两个字面量）；
  `content` 是 `z.array(z.union([text|image|file]))` 判别联合。
- 同一文件 `:390-395`：`session/create`；`:2138` 起为 `_strict` 版本（`z.strictObject`，拒绝未知键）。
- 校验失败路径：`dsh-api-gateway/src/index.ts:1666-1685`（`decode()`）→ 抛
  `gateway/input-invalid`，文案 `wire field "<field>" failed boundary validation`。
- DSH 全套 `dsh-api-*` 的 `typert.host.js` 里 **zod 字面量联合共 240 处**（session-controller 206、
  terminal-controller 26、job-controller 5、workspace-files 2、workspace-controller 1），
  Go 侧对这 240 处**没有一处**做等价校验。

**实际行为（真实 HTTP，隔离 `ZEOKEEL_HOME`）**

```
# 非法 mode（DSH 应为 gateway/input-invalid）
$ zcall session/prompt '{"request":{"requestId":"rq4","sessionId":"<SID>","mode":"bogusmode","content":[{"type":"text","text":"hi"}]}}'
{"type":"server-response","rpcId":"r1","result":{"ok":true,"value":{"accepted":true}}}     # ← 接受

# 缺省 mode（DSH 中 mode 是必填）
$ zcall session/prompt '{"request":{"requestId":"rq5","sessionId":"<SID>","content":[{"type":"text","text":"hi"}]}}'
{"type":"server-response","rpcId":"r1","result":{"ok":true,"value":{"accepted":true}}}     # ← 接受

# 未知字段（DSH 的 strictObject 会拒）
$ zcall session/cancel '{"request":{"sessionId":"<SID>","zzzUnknown":1}}'
{"type":"server-response","rpcId":"r1","result":{"ok":true,"value":{"accepted":true}}}     # ← 接受
```

**与 DSH 的差异**：`mode` 在 Go 里是自由字符串。`commands.go:809` 的判定是
`if request.Mode == "steer" { Steer } else { Followup }`——**任何**非 `"steer"` 的值（含拼写错误、
空串、缺省）都静默退化为 `queue` 语义。DSH 里同一个 `else` 分支是安全的，因为描述符已在边界上
把取值限死为两个字面量；Go 抽掉了描述符校验却保留了「else = followup」的乐观分支，于是客户端
一个拼写错误就静默变成另一种投递语义。`commands.go:705` 的 `request.Mode != "queue"` 同理——
空 continuation 路径的门禁依赖 `mode` 精确等于 `"queue"`，非法值走得通与否取决于字符串巧合。

**复现步骤**
```bash
cd /data/zeokeel && export TMPDIR=$PWD/.tmp/gotmp GOCACHE=$PWD/.gocache
go build -tags purego -o .tmp/zk ./cmd/zeokeel
source .tmp/audit/a2/lib.sh        # 见 §5，仓库外 ZEOKEEL_HOME
zkclean && zkboot
B=$BASEDIR/ws && mkdir -p "$B"
SID=$(zcall session/create '{"request":{"cwd":"'$B'"}}' | python3 -c 'import sys,json;print(json.load(sys.stdin)["result"]["value"]["sessionId"])')
zcall session/prompt '{"request":{"requestId":"rq4","sessionId":"'$SID'","mode":"bogusmode","content":[{"type":"text","text":"hi"}]}}'
zkstop
```

**建议修法**（三选一，按代价排序）
1. **最小堵漏**：在 `SessionCommandController.Prompt` 开头校验
   `request.Mode` ∈ {`"queue"`,`"steer"`}，按 DSH 的边界错误形态返回
   `gateway.NewRemoteError("gateway/input-invalid", "wire field \"request\" failed boundary validation", {"endpoint":"session/prompt","field":"request"})`。
2. **通用**：给 `typedDecoder`（`remote.go:566`）增加「描述符声明了字面量联合」的元数据，
   由 `bindArgs` 从结构体 tag 或生成的描述符表取，统一在 `decode` 阶段拒绝——这才对上 DSH 的
   `gateway/input-invalid` 位置。
3. **完整**：把 DSH 的 zod 描述符生成为 Go 代码（`tools/wireaudit` 已有 `zod.go` 解析器，可复用），
   逐字段 strict 校验。这是唯一能让 240 处字面量联合全部对齐的做法。

**已声明偏差 or 未声明偏差**：**未声明**。`docs/PARITY.md`、`docs/WIRE-AUDIT.md`、
`docs/REMOTE-MATRIX.md` 都只比「最小合法请求」的结果形状与失败码，未覆盖**非法输入**这一维，
所以矩阵里「不一致 0」与该缺陷并不矛盾——这是审计方法的盲区，不是矩阵算错。

---

## F2（P1）未知类型等边界错误以 `gateway/internal` 冒泡，掩盖真实原因

**位置**：`packages/api/session-controller/history.go`（`SessionAddress`，`:37-48`）→
`packages/session-query/session-query/observation.go:452`（`mapPersistenceFailure`）→
`packages/session/session-persistence-jsonl/format.go:224`（`EncodeSegment`）

**DSH 对照**：`dsh-api-session-controller/lib/typert.host.js`（`session_events_parameter_0`）中
`address` 是 `z.union([z.literal("session")…, z.literal("subagent")…])` 判别联合，
`kind` 非法或缺字段在边界即被拒为 `gateway/input-invalid`；DSH 永远走不到持久化层。

**实际行为（真实 HTTP）**
```
# 合法请求（对照）
$ zcall session/events '{"request":{"address":{"kind":"session","sessionId":"<SID>"}}}'
{"ok":true,"value":{"cursor":2,"records":[…permission/preset…, …sandbox/mode…]}}

# 非法 kind
$ zcall session/events '{"request":{"address":{"kind":"bogus"}}}'
{"ok":false,"error":{"code":"gateway/internal",
 "message":"failed to observe session \"\": cannot encode an empty path segment","details":{}}}

# kind=session 但缺 sessionId
$ zcall session/events '{"request":{"address":{"kind":"session"}}}'
{"ok":false,"error":{"code":"gateway/internal","message":"failed to observe session \"\": cannot encode an empty path segment"}}

# kind=subagent 但缺两个 id
$ zcall session/events '{"request":{"address":{"kind":"subagent"}}}'
{"ok":false,"error":{"code":"gateway/internal","message":"failed to observe session \"\": cannot encode an empty path segment"}}
```

**与 DSH 的差异**：三重问题叠加。
1. **错误码错**：客户端输入错误被报成 `gateway/internal`（服务端内部错误），DSH 是
   `gateway/input-invalid`（调用方可纠正）。
2. **文案误导**：`cannot encode an empty path segment` 泄露了「会话 id 编码」这个与用户请求
   毫无关系的内部实现细节；`session ""` 的空 id 本身也是未校验的产物。
3. **`gateway/internal` 掩盖真实原因**——正是任务描述里点名要查的那一类：
   `observation.go:452` 把一切非 not-found / 非 corruption 的持久化失败都压成
   `CodePersistenceFailed`，再被上层映射成 `gateway/internal`，真实的「参数缺失」信息丢失。

**复现**：同 F1 的夹具，把最后一行换成上面任一条 `session/events` 命令。

**建议修法**：`SessionAddress` 加判别校验（`kind` 必须 `session`/`subagent`；按 kind 校验必填空段），
失败返回 `gateway/input-invalid`（或 DSH 同款的边界形态）；并在
`observation.go:452` 之前拦截空 `SessionID`，避免让内部编码错误伪装成内部故障。

**已声明偏差 or 未声明偏差**：**未声明**。

---

## F3（P1）`INVALID_PROMPT_CONTENT` 是 Go 自造错误码，DSH 词汇表里不存在

**位置**：`packages/attachment/attachment/error.go:26`（加入 `attachmentErrorCodes`）、
`:50-55`（`NewPromptContentError`）；使用点 `packages/attachment/attachment/index.go:203`、`:213`

**DSH 对照**：`dsh-attachment/src/error.ts:14-32` 的 `ATTACHMENT_ERROR_CODES` 完整清单（22 个）
**不含** `INVALID_PROMPT_CONTENT`：

```
TOO_MANY_IMAGES, IMAGES_TOO_LARGE, UNSUPPORTED_IMAGE_TYPE, INVALID_IMAGE_BASE64,
INVALID_IMAGE, IMAGE_TYPE_MISMATCH, IMAGE_TOO_LARGE, IMAGE_TOO_MANY_PIXELS,
IMAGE_DIMENSION_TOO_LARGE, INVALID_FILE_BASE64, INVALID_ATTACHMENT_REF, ATTACHMENT_CORRUPT,
ATTACHMENT_WRITE_FAILED, ATTACHMENT_NOT_FOUND, ATTACHMENT_READ_FAILED,
ATTACHMENT_PROJECTION_UNSUPPORTED, IMAGE_REQUEST_TOO_LARGE, ATTACHMENT_FILES_UNSUPPORTED
```
（`grep -rn "INVALID_PROMPT_CONTENT" frontend/node_modules/@deepseek-ai/` → **0 命中**）

**实际行为**：`AdmitPromptContent` 的 `default` 分支（`index.go:213`）与 image 越界分支
（`:203`）现在返回 `AttachmentError{code:"INVALID_PROMPT_CONTENT"}`。虽然它已被加入
`attachmentErrorCodes` 白名单、且会被 `commands.go:774` 映射成
`session/attachment-invalid` + `details.reason = "INVALID_PROMPT_CONTENT"`，但
**`details.reason` 是跨进程消费者（Web 前端、SAP、其他 Host）读取的稳定词汇**——多出一个 DSH
从不产生的枚举值，属于线协议词汇表膨胀。

**为什么现在到不了**：`SessionController.Prompt`（`index.go:625`）已经用
`ValidatePromptContent` 先拒了未知类型，所以 attachment 层的这个分支在 prompt 路径上**不可达**；
`subagent/index.go:462-467` 那条路径把一切非 `text` 都强制改写成 `PartImage`，也构造不出未知类型。
即：这是一条**防御性死代码**，但它把一个 DSH 没有的错误码塞进了公开枚举。

**建议修法**：二选一。
- （推荐）判为内部不变量违反，返回 `fmt.Errorf`/`errors.New`（非 `AttachmentError`），
  由上层映射成 `gateway/internal`——语义正确（到这一步说明调用链有 bug，不是用户输入问题），
  且不污染 `details.reason` 枚举。
- 或从 `attachmentErrorCodes` 白名单移除 `INVALID_PROMPT_CONTENT`，则 `CodeOf` 返回 `""`，
  映射为 `gateway/internal`，同样不泄露新枚举值。

**已声明偏差 or 未声明偏差**：**未声明**（这个码是本次未提交修复新引入的）。

---

## F4（P2）workspaceFiles 的 read/readBytes/stat/baseFile 不做工作区围栏 —— 与 DSH 一致，但信任模型未声明

> **本条是对前一轮 `docs/AUDIT-2026-12-06-runtime.md` 场景 8「P0」的定性修正。**
> 机制描述沿用 lead 与 runtime 审计的行级定位（正确），但**根因不是移植遗漏**。

**位置**
- `packages/api/workspace-files/index.go:585` `locateFile()` —— 只调 `inspect()`（`:545`，仅 `Lstat`），
  然后 `fs.Resolve(path, Cwd: workspaceRoot)` + `fs.Stat`，**不调 `confine()`**。
- 调用方 4 处，全部绕过围栏：
  `Read` `:312`、`ReadBytes` `:345`、`Stat` `:383`、`relativePath`（`baseFile`）`:485`。
- `confine()`（`:568`，唯一执行 `fs.Contains(root,target)` / `WorkspaceDescent` 回
  `CodeOutsideWorkspace` 的地方）**全文件只被 `List` 调用一次**（`:405`）。

**DSH 对照（决定性证据 —— 这是设计，不是遗漏）**
- `dsh-api-workspace-files/src/index.ts:521-545` 的 `locateFile` **与 Go 同构**：
  `inspect` → `fs.resolve` → `fs.stat`，同样**不调 `confine`**。
- 同一文件 `confine` 的**唯一调用点**是 `:362`，在 `list` 里。与 Go 的 `:405` 一一对应。
- `src/index.ts:331`（`stat` 的 JSDoc）明写：`absolute path or path relative to the workspace
  root; **files outside it are allowed**`；`:272`（`read`）、`:295`（`readBytes`）同。
- `README.md:41`：`The composed filesystem decides whether the path is readable;
  **the service does not impose workspace containment on file reads**.`
- `README.md:12`：`File reads and watches **may target paths outside the workspace**.`

**实际行为（真实 HTTP，隔离 `ZEOKEEL_HOME`，session cwd = `<BASEDIR>/ws`）**
```
$ zcall workspaceFiles/stat '{"workspaceFileScopeId":"<SID>","path":"/etc/shadow"}'
{"ok":true,"value":{"absolutePath":"/etc/shadow","version":"2050:524601:678:…","bytes":678}}

$ zcall workspaceFiles/read '{"workspaceFileScopeId":"<SID>","path":"/etc/hostname","range":{}}'
{"ok":true,"value":{"absolutePath":"/etc/hostname","bytes":14,"offset":1,"text":"maniac-server","lines":1,"eof":true}}

$ zcall workspaceFiles/list '{"workspaceFileScopeId":"<SID>","path":"/etc"}'
{"ok":false,"error":{"code":"workspace-file/outside-workspace","message":"\"/etc\" is outside the workspace"}}

# 用 A 会话的 scope 读 B 工作区的绝对路径（同为已授权客户端）
$ zcall workspaceFiles/read '{"workspaceFileScopeId":"<SID_A>","path":"<BASEDIR>/wsB/b.txt","range":{}}'
{"ok":true,"value":{"absolutePath":"…/wsB/b.txt","bytes":9,"text":"SECRET-B","eof":true}}

# 伪造 sessionId → 被 lookup 挡住
$ zcall workspaceFiles/read '{"workspaceFileScopeId":"session-doesnotexist","path":"/etc/hostname","range":{}}'
{"ok":false,"error":{"code":"gateway/lookup-not-found","message":"typert gateway: workspaceFiles/read: lookup provider \"workspaceFileScope\" did not resolve the requested identity",…}}
```

**上层鉴权是否真的承担了围栏责任（lead 要求核实的三点）**

| 问题 | 核实结果 | 依据 |
|---|---|---|
| `workspaceFiles/*` 是否校验调用者对 `sessionId` 的所有权？ | **不校验，也不需要**：所有权不按会话区分——所有已认证 Peer 都是 `owner` | `packages/client/connection/rpc_host.go:76` `NewPeer(ctx, PeerOptions{Principal: OwnerPrincipal()})` |
| 任意已连接客户端能否用别人的 sessionId 读别人的工作区？ | **能，但这是 owner 的固有权力**（owner 本可读本机任意文件）；真正的边界在 `lookup` 只接受**真实存在**的 sessionId（伪造 → `gateway/lookup-not-found`） | 上面的伪造用例 |
| 匿名/低权限令牌能否调 read/readBytes？ | **不能**：无 cookie 一律 401 | 实测 `curl --data … /api/workspaceFiles/stat` → `unauthorized` |
| 非 owner 策略是否存在 | 只有 `liveshare`（share-viewer）注册了非 owner 策略，**与 DSH 完全相同** | Go `packages/experimental/liveshare/index.go:366`；DSH `dsh-experimental-liveshare/src/host/share-host.ts:308` |
| DSH 侧是否有相同鉴权假设 | **是**：`dsh-host-authentication-token/src/index.ts:38,72` 两条路径（浏览器 cookie / API 令牌）**都** `createPeer({ principal: { kind: 'owner' } })` | — |
| 暴露面是否被 `--host` 放大 | **被削弱**：`zeokeel web` 拒绝通配地址（`--host` 只收本地接口的具体字面量，`0.0.0.0` 被拒）；令牌是 43 字符随机串，`/connect` 握手一次换 cookie | `zk web --help` 实测输出 |

**判定**：**ZeoKeel 的鉴权面与 DSH 等同**（同样的单 owner Peer、同样的 `resource: 'session'` lookup
声明——Go `index.go:696` vs DSH `src/index.ts:249`、同样的「无 `--host` 通配」）。
因此按 lead 的判定口径，本条降为 **P2「设计面已声明的安全暴露」**，不修代码；
但它是一个**未写进 ZeoKeel 文档**的信任模型——DSH 的 README 写得很清楚，ZeoKeel 的
`packages/api/workspace-files/PARITY.md` 的 Deviations 一节**没有**记录这一点。

**顺带核实（lead 第 3 问）**
- **`changes`/watch**：`index.go:475` → `changes.go:98 Follow(...)`。**目录**目标在
  `changes.go:157` 做了围栏（`fs.Contains` / `WorkspaceDescent` → `CodeOutsideWorkspace`），
  **文件**目标按读权限放行。DSH `src/changes.ts:76-77` 的 `stat` 闭包是**逐字相同**的逻辑
  （只在 `info.type === 'directory'` 时检查）。→ **一致，无偏差**。
- **`search` 的 `excludedPaths` 能否被绝对路径绕过**：`index.go:465-468` 把 `excluded` 原样传给
  `SearchWorkspace`，`Cwd` 固定为 `w.fs.ProcessPath(root)`（工作区根）。
  DSH `src/index.ts:410-417` 的 `searchWorkspace({ cwd: this.ctx.fs.processPath(root), …excludedPaths… })`
  **完全同参**。excludedPaths 只做排除（收紧），不扩大搜索范围，**不构成绕过**。
- **本模块没有 write/mkdir/rename/remove**：`methods`（`index.go:730-749`）只注册
  read/readBytes/stat/list/search/changes 六个，注释与 DSH README 均写明
  `The service exposes no mutation operation`。→ 任务里「查 write/list/search/watch/mkdir 是否同样围栏」
  的答案：**无 write/mkdir 入口；list/search/changes 围栏齐全且与 DSH 同构**。

**建议修法（不改代码，改文档）**：在 `packages/api/workspace-files/PARITY.md` 的 Deviations 前
补一节 "Trust model"，明确写出：`read`/`readBytes`/`stat`/`baseFile`/文件级 `changes`
**故意不做工作区围栏**，围栏由「已认证 Peer 全部是 owner + 令牌握手」承担；并引用 DSH
`README.md:41`。若产品上希望有更强的隔离（例如将来引入非 owner Peer），则需要在 `locateFile`
内复用 `confine`，但**那会偏离 DSH，必须先作为偏差立项**。

**已声明偏差 or 未声明偏差**：**设计已存在于 DSH（故非移植偏差），但在 ZeoKeel 文档中未声明**。

---

## F5（P2）`session/create` 相对 `cwd` 解析为服务端进程 cwd —— 与 DSH 一致，文档未声明

**位置**：`packages/api/session-controller/commands.go:396-401`
（`cwd := c.defaultCwd; if target != nil {…} else if request.Cwd != nil { cwd = *request.Cwd }`）
→ `:418-423` `CreateSession(Cwd: cwd)`。

**DSH 对照**：`dsh-api-session-controller/src/commands.ts:133`
`const cwd = workspace?.path ?? request.cwd ?? this.defaultCwd`（不要求绝对路径、不做 resolve），
再交给 `src/agent.ts:441` `await mkdir(cwd, { recursive: true })`——Node 的 `mkdir` 对相对路径
**就是**相对进程 cwd。→ **行为与 Go 完全一致**。

**实际行为**
```
$ zcall session/create '{"request":{"cwd":"relative/dir"}}'
{"ok":true,"value":{"sessionId":"session-dc64568e-…","agentPreset":"standard"}}
$ ls -d /data/zeokeel/relative
/data/zeokeel/relative          # ← 落在服务端进程 cwd（zkboot 在此 cwd 启动）
```
（已清理该测试目录。）

**判定**：**不是缺陷**，是 DSH 上游语义。前一轮 runtime 审计的 D4 描述现象正确，但应同样改判。
仓库文档没有记录「相对 cwd 会落在服务端进程 cwd」这一语义。

**建议修法**：文档（`docs/WIRE-AUDIT.md` 或 `PARITY.md`）记录该语义即可；若产品希望收紧，
应作为**声明偏差**在边界拒绝非绝对 `cwd`（DSH 不做，属偏离）。

**已声明偏差 or 未声明偏差**：DSH 原生行为，ZeoKeel 未声明。

---

## F6（P2）没有 uplink 的 stream 方法收到 `item` 帧被静默吞掉（不报 `gateway/protocol`）

**位置**：`packages/api/gateway/stream_server.go:297-300`
```go
case "item":
    if stream != nil {
        stream.inbox.push(message.Value, len(text))
    }
```
`uplinkInbox.push`（`:603-624`）只校验「end 之后收到 item」与「溢出」，**不校验该方法是否声明了
uplink**。`invocation.uplink` 的 codec 在 `index.go:704-708` 取 `method.Uplink`（nil = 仅 JSON 安全）。

**实际行为**（真实 WebSocket，`/api/remote.mux`，对 `session/observeEvent` —— 无 uplink 的 stream）
```
STATUS: HTTP/1.1 101 Switching Protocols
frame op=1 len=56: {"type":"item","streamId":"s1","value":{"type":"ready"}}
frame op=9 len=1: b'1'      # 心跳 ping
frame op=9 len=1: b'2'
after item: b'3'            # 发了 {"type":"item","streamId":"s1","value":1} 之后的下一帧仍是心跳
```
即：uplink item 被推进 inbox，之后 `pump`（`:392`）排干 downlink 就 `active.inbox.fail(...)`，
帧永远不会被任何消费者读到，**也没有任何错误帧回给客户端**。

**与 DSH 的差异**：**基本一致（非缺陷）**。DSH `dsh-api-gateway/src/index.ts:823-825` 对没有
uplink 描述符的方法用 `SRC_JSON_CODEC` 兜底，同样不拒绝；`:512-513` 只在
`$events` 这条 Gateway 自有流上主动 `releaseUplink`。→ 行为相同。
**唯一可挑的是**：Go 这里既不报错也不像 DSH 那样在 `$events` 上显式 release，语义略靠隐式。
不影响协议兼容。

**建议修法**：可选——在 `push` 时若 `method.Uplink == nil` 且端点不是 `$events`，按
`gateway/protocol` 报错（比 DSH 更严，需作为**声明偏差**）；或不做，记录在
`docs/WIRE-AUDIT.md`。**不建议**在无 DSH 依据下单方面收紧。

**已声明偏差 or 未声明偏差**：与 DSH 一致，无需声明。

---

## §4 上一轮遗留项与未提交修改的逐条核实

工作树 `git diff` 共 10 个文件，本作用域内 3 个：

### 4.1 `packages/api/session-controller/index.go`（+3）—— F1/F3 相关

`index.go:625-627` 在 `Prompt` 里插入：
```go
if err := ValidatePromptContent(request.Content); err != nil {
    return SessionPromptValue{}, gateway.NewRemoteError("gateway/bad-request", err.Error(), map[string]any{})
}
```
**核实结果：panic 确实被修掉了。** 全非法类型实测：
```
[{"type":"bogus","text":"hi"}]  → gateway/bad-request  unknown prompt content type "bogus"
[{"type":"bogus"}]              → gateway/bad-request  unknown prompt content type "bogus"
[{"type":"IMAGE","text":"x"}]   → gateway/bad-request  unknown prompt content type "IMAGE"
[]                              → session/agent-busy   （空数组=continuation，DSH 语义）
[{"type":"text","text":"   "}]  → gateway/bad-request  prompt content must include non-whitespace text or an attachment
[{"type":"image"}]              → session/attachment-invalid / INVALID_IMAGE_BASE64
[{"type":"file"}]               → session/attachment-invalid / FILE_NOT_STAGED
[{"type":"text","text":"hello"}]→ ok accepted:true
```
**但修法与 DSH 不一致**（⇒ F1）：DSH 在**边界**用 zod 判别联合拒绝，报
`gateway/input-invalid` + `wire field "request" failed boundary validation`；Go 在**业务方法内部**
拒绝，报 `gateway/bad-request` + 自造文案。两者错误码与文案都不同。

### 4.2 `packages/api/session-controller/commands.go`（+16）—— `ValidatePromptContent`

`commands.go:88-101`：逐 part 检查 `Type ∈ {PromptPartText, PromptPartImage, PromptPartFile}`。
**核实正确性**：覆盖了全部三类合法值、大小写敏感（`IMAGE` 被拒，与 DSH 的 `z.literal` 一致）。
**⚠ 但 `HasPromptContent`（`:81-87`）的位置问题仍在**：`ValidatePromptContent` 现在排在
`HasPromptContent` 之前（`index.go:625` 先于 `:628`），顺序正确。

### 4.3 `packages/attachment/attachment/`（+21）—— 见 F3

`error.go` 加 `INVALID_PROMPT_CONTENT` + `NewPromptContentError`；`index.go:196-216` 把原来的
`default:` 拆成 `case part.Type == PartImage:`（带 `next >= len(refs)` 越界保护）与
`default:`（未知类型）。
**核实正确性**：原 `default` 分支对任意非 text/file 且 `Image==nil` 的 part 都执行
`refs[next++]`——当 `refs` 为空时 `refs[0]` 越界 panic（Go slice 越界，不是 nil 解引用）。
新代码两条路径都返回错误，**不会 panic**。
**遗留偏差**：DSH `dsh-attachment/src/index.ts:151-156` 的 `content.map` 里，未知类型会走到
`:155` `refs[next++]` 得到 `undefined` 再被当作 `ImageAttachmentRef`（JS 里不 panic，但结果非法）；
Go 在这里**比 DSH 更严**，方向是对的，问题只在错误码命名（F3）。

### 4.4 其余 7 个未提交文件 —— 不在本作用域

`apps/cli/startup_diagnostics.go`、`packages/experimental/environment-ssh/artifact.go`、
`packages/fs/fs-local/fsio.go`、`packages/preset/agent-preset/skills.go`、
`packages/ptc-runtime/ptc-runtime-node/bootstrap.go`、`packages/util/fsmode/fsmode.go`
属审计 B/C/E 的作用域，**未审计**。

---

## §5 核对过且一致（抽样清单）

逐项与 DSH 源码/描述符对照，**结论：一致，无需改动**。

| # | 项 | ZeoKeel | DSH 对照 | 结论 |
|---|---|---|---|---|
| 1 | `prompt` 的 `hasPromptContent` 判据 | `commands.go:81-87`（非 text 即算内容；text 需 trim 后非空） | `src/commands.ts:67-69` | 逐字一致 |
| 2 | `prompt` requestId 幂等去重 | `commands.go:687,737,781,830,844`（5 个检查点） | `src/commands.ts:345,371,386,400`（4 处） | 语义一致（Go 在 `:830` 另加一次，对应 DSH 的 `using binding` 退出路径） |
| 3 | `prompt` 空 content = 失败续跑 | `commands.go:697-713`，`Mode` 必须 `queue` | `src/commands.ts:348-355` | 一致 |
| 4 | `prompt` 图片模态校验 | `commands.go:736-747`，`MODEL_DOES_NOT_SUPPORT_IMAGES` | `src/commands.ts`（同码同文案） | 一致 |
| 5 | `cancel` 语义（keepInbox、subagent 归属、not-attached） | `commands.go:990-1010` | `src/commands.ts:550-564` | 逐字一致（`session/not-found` / `not found (not attached)` / `keepInbox: true`） |
| 6 | `session/create` workspaceId⊕cwd 互斥 | `commands.go:360-363` | `src/commands.ts:121-123` | 文案逐字一致 |
| 7 | `session/create` 相对 cwd | 见 F5 | `src/commands.ts:133` + `src/agent.ts:441` | 一致 |
| 8 | `workspaceFileScope` lookup 声明 | `index.go:70-74`，`Resource: "session"`，`wire: workspaceFileScopeId` | `src/index.ts:246-249`（`resource: 'session'`） | 一致 |
| 9 | lookup 未命中错误 | `gateway/index.go:799`：`lookup provider %s did not resolve the requested identity` | `dsh-api-gateway/src/index.ts:1090-1093` | 文案逐字一致 |
| 10 | `workspaceFiles` 6 个方法名与参数顺序 | `index.go:730-749` | `src/index.ts` 各 `@Remote` | 一致 |
| 11 | `workspaceFiles/list` 的 `confine` 与 `workspaceDescent` 二级判定 | `index.go:405,568-581` | `src/index.ts:362,502-517` | 一致 |
| 12 | `changes` 目录围栏 / 文件放行 | `changes.go:157-161` | `src/changes.ts:76-77` | 一致（含 `'Directory is outside the workspace'` 文案） |
| 13 | `search` 的 cwd/excludedPaths/上限 | `index.go:461-468` | `src/index.ts:405-418` | 一致 |
| 14 | `workspaceFiles` 错误码全集 | `CodeNotText/CodeNotFound/CodeNotRegularFile/CodeNotDirectory/CodeTooLarge/CodeOutsideWorkspace/CodeSearchFailed/CodeWatchUnsupported` | `src/index.ts` 同名 RemoteError | 一致 |
| 15 | 网关 6 类边界错误码 | `gateway/remote_error_codes.go:18-24`（`arguments-invalid`/`input-invalid`/…） | `dsh-api-gateway/src/remote-error-codes.ts:14-33`（20 个） | 一致（且 `gateway_test.go:204-207` 已把文案骨架钉死） |
| 16 | `args fields do not match the descriptor` 文案 | `gateway/index.go`（`gateway_test.go:204`） | `src/index.ts:1632` | 一致 |
| 17 | CORS | Go 全仓**无** `Access-Control-*` | DSH `dsh-host-webserver`/`dsh-api-gateway` **无** | 一致（同源 UI，两侧都不发 CORS 头） |
| 18 | `/api/remote.mux` 101 + 双向字节 + 心跳 | 实测 `HTTP/1.1 101 Switching Protocols`；`ready` 帧；op=9 ping | `src/index.ts` 升级路径 + heartbeat | 一致 |
| 19 | mux 帧解析 key 集合（`open`/`item`/`end`/`cancel` 严格键） | `stream_protocol.go:202-232`（`exactKeys`） | `dsh-api-gateway` stream-protocol | 一致 |
| 20 | Peer principal 模型 | `rpc_host.go:76` 单 owner Peer | `dsh-host-authentication-token/src/index.ts:38,72` 均 `{kind:'owner'}` | 一致 |
| 21 | `--host` 拒绝通配 | `zk web --help`：`wildcard addresses are rejected` 实测 | DSH 同约束 | 一致（比 runtime 审计担心的更安全） |
| 22 | 无 cookie → 401 | 实测 `/api/workspaceFiles/stat` → `unauthorized` | `dsh-host-authentication-token` 401 路径 | 一致 |

**旁路观察（非缺陷，但矩阵口径需注意）**：`docs/REMOTE-MATRIX.md` 的「一致 277 / 不一致 0」
是基于**最小合法请求**的比对。因为两侧都会因为 `mode` 等字段缺省而落到同一条分支，非法输入维度
的偏差（F1/F2）在矩阵里天然不可见。建议在 REMOTE-MATRIX 的判据说明里加一行：**非法输入与
边界校验不在矩阵覆盖范围**，指向本报告 F1/F2。

---

## §6 未覆盖 / 局限

1. **297 vs 288 vs 9（D5 动态 Cordis 面）未核实完成**。任务要求核实「README 声称差 9 个属 D5
   动态 Cordis 面是否真可解释」。本轮我把工作重心放在了用户点名的三项遗留问题与授权面上，
   **没有独立重新枚举这 9 个方法**（`tools/wireaudit` 的 `-matrix` 产物只覆盖「两边都有」的 288 个，
   差集不在产物里）。**这是本报告最大的未覆盖项**，建议由审计 G（文档可信度）或另起一轮用
   `tools/wireaudit` 重新枚举 297 全集后对差集。可复核起点：
   `README.md:35-36`、`docs/REMOTE-MATRIX.md:8-14`、`tools/wireaudit/dsh.go`。
2. **未逐条核对 288 个方法**。本轮是「抽样 + 用户点名的重点路径」：完整对照了
   session-controller 的 create/selectModel/fork/prompt/cancel/updateQueue/events/page/follow/
   observeEvent 类，workspace-files 全部 6 个，gateway 的边界错误与 mux，remote-access 的策略面。
   **settings-controller、workspace-controller、terminal-controller、job-controller 只有静态抽查**
   （描述符存在性、错误码命名），**未做真实调用比对**。
3. **`apps/web` 浏览器代码未审计**。`packages/api/workspace-files/PARITY.md` 明写
   `src/client/**` not ported；`apps/web` 的实际前端是本仓 Go 内嵌资源，本轮没打开其行为面
   （前端与 DSH `dsh-web-frontend` 的比对属审计 G 或单独一轮）。
4. **writer-held 跨进程语义只依赖前一轮结论**（`docs/AUDIT-2026-12-06-runtime.md` 记为
   「有 `session/writer-held` 保护」），本轮**没有重新跑双进程并发写**。
5. **真实模型调用未验证**。所有 prompt 用例只验证到「accepted:true」，未接真实 LLM，
   所以「已 aborted 的请求不触发模型调用」这条**只能从代码路径论证**
   （`index.go:622` `aborted(signal)` 在准入最前；`commands.go:687` 去重在任何模型交互之前），
   没有端到端证据。
6. **Windows / macOS 行为未测**。`win32Resolve`/`win32Root`（`workspace-files/index.go:770-818`）
   只有单测覆盖，本轮是 Linux 实测。
7. **F1 的修法 3（生成 zod 描述符）未做可行性验证**：`tools/wireaudit/zod.go` 能解析 DSH 的 zod
   描述符，但能否生成够 Go 用的 strict codec 未验证。

---

## §7 夹具（仓库外，可复跑）

`/data/zeokeel/.tmp/audit/a2/`：`lib.sh`（`zkboot`/`zcall`/`zkstop`，`ZEOKEEL_HOME` 与 `TMPDIR`
都在 `.tmp/audit/a2/run` 下）、`wsprobe.py`/`wsprobe2.py`（WebSocket 101 + 帧解析）、
`png.b64`（2×2 PNG，用于图片准入用例）、`enums.py`（统计 DSH 描述符字面量联合数量）。
所有测试目录均在 `/data/zeokeel/.tmp/` 下，**未写入 `packages/` 或 `apps/`**；构建用
`TMPDIR=/data/zeokeel/.tmp/gotmp GOCACHE=/data/zeokeel/.gocache`。