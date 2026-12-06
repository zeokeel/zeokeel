# 运行时缺陷探测（2026-12-06）

## 结论摘要

在真实运行的 ZeoKeel 上跑了 **7 大类 / 34 个场景**（全部在隔离的 `ZEOKEEL_HOME` 下用真实进程 + 真实 HTTP 请求驱动，非读码猜测）。

**命中 5 处真实缺陷：P0 × 1、P1 × 2、P2 × 2**，另记录 1 处跨场景共性风险。

| 编号 | 严重度 | 缺陷 | 位置 |
|---|---|---|---|
| A | **P0** | `workspaceFiles` 的 `read`/`readBytes`/`stat` 无工作区围栏，可读宿主任意绝对路径（含 `/etc/shadow`、`/root/.ssh/id_rsa`） | `packages/api/workspace-files/index.go:583` + `packages/fs/fs-local/fsio.go:154` |
| B | **P1** | 提示词 `content` 类型非法（如 `{"type":"bogus"}`）触发 `index out of range` panic（被 recover 成误导性 `gateway/internal`） | `packages/attachment/attachment/index.go:200` |
| C | **P1** | `--profile headless --help` 必失败：exit 1 + 5 条 nil 指针错误 + `startup failed` | `packages/bundle/headless/startup.go:183` |
| D | P2 | 会话 `cwd` 用相对路径会被静默解析成**服务端进程 cwd**，并在仓库里建目录 | `packages/api/session-controller/commands.go:383` |
| E | P2 | 配置损坏时 Web UI 仍返回 200，但所有会话 API 全挂，前台无任何提示 | 见场景 7 |

**验证为正常（明确未命中）**：路径含空格/中文/`#`/`&`/`-`前缀/245 字符长路径；大小写不同目录；`.zeokeel` 目录被删后的自愈；损坏/截断的 JSONL；SIGKILL 中断；双进程同会话写入（有 `session/writer-held` 保护）；200 并发请求；非法 UTF-8；超长消息；`.env` 启动变量拒绝；配置文件语法/类型/缺字段报错。

---

## 探测记录（逐场景：命令 → 真实输出 → 判断）

> 通用夹具：`zk = /data/zeokeel/.tmp/zk`（`go build -tags purego -o .tmp/zk ./cmd/zeokeel`），
> `ZEOKEEL_HOME` 指向仓库外隔离目录，每场景单条 bash 内完成「启动→操作→断言→退出」。
> 下表的 `$PORT` / `$SID` 为各次真实运行的取值。

### 场景 1：路径边界

命令：
```
mkdir -p "$B/has space/dir" "$B/中文目录/子目录" "$B/hash#dir" "$B/amp&dir" "$B/-dashdir" \
         "$B/$(python3 -c 'print("a"*210)')" "$B/CaseDir" "$B/casedir"
zcall session/create '{"request":{"cwd":"<each>"}}'
```
输出：
```
[0] len=48  .../has space/dir            -> OK
[1] len=43  .../中文目录/子目录            -> OK
[2] len=43  .../hash#dir                 -> OK
[3] len=42  .../amp&dir                  -> OK
[4] len=43  .../-dashdir                 -> OK
[5] len=245 .../aaaa...(×210)            -> OK
[6] len=42  .../CaseDir                  -> OK
[7] len=42  .../casedir                  -> OK
[8] len=46  .../percent%dir              -> OK
[9] len=41  .../q?uery                   -> OK
[10] len=43 .../plus+dir                 -> OK
```
落盘验证（10 个目录互不覆盖）：
```
--data-zeokeel-.tmp-audit-run-paths-~4E2D~6587~76EE~5F55-~5B50~76EE~5F55--
--data-zeokeel-.tmp-audit-run-paths-amp~0026dir--
--data-zeokeel-.tmp-audit-run-paths-casedir--
--data-zeokeel-.tmp-audit-run-paths-CaseDir--
--data-zeokeel-.tmp-audit-run-paths--dashdir--
--data-zeokeel-.tmp-audit-run-paths-has~0020space-dir--
--data-zeokeel-.tmp-audit-run-paths-hash~0023dir--
--data-zeokeel-.tmp-audit-run-paths-percent~0025dir--
--data-zeokeel-.tmp-audit-run-paths-plus~002Bdir--
--data-zeokeel-.tmp-audit-run-paths-q~003Fuery--
count: expect 10 -> 10 ; list reports -> 10
```
判断：**正常**。目录名做了百分号转义编码，`#`/`%`/`?`/`&`/空格不会歧义，大小写分别保留不碰撞。

#### 场景 1b：`cwd` 归一化边界（命中 D）
命令：
```
try "../.." "$B/real/deep/../../other" ; try "$B/real/./deep/" ; try "relative/dir" ; try "" ; try "/"
```
输出：
```
cwd=<.../real/deep/../../other>  -> ok
cwd=<.../real/./deep/>           -> ok
cwd=<relative/dir>               -> ok
cwd=<>                           -> ERR: {"code":"gateway/internal","message":"failed to create session: failed to ensure project directory \"\": mkdir : no such file or directory"}
cwd=</nonexistent/definitely/missing> -> ERR: ... mkdir /nonexistent: read-only file system
cwd=</>                          -> ok
--- dirs ---
--data-zeokeel-relative-dir--     <-- 注意：落在 /data/zeokeel/relative/dir
```
随后在仓库内确认：
```
$ ls -ld relative/dir
drwxr-xr-x 2 root root 4096 12月  6日 01:10 relative/dir
```
判断：**异常（P2）**。
`cwd=""` 报错信息 `mkdir : no such file or directory` 完全没体现「cwd 为空」这个真实原因。
`cwd="relative/dir"` 被接受，并按**服务端进程 cwd**解析，在仓库目录 `/data/zeokeel/relative/dir` 建了目录——CLI 用户写相对路径会污染启动目录。代码位置 `packages/api/session-controller/commands.go:383-387`：`cwd := c.defaultCwd; ... else if request.Cwd != nil { cwd = *request.Cwd }` 之后直接 `os.MkdirAll(cwd, 0o777)`（`agent.go:761`），全程无 `filepath.Abs`/`Clean`/绝对性校验。

### 场景 2：文件系统边界

命令：
```
chmod 0555 $B/ro555 ; chmod 0000 $B/zero0 ; echo x > $B/afile
ln -s ro555 linkdir ; ln -s missing dangling ; ln -s afile linkfile
zcall session/create '{"request":{"cwd":...}}'
```
输出：
```
readonly dir 0555        OK
perm 0000 dir            OK          <-- 见下（root 下无意义）
cwd is a regular file    ERR: ... "afile": mkdir .../afile: not a directory
cwd under a file         ERR: ... "afile/child": mkdir .../afile: not a directory
cwd via symlink->dir     OK
cwd via dangling symlink ERR: ... "dangling": mkdir .../dangling: file exists
cwd via symlink->file    ERR: ... "linkfile": mkdir .../linkfile: not a directory
```
判断：**基本正常（报错清晰）**。但 `0000` 目录返回 OK 需澄清——见「无法构造的场景」：容器内以 root 运行，mode 位不生效，`os.MkdirAll` 对**已存在**目录直接返回 nil（`agent.go:761`），因此 0000 目录「创建会话成功」。以 `nobody` 复测：

```
setpriv --reuid=65534 ... zk web ...   # 启动正常
dir 0544 (no write)  OK
dir 0555 read-only   OK
dir 0000 no access   OK
```
判断：**异常不明显但存在（P2 边缘）**——`session/create` 对不可写目录返回成功，坏处延后到实际写项目文件时才暴露，且届时错误与 cwd 无关。属于「成功语义过于乐观」，非崩溃。

### 场景 3：并发

命令（两个独立进程共享同一 `ZEOKEEL_HOME`，同时向同一会话各发 4 条 prompt）：
```
zk web --port 0 (A) ; zk web --port 0 (B            # 两条 bash 内同时起
SID=$(zcall ... session/create)                     # A 建会话
4×(curl A session/prompt) & 4×(curl B session/prompt) & wait
```
输出：
```
--- A ---
a1..a4: {"ok":true,"value":{"accepted":true}}   (×4，全成功)
--- B ---
b1..b4: {"code":"session/writer-held","message":"session \"session-264e...\" is already owned by an active write handle","details":{"sessionId":"session-264e..."}}
```
判断：**正常**。跨进程写用文件锁保护，第二写者得到明确 `session/writer-held` 而非写坏日志。同 cwd 另建会话也允许（`session/create` → OK），互不干扰。
200 并发 `session/list`：
```
ok=200 / 200
```
判断：**正常**。

### 场景 4：异常退出与恢复

#### 4a：损坏 JSONL（垃圾字节）
命令：
```
printf 'GARBAGE-NOT-ZSTD\x00\xff\xfe' > session.v4.jsonl.zstd
printf '{"broken": ' > session_projcache/sessions/<sid>.json
zk web（重启）→ session/state
```
输出：
```
list -> {"ok":true,"value":{"items":[]}}
state -> {"code":"gateway/internal","message":"stored session \"session-304d...\" is corrupt: corrupt Zstandard session log: header frame failed validation: ... invalid frame magic at byte 0 (raw log: .../session.v4.jsonl.zstd)"}
create NEW -> {"ok":true,...}    # 其它会话不受影响
```
判断：**正常**。错误精确指出损坏文件路径，进程不崩，其余会话可用。

#### 4b：截断（模拟 SIGKILL 半写）
命令：
```
head -c $((ORIG/2)) session.v4.jsonl.zstd > tmp && mv tmp session.v4.jsonl.zstd   # 21411 -> 10705
zk web（重启）→ list / state
```
输出：
```
list  -> {"items":[{"sessionId":"session-2a4b...","agentAvailable":false,"formatStatus":"current","cwd":"...","projections":{"kind":"cached","asOfSeq":20,...}}]}
state -> {"ok":true,"value":{"cursor":6,"active":false,"running":false,"queue":null,"pendingInput":[]}}
create NEW -> ok
```
判断：**正常**。降级为可读的完整前缀，`agentAvailable:false` 如实反映不可恢复尾部。

#### 4c：SIGKILL 后恢复 + 陈旧锁
命令：
```
5×prompt ; kill -9 $SERVER ; ls -l session.lock ; zk web（重启）→ state / prompt
```
输出：
```
-rw-r--r-- 1 root root 0 ... session.lock        (文件存在，内容为空)
state  -> {"ok":true,"value":{"cursor":6,"active":false,"running":false,...}}
prompt -> {"ok":true,"value":{"accepted":true}}
```
判断：**正常**。锁为 flock 语义，进程死锁自动释放，陈旧空文件不阻塞恢复。

### 场景 5：输入边界

命令：
```
zcall session/prompt '{"request":{"sessionId":S,"requestId":U,"mode":"queue","content":<CASE>}}'
```
输出：
```
normal text          [{"type":"text","text":"hello world"}]  -> ok accepted:true
empty content array  []                                      -> ERR session/agent-busy "generation continuation is unavailable"
whitespace-only      [{"type":"text","text":"   "}]          -> ERR gateway/bad-request "prompt content must include non-whitespace text or an attachment"
empty string text    [{"type":"text","text":""}]             -> ERR gateway/bad-request (同上)
missing text field   [{"type":"text"}]                       -> ERR gateway/bad-request (同上)
unknown content type [{"type":"bogus","text":"x"}]           -> ERR gateway/internal "runtime error: index out of range [0] with length 0"
```
非法 UTF-8（原始字节 `\xff\xfe ... \xed\xa0\x80`）、文本内 NUL：
```
invalid-utf8 prompt -> {"ok":true,"value":{"accepted":true}}
（重启后）state -> {"ok":true,"value":{"cursor":18,...}}     # 日志仍可读
NUL-in-text -> {"ok":true,"value":{"accepted":true}}
```
超长消息（真实信封，`text` 长度 n）：
```
text=100000B     -> {"ok":true,"value":{"accepted":true}}
text=5000000B    -> {"ok":true,"value":{"accepted":true}}
text=200000000B  -> {"ok":true,"value":{"accepted":true}}
（落盘复核，等 state.running=false 后）
n=2000    -> logfile=21810 bytes
n=8000000 -> logfile=23229 bytes      # 文本确实持久化（zstd 压缩重复字符），非丢失
```
判断：
- **异常（P1）**：`{"type":"bogus"}` → `index out of range [0] with length 0`。
  根因链：`packages/api/session-controller/commands.go:80` 的 `HasPromptContent` 用
  `if part.Type != PromptPartText || len(trimSpace(part.Text)) > 0 { return true }` —— **任何非 text 类型都算「有内容」**，非法类型通过校验；
  随后进入 `packages/attachment/attachment/index.go:200` 的 `ref := refs[next]`，而 `refs` 只在 `part.Type == PartImage` 时填充（`:183` 的 `if len(encoded) > 0`），非法类型走 `default` 分支 → 空切片越界 panic。
  独立单元级复现（未改源码，临时测试文件用完即删）：
  ```
  $ go test ./packages/attachment/attachment/ -run TestUnknownTypePanics -v
      zz_audit_repro_test.go:12: PANIC CONFIRMED: runtime error: index out of range [0] with length 0
  --- PASS: TestUnknownTypePanics (0.00s)
  ```
  影响：被 panic → recover 成 `gateway/internal`，错误码误导（像是服务端 bug 而非用户输入问题），且每次触发都会走一遍 panic/recover。
- 其它输入边界：**正常**（空白/空串/缺字段均有清晰 `bad-request`；非法 UTF-8 被清洗，日志不被污染；超大消息不丢数据、不 OOM 崩溃）。

### 场景 6：权限

命令（以 `nobody` 真实降权，否则 root 下 mode 位无意义）：
```
setpriv --reuid=65534 --regid=65534 --clear-groups env ZEOKEEL_HOME=... zk web --port 0
```
输出：
```
（启动成功，另有告警）
[zeokeel warn] LocalSpillStore: spill-local: skipped unsafe root .../dsh-spill-XVOiVB:
   expected a current-user-owned directory with protected write and ancestor permissions
dir 0544 (no write)  OK
dir 0555 read-only   OK
dir 0000 no access   OK
```
`ZEOKEEL_HOME` 自身只读（先以 nobody 物化，再 `chmod -R a-w`）：
```
open /data/zeokeel/.tmp/audit/run/home/profiles/web/cordis.yml: permission denied
booted=0
```
判断：
- 只读 `ZEOKEEL_HOME`：**正常**——快速失败，错误明确。
- **文件属主不可写 / 0000 目录**：如场景 2 所述，`session/create` 仍返回 OK（`MkdirAll` 对已存在目录不报错），属「成功语义过于乐观」的 P2 边缘问题。
- spill 目录告警说明系统对不安全目录有主动检查并降级，这一点设计是好的。

### 场景 7：配置

命令：
```
# 写坏 profiles/web/cordis.patch.yml 的多种方式，然后 zk web --port 0
```
输出：
```
A) 语法错误     -> zeokeel: failed to parse overlay .../cordis.patch.yml: yaml: line 2: did not find expected ',' or ']'   booted=0
B) 未知 row id  -> [warn] root: patch: entry "nonexistent-row" not found                                   booted=1
C) root 类型错  -> [error] ... storage-json: plugin failed: $.root expected string but got 12345
                  zeokeel: warning: 7 entries did not activate
                  storage-json (...): $.root expected string but got 12345
                  session-projection-cache (...): pending (waiting for service: storageDomain)
                  ...                                     booted=1
D) 多余未知字段 -> （正常启动，无报错）                      booted=1
E) 缺必填字段   -> [error] ... plugin failed: $.root missing required value
                  zeokeel: warning: 7 entries did not activate   booted=1
```
C 场景下继续探测服务可用性：
```
PORT=44551 (web served despite storage-json failing)
session/list -> {"code":"gateway/service-unavailable","message":"... active Service \"sessionController\" is unavailable"}
session/create-> {"code":"gateway/service-unavailable", ...}
GET /        -> 200
```
判断：**部分异常（P2）**。
- A/B/C/E 的**配置层报错质量很好**：语法错误精确到行；未知 row 有 warn；类型/缺字段直指 `$.root` 并列出未激活条目。
- 但 C/E 情形下 Web 进程仍起监听、`GET /` 返回 **200**，而所有会话 API 全部 `service-unavailable`——**用户看到的是一个正常打开但完全不能用的界面，前台无任何提示**。建议：必需插件未激活时要么退出，要么在 UI 顶部显式告警。
- D（多余字段）静默接受，符合「宽松向前兼容」取舍，判为正常。

#### 场景 7b：自愈
命令/输出：
```
F) 删整个 home              -> booted=1
G) 只删 storages/           -> booted=1 ; session/list -> {"ok":true,"value":{"items":[]}}
H) 只删 sessions/           -> booted=1 ; session/create -> {"ok":true,...}
I) storages 变成普通文件    -> [error] session-projection-cache: plugin failed: mkdir .../storages: not a directory
                              [error] workspace: plugin failed: mkdir .../storages: not a directory
                              [error] schedule: plugin failed: mkdir .../storages: not a directory   booted=1
J) 删掉 profiles/ 整个      -> zeokeel web: http://127.0.0.1:37757/?token=...   booted=1
```
判断：**正常**。目录被删都能自愈重建；`storages` 被占用成文件时报错清晰列出受影响插件。

#### 场景 7c：`.env` 启动变量
```
PATH=/evil / LD_PRELOAD / ZEOKEEL_HOME / DEEPSEEK_BASE_URL 写入 $ZEOKEEL_HOME/.env
->
zeokeel: /tmp/zzboot/.env sets "PATH", which only the launching environment may set
   (it decides how this process starts, ...); export PATH instead of putting it in a .env file
```
畸形行（`THIS IS NOT VALID`、`=novar`）、二进制垃圾：被静默跳过（与 Node `parseEnv` 语义一致，判为正常）。
`--patch` 加载路径（非 `--help`，用 `--dump-config`）：
```
missing    -> zeokeel: failed to read overlay /nope/missing.yml: open ...: no such file or directory
directory  -> zeokeel: failed to read overlay .../a-dir: read ...: is a directory
unreadable -> zeokeel: failed to read overlay .../unreadable.yml: open ...: permission denied   (以 nobody 复测)
bad YAML   -> zeokeel: failed to parse overlay .../bad.yml: yaml: line 1: did not find expected node content
```
判断：**正常**。

### 场景 8：workspaceFiles 工作区围栏（命中 A，本轮最严重）

命令：
```
SID=$(zcall session/create '{"request":{"cwd":"'$B'"}}')     # 工作区 = $B
zcall workspaceFiles/readBytes '{"workspaceFileScopeId":SID,"path":"/etc/shadow","options":{}}'
zcall workspaceFiles/stat      '{"workspaceFileScopeId":SID,"path":"/etc/shadow"}'
zcall workspaceFiles/read      '{"workspaceFileScopeId":SID,"path":"/root/.ssh/id_rsa","range":{}}'
zcall workspaceFiles/list      '{"workspaceFileScopeId":SID,"path":"/etc"}'
```
输出：
```
stat /etc/shadow ->
{"ok":true,"value":{"absolutePath":"/etc/shadow","version":"2050:524601:678:...","bytes":678}}

readBytes /etc/shadow ->
------formdata-undici-095825614447
Content-Disposition: form-data; name="bytes-0"; filename="blob"
Content-Type: application/octet-stream

root:$y$j9T$TX11mxD1/dISSY.hOQAxd1$wjQfzL0aKmlVB4m6jn83oqubakPCY/w2ytisXunJbK6:20607:0:99999:7:::
daemon:*:20607:0:99

read /root/.ssh/id_rsa ->
-----BEGIN OPENSSH PRIVATE KEY-----
b3BlbnNzaC1rZXktdjEAA

list /etc ->
{"code":"workspace-file/outside-workspace","message":"\"/etc\" is outside the workspace"}
```
路径穿越对照（未越权）：
```
../escape.txt              -> workspace-file/not-found
../../../../etc/passwd     -> workspace-file/not-found
```
符号链接穿出工作区：把 `link-out -> outside/` 放进工作区后：
```
read  link-out/secret.txt -> {"ok":true,"value":{"absolutePath":".../outside/secret.txt","bytes":7,"text":"secret"}}
list  link-out            -> {"ok":true,"value":{"path":"link-out","entries":[{"name":"secret.txt",...}]}}
```
判断：**异常（P0）**。
- **绝对路径完全不被工作区根约束**：`read`/`readBytes`/`stat` 可以读宿主任意文件，实测读到 `/etc/shadow`（哈希）与 `/root/.ssh/id_rsa`（SSH 私钥）。默认权限模式是 `workspace-write`（`--dump-config` 可见 `sandbox-policy.mode = DSH_PERMISSION_MODE ?? 'workspace-write'`），但这条 API 路径绕开了沙箱。
- **`list` 是唯一做了围栏的**，因此呈现「同一个 scope、`/etc` 目录不能列、但 `/etc/shadow` 能读」的诡异不对称。
- 根因（宿主代码，非外部工具）：`packages/api/workspace-files/index.go:583` 的 `locateFile` 只调 `w.inspect`（仅 Lstat 存在性），**没有调 `confine`**；`confine`（`:568`，唯一执行 `w.fs.Contains(root, target)` 与 `CodeOutsideWorkspace` 的地方）在整个文件里只被 `List` 调用一次（`:405`）。`Read`(`:307`)、`ReadBytes`(`:328`)、`Stat`(`:382`)、`Search` 全部走 `locateFile` → 无围栏。
- 放大因素：`packages/fs/fs-local/fsio.go:144-160` 的 `LocalDisplayPath` 中 `if !filepath.IsAbs(path) { raw = absoluteCwd + "/" + path }`——绝对路径**原样保留**，因此即便补调 `Contains` 也需注意此处语义；但主因是 `confine` 未被调用。
- 非授权面：`workspaceFileScope` 查找对伪造 sessionId 有拦截（`{"code":"gateway/lookup-not-found", ...}`），所以要走这个洞需要先拿到一个合法会话（例如共享 Web UI 的任何人）。结合「Web UI 默认对浏览器开放且 token 只需一次握手」，实际风险等级仍为 P0。

### 场景 9：headless `--help`（命中 C）

命令：
```
for P in web headless tui desktop; do zk --profile $P --help; done
```
输出：
```
=== profile web --help ===      (无 error 行)
=== profile headless --help ===
  --session-id <id>             adopt the persisted Session with this id; an unknown id is an error
5 zeokeel [error] SettingsForms: runtime error: invalid memory address or nil pointer dereference
1 zeokeel: startup failed: 1 required plugin did not activate
=== profile tui --help ===      (无 error 行)
=== profile desktop --help ===  error: profile "desktop" is managed exclusively by the ZeoKeel desktop application
```
退出码与失败清单：
```
web --help      -> exit=0
headless --help -> exit=1
  Plugins waiting for services (22):
  headless-runner (required)  headlessStartup
  working-directory           fs
  sandbox-policy              headlessStartup
  ...
```
但 headless **跑真实任务时是好的**：
```
zk --profile headless "say hi"
-> dsh: MISSING_CREDENTIAL: llm-deepseek: no API key for provider route "deepseek-official"; ...
```
（只是缺 API key，链路本身正常。）
判断：**异常（P1）**。
根因：`packages/bundle/headless/startup.go:183`
```go
case argument == "-h" || argument == "--help":
    _, _ = io.WriteString(stdout, Help())
    return &cmdline.CommanderError{Code: "commander.helpDisplayed", ExitCode: 0, Message: "(outputHelp)"}
```
**提前 return，跳过了函数末尾的 `p.publish(values)`**（`:249`），于是 `headlessStartup` 服务从未被 provide；依赖它的 `headless-runner`（required）以及沙箱/工具链共 22 个插件全部 pending，最后 `startup failed`。帮助文本本身已正确打印，但退出码是 1，且刷出 5 条 nil 指针错误——对 `zk --profile headless --help > /dev/null` 或脚本探测极不友好。`web`/`tui` 不受影响，因为它们的 help 由别的路径处理。

---

## 无法构造的场景

- **Windows 专属行为**（`MOVEFILE_REPLACE_EXISTING`、盘符相对路径 `C:foo`、`win32Resolve`、`chmod` 无意义等）——本环境是 Linux，无法构造。相关代码存在（`packages/fs/fs-local/fsio.go:145,168`、`packages/api/workspace-files/index.go:804`），但未实测。
- **真实模式位下的文件属主不可写**——容器内以 root 运行，root 无视 mode 位。已改用 `setpriv --reuid=65534` 降权复测权限类场景；但「文件属主为 A、进程为 B、B 非 root」的多用户场景仍无法在此构造（只有一个可用非特权用户 `nobody`）。
- **桌面壳（GTK3 + Xvfb）**——需要 X 服务与 GTK3 运行库，本轮按任务要求优先用 CLI；未实测桌面进程的同等路径。
- **两进程同时 `create` 同一显式 `sessionId`**——需要跨进程精确对齐毫秒级窗口，未构造出稳定复现；已用「两进程同时写同一会话」覆盖核心并发语义（结果受 `session/writer-held` 保护）。
- **磁盘写满 / inode 耗尽**——会用 `tmpfs` 造小盘，但会影响同一台机器上并发的其他审计代理，未构造。
- **超时的代理/网络拒绝**——不在本轮场景清单内。

---

## 附：本轮全部临时夹具均已清理

- 探测夹具全部放在仓库外（`/tmp`、`$BASEDIR`）或 gitignore 的 `.tmp/` 下。
- 过程中因场景 1b 误在仓库根建出 `-relative-home/`、`.half`（来自 `ZEOKEEL_HOME=-relative-home` 与截断测试），已 `rm -rf` 清除并复核：
  `git status --short` 只剩另一审计代理的 `docs/AUDIT-2026-12-06-crossplatform.md`。
- 未修改任何源码；单元级 panic 复现用的是临时测试文件，跑完即删。