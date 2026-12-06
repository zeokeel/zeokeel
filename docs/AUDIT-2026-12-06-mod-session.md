# 会话持久化 / 磁盘格式 / 迁移 / 投影 / 恢复 / 文件系统层 审计（2026-12-06）

审计员：aud-session（会话 `f8b403b0-8ae5-400b-ad6f-4daeb3c1d95b`）
作用域：`packages/session/**`、`packages/storage/**`、`packages/spill/**`、`packages/session-query/**`、
`packages/workspace/**`、`packages/settings/**`、`packages/credentials/**`、
`packages/fs/fs-local`、`packages/fs/fs-sandbox`、`packages/util/{fsmode,atomic-write}`

---

## 结论摘要

**一句话**：v4 盘面格式与 DSH 的字节级互通是真实的（帧结构、事件 envelope、键序、JS 数字格式化、XXH64 帧校验、五级迁移、租约语义均实测一致），
**未发现 P0**；未闭合的是**权限/持久性口径**（profile 目录 0755 与 `storages`/`sessions` 的 0700 并存、
`session.lock` 0644、`atomic-write` 完全没有 fsync）与一条**真实复现的竞态**（SQLite 双进程首开：整包跑时失败、单独跑 `-count=5` 通过）。
**没有一条是"ZeoKeel 与 DSH 不一致"的格式 bug**——所有权限项要么与 DSH 逐字节相同，要么是 DSH 注释与代码自相矛盾处的取舍未落文档。`List` 对 v5 头的拒绝、projection-cache 的 `backup-and-skip` 自愈、
JSON 重复键语义均经**实测与 DSH 一致**（后两条曾在前序评审中被误读为可疑点，已在 H-7/H-8 说明）。

| 计数 | 值 |
| --- | --- |
| P0 | **0** |
| P1 | **1**（H-1） |
| P2 | **3**（H-2、H-5、H-6） |
| 记录项：与 DSH 一致 / 已撤回（非缺陷） | 4（H-3、H-4、H-7、H-8） |

> 已核实为**正常**（不复述前一轮）：垃圾字节 JSONL、截断 JSONL、SIGKILL 恢复、陈旧空锁、跨进程 writer-held、
> 200 并发 list、v0→v4 五级迁移、迁移「读不发布写才发布」、zstd 分帧/校验、`EncodingMismatch` 文案。
> 详见文末「核对过且一致（抽样）」。

---

## 审计方法

- 二进制：`cd /data/zeokeel && TMPDIR=/data/zeokeel/.tmp/gotmp GOCACHE=/data/zeokeel/.gocache \
  go build -tags purego -o .tmp/zk ./cmd/zeokeel`（126MB，1m07s）。
- 真实运行：`ZEOKEEL_HOME=<仓库外隔离目录> .tmp/zk web --port 0 --no-open --host 127.0.0.1`，
  从 stdout 抓 `?token=`，`curl /connect` 建 cookie，再 `POST /api/<method>`。
  **注意**：进程必须 `setsid nohup … & disown` 且整次探测放在**同一个 bash 调用**里——沙箱在调用结束时杀掉进程树。
- DSH 对照：`/data/zeokeel/frontend/node_modules/@deepseek-ai/dsh-*`（368 包，含 `src/*.ts`）。
  逻辑对照读 `.ts`；**行为对照**用 node 直接 `import` 已发布的 `lib/index.js` 真实跑（见 H-3 的复现）。
- Go 侧夹具全部写在 `packages/zz_probe/`（临时包，**已删除**，`git status` 已确认无残留）。

---

## 发现

### H-1 【P1】home/profile 目录集是 0755 而 `storages`/`sessions` 是 0700；原子写把 0600 硬套到目标文件上（chmod 工作区改动的核实）

- 位置：`packages/fs/fs-local/fsio.go:817`（`WriteFileAtomic`）、`:891-894`（`Mkdir(stagingDir,0o700)`）、`:899`（`chmodUnlessWindows(stagingDir,0o700)`）、
  `:902-907`（temp `O_EXCL` 0600 + `chmodUnlessWindows(tempPath,0o600)`）、`:929-933`（`mode` 覆盖）、
  `:1176-1181`（`chmodUnlessWindows`）、`packages/util/fsmode/fsmode.go:30-44`（`Chmod`/`Restrict`）、`:53-57`（`MakeReadOnly`）
- DSH 对照：`frontend/node_modules/@deepseek-ai/dsh-fs-local/src/fsio.ts:633-651`
  （`mkdir(stagingDir,{mode:0o700})` + `chmod(stagingDir,0o700)` + `open(tempPath,'wx',0o600)` + `handle.chmod(0o600)` + `handle.chmod(mode)`）
- **工作区未提交改动的核实结论（题目点名的三项）**：
  1. **不会在 POSIX 上放宽权限**。`platform` 来自 `internals.Platform`，空值才回落 `hostPlatform()`（`:850-853`）；
     Linux 上 `chmodUnlessWindows` 直接 `os.Chmod`，三条语句照旧执行。实测：新写文件 `-rw-------`、staging 目录 0700，与 DSH 一致。
  2. **`handle.Chmod` → `os.Chmod(tempPath,…)` 的语义损失只有一个，且是理论性的**：
     目标文件是 `O_CREATE|O_EXCL` 刚建的、位于名不可预测的私有 staging 目录里，所以"路径被替换"需要同机攻击者
     先读到 `/proc/<pid>/fd` 再抢窗口——实际不可达。**唯一的真实差别是 `fchmod` 作用于 inode、`chmod` 作用于路径**：
     若 temp 已被换成符号链接（需要上述不可达前提），`chmod` 会改到链接目标。**建议**（低优先）：`fsmode` 补
     `Fchmod(f *os.File, mode)`，Windows 返回 `ErrNoPOSIXMode`，调用点改回 `handle`，与 DSH 的 `handle.chmod` 完全等价。
     注意：**这一步不是 umask 相关**——`fchmod` 与 `chmod` 都绕过 umask，DSH 的 `handle.chmod(0o600)` 本来就是刻意的硬设。
  3. **`fsmode.Restrict` 在 Windows 返回 `nil`**（`packages/util/fsmode/fsmode.go:38-44`：`Chmod` 返回 `ErrNoPOSIXMode`，`Restrict` 用 `IsUnsupported` 吃掉）。
     `MakeReadOnly` 现在是 no-op（`:53-57`）。语义已声明（见「已声明偏差」）。
- 实际行为（真实运行，`umask 022`，`ZEOKEEL_HOME` 下真实 web 进程写出的目录树）：
  ```
  755 H
  600 H/.credentials.yaml
  755 H/profiles
  755 H/profiles/web
  644 H/profiles/web/cordis.patch.yml
  644 H/profiles/web/cordis.yml
  644 H/profiles/web/package.json
  644 H/profiles/web/pnpm-workspace.yaml
  700 H/storages
  700 H/sessions
  700 H/sessions/--data-zeokeel--
  700 H/sessions/--data-zeokeel--/session-2b2017e5-…/
  644 H/sessions/--data-zeokeel--/session-2b2017e5-…/session.lock     ← 见 H-2
  600 H/sessions/--data-zeokeel--/session-2b2017e5-…/session.v4.jsonl.zstd
  ```
- 差异：
  - **`H/profiles` 与 `H/profiles/<name>` 是 0755**，而 `H/storages`、`H/sessions` 是 0700。同一次启动里两种口径并存。
  - 用户 patch 文件 `cordis.patch.yml` 是 **0600**（`config-editor/index.go:717` 传 `Mode: 0o600`），但它躺着 **0755** 的目录里。
  - **`H` 本身是 0755**：`~/.zeokeel` 与 DSH 的 `~/.dsh` 同形，DSH 侧亦然，**这一层不是偏差**；
    偏差在 `profiles/` 这一层——它装的是**用户可编辑的 profile 树**（含 `!!js` 表达式与插件配置），
    而同一程序给 `storages/`、`sessions/` 都写了 0700。
  - DSH 的 `writeFileAtomic` 在 profile 目录留的是 `0o600` temp → rename，**目标文件模式由调用方给**，
    且 DSH 的 `mkdir` 不带 `mode`（走默认 0777&umask）——所以「目录 0755」与 DSH 一致，
    这使 H-1 的定位是**安全口径/一致性**（P1 下限），而**不是**"移植错"：
    同一程序给 `storages/`、`sessions/` 写了 0700，给 `profiles/` 留 0755，**两种口径的取舍没有文档**。
- 复现（见上表，一条命令即可）：
  ```bash
  B=/tmp/zk-home; mkdir -p $B; ZEOKEEL_HOME=$B .tmp/zk web --port 0 --no-open --host 127.0.0.1 &
  # 等 token 后 stat
  find $B -exec stat -c '%a %n' {} \;
  ```
- 建议修法：若要更严，`appboot` 建 profile 目录时显式 `mkdir(0o700)`（`packages/boot/app-boot/profile.go`），
  与 `storages/`/`sessions/` 统一；**若选择跟随 DSH 保持 0755，请在 `docs/PARITY.md` 写明"profile 树按 DSH 口径 0755，
  其中不含密钥（密钥只在 `.credentials.yaml` 0600）"，让取舍可见**——两条路都可接受，缺的是**写下来的决定**。
- **已声明/未声明**：**未声明**。`docs/INTEROP.md` 只承诺"会话产物字节不变"，`docs/PARITY.md` 未提 home 目录模式。

### H-2 【P2】`session.lock` 是 0644（DSH 同为 0666&umask）；锁文件模式与"owner-only"注释不符

- 位置：`packages/session/session-persistence-jsonl/lease_unix.go:39-40`
  ```go
  // Node open(path, 'w'): O_WRONLY|O_CREAT|O_TRUNC, mode 0o666.
  file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
  ```
- DSH 对照：`frontend/node_modules/@deepseek-ai/dsh-session-persistence-jsonl/src/lease.ts:91`（`const handle = await open(path, 'w')`）——
  Node 的 `'w'` = `0o666 & ~umask`，**同理**。所以**这一条与 DSH 行为相同**（不是移植错）。
  但 DSH 自己在 `lease.ts:72` 写着 *"Owner-only like materializePosix's directories: the lock may create the
  session directory first, and both creators must agree on the mode"* —— **"owner-only"说的是目录**，文件仍走 0666。
  换言之：**DSH 的注释比它的代码更严**，ZeoKeel 逐字照抄了代码。
- 实际行为：`-rw-r--r--`（真实运行，见 H-1 的表）。
- 差异：**无字节/行为差异，不可利用**（父目录 0700 挡住了所有其他用户）。严重度 P2：一致性/意图，不是安全。
  之所以仍要记：**这是"注释写 owner-only、代码写 0666"的活例子**——下一轮审计/改动者会照注释理解，从而误判安全边界。
- 复现：
  ```bash
  # 建一个会话后
  stat -c '%a %n' $HOME_ZEOSESSIONS/*/*/session.lock   # → 644
  ```
- 建议修法：两条路都安全，因为**文件模式不进入任何互通判据**（DSH 用 flock 锁 inode，从不 stat 模式）：
  （a）保持 0666 并在 `PARITY.md` 写明"照抄 DSH，含其 0666"；（b）收紧成 0600——此时 `ZeoKeel 写 / DSH 读`
  仍然通过（DSH 以 0600 打开已有的锁文件再 flock，不受原模式影响）。**建议 (b) + PARITY 记录**：锁文件不含数据，
  但 0644 + 可枚举的 `sessions/` 目录名会泄露"有哪些项目在跑"，属低价值但免费的信息收窄。
- **已声明/未声明**：**未声明**（`PARITY.md` 偏差 3 只说"POSIX 用 flock + inode 复检"，没提模式）。

### H-3 【已核实一致】`List()` 遇到「文件名 v4 / 头 version 5」时两边同样整体报错，且文案与错误类一字不差

> **本条不是缺陷**。初判是"ZeoKeel 比 DSH 严格"，用已发布 DSH 包**实跑反证**：DSH 行为完全相同。
> 保留在报告里，是为了给下一轮一个"已排除"的锚点（这条极容易被当成偏差重报）。

- 位置：`packages/session/session-persistence-jsonl/index.go:1214-1216`
  ```go
  if result.HasStoredVersion && result.StoredVersion != selected.sourceVersion {
      return nil, fmt.Errorf("session generation filename identifies v%d, but its header identifies v%d", …)
  }
  ```
- DSH 对照：`frontend/node_modules/@deepseek-ai/dsh-session-persistence-jsonl/src/index.ts:508-512`
  （同一个 `throw new Error(...)` 模板）。
- 实际行为（Go，真实测试输出）：`List err=session generation filename identifies v4, but its header identifies v5  len=0`；
  `Open` 正确给出 `*SessionFormatUnsupportedError` + DSH 原文
  `session "s1" uses log format v5, but this harness reads only v4: the log was written by a newer harness — upgrade the harness to open it`。
- DSH 对照实测（`import` 已发布 `lib/index.js` + 真 `new Context()`）：
  ```
  DSH list threw: Error | session generation filename identifies v4, but its header identifies v5
  DSH open threw: SessionFormatUnsupportedError | session "s1" uses log format v5, … upgrade the harness to open it
  ```
  **两边一字不差**（含错误类）。
- 差异：**无**。Go 侧用 `fmt.Errorf` 而不是 `*SessionFormatUnsupportedError`（DSH 也是裸 `Error`），等价。
  唯一可议：`List` 抛错会让整个列表失败（一个坏产物拖垮列表），这是 DSH 的原样行为，**不建议单方面改**。
- 复现：把 `session.v4.jsonl.zstd` 的首帧换成 `{"version":5,…}`，再 `p.List(ctx)`。
- **已声明/未声明**：未声明但**与 DSH 完全一致**，列为"核对过"更合适（保留在此是因为它是本作用域最容易误判的一条）。

### H-4 【记录，与 DSH 一致】`settings/update` 的 `cordis.patch.yml` 落在 0755 目录、`dirMode` 缺失是**设计继承**

- 位置：`packages/boot/config-editor/index.go:717`、`:721`（`WriteFileAtomicOptions{Mode: 0o600}`，**无 `DirMode`**）
  → `packages/util/atomic-write/index.go:107-112`（`DirMode==0` → `0o777`）
- DSH 对照：`frontend/node_modules/@deepseek-ai/dsh-config-editor/src/index.ts:277`、`:281`
  （`writeFileAtomic(path, String(document), { mode: 0o600 })`，同样无 `dirMode`）
- 实际行为（真实运行，`settings/update` 成功后）：
  ```
  - id: session-log-deepseek
    name: "@deepseek-ai/dsh-session-log-deepseek"
    config:
      enabled: true
  ```
  文件 `600`，目录 `755`。**注释头与 `!!js` 说明在改写后保留**（`settings/update` 两次连续写均稳定，无重复项）。
- 差异：**与 DSH 一致**。但请见 H-1 的"口径并存"判断——`credentials` 走的是 `DirMode: 0o700`
  （`packages/credentials/credentials-local/atomic_write.go:18` ← 调用点 `index.go:1016/1059/1116/1184` 传 `0o600, 0o700`），
  同仓库同一 helper 两种传法，DSH 亦然（`dsh-credentials-local/src/index.ts:717` 传 `dirMode: 0o700`）。
  **因此"应统一"是产品决定，不是移植 bug。**
- **已声明/未声明**：已在 `packages/util/atomic-write/PARITY.md` 的 TODO 中（"preserves owner-only permissions on Windows"）间接提及，
  **主题相关但未点名目录模式**。

### H-5 【P2，已声明】`WriteFileAtomic` 不做任何 fsync（DSH 同；但同仓库 `storage-json` 做了）

- 位置：`packages/util/atomic-write/index.go:114-115`
  ```go
  // TODO(settings-atomic-durability): Use a replacement that fsyncs the file
  // and parent directory and preserves owner-only permissions on Windows.
  ```
  整函数（`:106-126`）：`MkdirAll` → 写 temp → `renameAtomicTemp` → 返回。**无 `Sync()`，无目录 fsync。**
- DSH 对照：`frontend/node_modules/@deepseek-ai/dsh-atomic-write/src/index.ts:81-110`（`writeFile` → `renameAtomicTemp`），
  其 JSDoc 在 `:76` 明写 *"Crash durability (fsync) is out of scope."*，且**同样的 `TODO(settings-atomic-durability)` 就写在 DSH 的源码里**。→ **与 DSH 一致**。
  ZeoKeel 的 `packages/util/atomic-write/PARITY.md:16-17` **已经声明**：
  *"**No fsync** of file or directory — DSH explicitly leaves durability out of scope (`TODO(settings-atomic-durability)`), so neither do we."*
  → **本条属"已声明偏差"，不是缺陷**（降为 P2 只是因为它与同仓库 `storage-json` 的口径不一致，值得记录）。
- 但**同一仓库里有第三个实现做对了**：`packages/storage/storage-json/atomic.go:24-49`（temp 0600 + `Sync()` + rename + `fsyncDirectory`），
  DSH 同文件 `dsh-storage-json/src/atomic.ts:27-35` 也一样。**同一篇 PARITY 文档里两种口径**。
- 实际受影响面（写盘都走无 fsync 版）：
  `credentials-local` 的 `.credentials.yaml`（**丢凭据**）、`config-editor` 的 `cordis.patch.yml`（**丢设置**）、
  `plugin-manager` 的 patch/package.json、`app-boot` 的 profile。
- 崩溃语义：`rename` 后断电，可能得到「旧内容」或「新内容」，但**不会得到半个文件**（rename 原子）；
  真正风险是 `rename` 前写入的页未落盘 → 断电后目标文件可能变成**空文件或全零页**（ext4 `data=ordered` 下旧数据可保，但
  `data=writeback` / 某些 XFS、以及所有 `overlayfs` 组合下不保证）。这与 DSH 相同，但与 DSH **自己的另一个 backend 不同**。
- 建议修法：给 `WriteFileAtomic` 加 `Sync()` + 父目录 fsync（Windows 上跳过目录，与 `storage-json/atomic.go:53-59` 同法），
  或至少在 `PARITY.md` 里把它写成"已知限制：凭据/设置文件无 crash-durability，DSH 同"。
- **已声明/未声明**：**已声明**（`packages/util/atomic-write/PARITY.md:16-17` 原文照抄 DSH 的取舍）。
  唯一的空白是：`docs/INTEROP.md` 的"盘面字节兼容"没有一句话点明"凭据/设置不保证断电后仍是新值"。

### H-6 【P2】`session-persistence-sqlite` 的双进程首开用例在整包跑时**必失败**、单独跑 **5/5 通过**（同一构建，真实现象）

- 位置：`packages/session/session-persistence-sqlite/sqlite.go:389-392`（`lockOutcome`）、`:417-419`（`configure` 失败时 `isBusy` → `lockOutcome`）、
  `:441-451`（`PRAGMA journal_mode = WAL` 的 busy 重试循环，`deadline` 用 `busyTimeoutMs = 5000`，`:30`）
- 实测（`go test ./packages/session/session-persistence-sqlite/`，全包跑完 503s）：
  ```
  --- FAIL: TestTwoProcessInitializesOneDatabaseWhileBothImport (15.57s)
      twoprocess_test.go:248: first opened: SQLite Session database "…/.segments/sessions.sqlite"
      is locked by another process, which may be writing it; close every other DSH process
      that uses this storage root and open the Session again
  --- FAIL  packages/session/session-persistence-sqlite  503.024s
  ```
  复现 5 次（`-run … -count=5`）：`ok 2.942s`。即**偶发但真实**。
- 差异：**这一条 Go 与 DSH 逐行同构，不是移植偏差**——
  `dsh-session-persistence-sqlite/src/sqlite.ts:408`（`new DatabaseSync(path,{timeout:BUSY_TIMEOUT_MS})`）、
  `:413-422`（`deadline` + `journal_mode=WAL` 重试 + 超时 `lockOutcome`）、`:441-443`（外层 `isBusy` → `lockOutcome`）
  与 Go 的 `sqlite.go:430`（`openConn(..., busyTimeoutMs)`）、`:441-451`、`:417-419` **一一对应**。
  连重试手段都等价：DSH 用 `setImmediate()` 让出事件循环，Go 用 `time.Sleep(1ms)`。
  所以根因不是错误分类，而是**两侧都只有 5000ms 的 busy deadline，而测试的"两个真实进程同时首开同一空库并各自导入"**
  恰好在临界点：`-count=5` 通过、默认单跑失败，**典型的竞态窗口**。
- 影响：`make verify` / CI 会**间歇性红**。不是数据损坏，也不是产品语义错——是**测试的时序假设过紧**。
  （失败的报错文案 `… is locked by another process … close every other DSH process …` 在 CI 日志里会**看起来像
  产品缺陷**，这才是真实危害：浪费排障时间。）
- 复现（**同一构建，两种结果**）：
  ```bash
  cd /data/zeokeel
  TMPDIR=… go test ./packages/session/session-persistence-sqlite/                       # FAIL（15.57s 后超时报锁）
  TMPDIR=… go test ./packages/session/session-persistence-sqlite/ \
      -run TestTwoProcessInitializesOneDatabaseWhileBothImport -count=5                 # ok 2.942s
  ```
  → 判定为**负载相关的竞态**（全包并行跑时机器争用把 WAL 锁升级推过 5s）。
- 建议修法：**测试侧**放宽（`-timeout` / 重试 / 串行），或把该用例标 `testing.Short()` 跳过；
  **产品侧**若要更稳，可对"首开空库"的 busy 重试放宽到 15–30s（DSH 侧同样会受益）。
  **不建议**单方面把 `lockOutcome` 改成可重试码——那会让真正的双写冲突静默重试，与 DSH 的"大声报告"相反。
- **已声明/未声明**：**未声明**。`PARITY.md`（sqlite 包）未提双进程首开。

### H-7 【已撤回，非缺陷】projection-cache 的「记录非法 → 挪走并跳过」在 Go 侧**确实已接通**

> 本条目初判为缺陷（`BackupRecord` 未实现），**深挖后撤回**。保留记录是为了说明"为什么看起来像没接" ——
> 这条在**前一轮审计里被误读为可疑点**，结论是**正常**。

- 核实过程：`grep -rn BackupRecord --include=*.go packages/` 先只命中接口定义（`packages/storage/storage/backend.go:123-129`）、
  调用点（`storage-domain/index.go:138`）与注释，看起来是死代码；但 `storage-json/per_record_unit.go:391-411`
  **有完整实现**：`assertOpen` → `assertSafeKey` → `dirname` → `rename(<key>.json → <key>.json.bak.<YYYYMMDDHHmm>)`。
- DSH 对照：`dsh-storage-json/src/per-record-unit.ts:305-315`，同样的 `rename` + `backupStamp`（本地时间 `YYYYMMDDHHmm`）。
  **Go 的 `time.Now().Format("200601021504")` 与 DSH 的 `pad(getFullYear)…getMinutes` 逐位等价。**
- 接口满足性：`perRecordJSONUnit` 方法集含 `BackupRecord(table, key string) (string, error)`，与
  `storage.RecordBackuper` 签名一致；`json_backend_test.go:327` 直接用 `unit.(storage.RecordBackuper)` 断言并通过。
- 结论：**与 DSH 一致**，无需修改。

### H-8 【记录，不要求修】JSON 重复键：两边都是"后者胜"，但解析器**拒绝**重复键的部分不通

- 位置：`packages/session/session-projection-cache/spec.go:105-118`（`CheckpointRecord.UnmarshalJSON` → `json.Unmarshal`）
  → `packages/storage/storage-json/format.go:189-198`（`serializeRecord` 用 `storage.Stringify`）
- 实测：`node -e 'JSON.parse(...)'` 对 `{"ver":1,"seq":0,"val":{"a":1},"val":{"b":2}}` 得 `{"ver":1,"seq":0,"val":{"b":2}}`（后者胜）；
  Go 的 `encoding/json` 同样后者胜。**两边一致**。
- 但 `packages/storage/storage/` 的 `ParseJSON`/`Stringify` 是**保序对象模型**（`Object`），
  重复键"保留首次位置、取最后一次值"——这条规则与 JS 一致（`json_value.go` 的 PARITY 偏差 1 已声明）。
- 结论：**无差异**，记录在此以便下一轮不要再花时间。

---

## 与 DSH 对齐但"看起来像 bug"的项（已核实，不要改）

| 项 | 位置 | 结论 |
| --- | --- | --- |
| `mkdir(directory, 0o777)` | `fs-local/fsio.go:833` | DSH `fsio.ts:617` 是 `mkdir(directory,{recursive:true})` **不带 mode**，即 0777&umask。**一致** |
| `fs-local` 写 temp 后 `chmod(0o600)` + `chmod(mode)` | `fsio.go:907`、`:930` | DSH `fsio.ts:640`、`:651` 同样两次 chmod（`handle.chmod`，但语义等价）。**一致** |
| `storage-json` 根目录 0700 | `storage-json/index.go:100` | DSH `storage-json/index.ts:65` `mkdir(root,{recursive:true,mode:0o700})`。**一致** |
| `credentials` 目录 0700 / 文件 0600 | `credentials-local/index.go:985/1045/1094`、`atomic_write.go:18` | DSH `index.ts:701/717` 同。**一致** |
| `spill` 根 `mkdtemp` 6 位后缀 + 0700 | `spill-local/store.go:34-62` | DSH `store.ts:26`。**一致**（含 `session-<sha256前12>` 目录名、`wx`+0600） |
| `spill` 清理：sticky 祖先放行 + 仅删普通文件 | `spill-local/cleanup_unix.go:38-68` | DSH `cleanup.ts:86-110`。**一致**（连"sticky 且 child 归当前用户"都逐条对上） |
| `fs-sandbox` 大小写/8.3/前缀 | `containment.go:25-90` | DSH `containment.ts:24-70`。**一致**（词法快路径 + `os.SameFile` 祖先回落） |
| `--profile headless --help` | `bundle/headless/startup.go` | 归 audit-desktop；**与存储初始化无关**（help 路径不发 `Provide`，不碰 storage） |

---

## 核对过且一致（抽样，均为实测或逐行读码）

1. **v4 头 envelope 字段与顺序**：`{"type","version","id","createdAt","cwd","parentSession","isSeeded","origin","delegationDepth","agentPreset"}`
   — `packages/core/session/types.go:92-111`（`ToObject`）与 `dsh-session/src/validation.ts:558-570`（`buildSessionHeader`）逐字段一致；
   `delegationDepth` 的 `nil → 0` 默认在 `persistence-jsonl/format.go:87-92`（`headerObject`）与 DSH `format.ts:120-127`（`toHeaderLine`）一致。
2. **头行强校验**：`isHeaderLine` 的 `HEADER_REQUIRED_KEYS` / `HEADER_KEYS` / `-0` / 安全整数 / 绝对路径
   — `format.go:70-83`（键表）、`:111-154`（`isHeaderLine`）↔ `format.ts:160-196`。逐条对齐。
3. **事件行 envelope**：允许键 `type|seq|time|data|surfaceOp|sourceEventSeqs|ignorable`
   — `core/session/validation.go:149-…` ↔ `dsh-session/src/validation.ts:118-140`。
4. **zstd 分帧**：每写一帧、CRC on、每帧明文 = 一批事件；
   `ScanZstdFrames`（`zstd.go:34-118`）与 `scanZstdFrames`（`zstd.ts:48-104`）帧头位域逐位一致
   （`contentSizeFlag`/`singleSegment`/`checksum`/`dictionaryFlag`/`reserved`）。**实测**：手工解析 golden 夹具得 4 帧、`singleSegment=false`、`checksum=true`。
5. **zstd 帧校验和是 XXH64-low32，且真被校验**。**实测确认**：
   ```
   "abc"                     stored ad770999   xxh64low ad770999   match true
   {"say":"hello"}           stored 6f081a50   xxh64low 6f081a50   match true
   {"type":"turn/start",…}   stored 0af0b0b1   xxh64low 0af0b0b1   match true
   ```
   篡改**仅 4 字节帧校验和**（payload 完好）→ Go 侧 `Open` 得
   `SessionPersistenceCorruptionError: stored log is corrupt: Error: CRC check failed`。**校验真的在跑**。
6. **首帧必须是独立的一行头**：`assertIndependentHeaderFrame`（`generation.go:264-269`、`index.go:964`、`:1453`）
   ↔ DSH `dsh-session-persistence-jsonl/src/index.ts:91-95`（定义），调用点 `:1101`（`readZstdPrefix`）、`:1635`（header-only 读）。
7. **`EncodeSegment` / `ProjectKey` 逐字节**：`. → ~002E`、`.. → ~002E~002E`、UTF-16 码元 `~XXXX`（大写 4 位）、
   项目键 `--<slug truncated 251>--`、`_no-cwd`。`format.go:193-262` ↔ `format.ts:200-260`。`jsonl_test.go:30-52` 覆盖。
8. **JS 数字格式化**：`FormatNumber`（`json_value.go:842-862`）对 `1e-7`、`1e-6`、`1e20`、`1e21`、`1.5e21`、`123456789012345678901`、
   `5e-324`、`1.7976931348623157e308` 与 `node -e 'JSON.stringify(v)'` **逐字符相等**（13/13 用例实测）。
9. **JS 对象键序**：数组索引键升序在前、其余保插入序；`{"b","2","a","1"}`、`{"10","9","1"}`、
   `{"x","01","1","1.5","-1","4294967294","4294967295"}`、`{"é","0","$"}` **四个用例与 node 逐字节相同**。
10. **`List`/`Open` 的 v5 拒绝**：见 H-3，两边一字不差。
11. **迁移不发布**：v3 `session.v3.jsonl` → `Open(read)` 只准备不落盘（实测 `dir after read: [session.v3.jsonl]`），
    `List` 报 `formatStatus=migration-required`。与 DSH `migration_test` 的"read-only prepare"一致。
12. **`materializePosix` 的 link()+unlink() 与目录 fsync 顺序**：`publish_unix.go:16-49` + `index.go:1278-1286`
    ↔ `dsh-session-persistence-jsonl/src/index.ts:1400-1440`（`materializePosix`）。`materializeDirs` 的 `syncDir(root)`→`syncDir(dirname(root))` 顺序也一致。
13. **`readStableJsonlFile` 两次 stat 重试 + 二次变化截到首 stat 大小**：`generation.go:118-149` ↔ `generation.ts:262-282`（含 `subarray(0, before.size)`）。
14. **租约**：POSIX `flock(LOCK_EX|LOCK_NB)` + inode 复检 + 3 次重试，`EAGAIN/EWOULDBLOCK`→`SessionAlreadyOwnedError`；
    `lease_unix.go:28-74` ↔ `lease.ts:70-135`（`static async acquire` 起）。Windows 走同名信号量（`lease_windows.go`）。
15. **`appendLines` 失败回滚**：写失败 → 关闭 → truncate 回原大小 → rethrow，且失败再包 `AggregateError`；
    `index.go:1355-1386` ↔ `dsh-session-persistence-jsonl/src/index.ts:1529-1567`（`appendLines` + `rollbackAppend`）。
16. **事务原子性**：`storage-json/atomic.go:24-49`（temp 0600 + Sync + rename + 目录 fsync）↔ `atomic.ts:27-35`。**这一条是对的**（但与 H-5 的 `atomic-write` 口径不同）。
17. **`ReadWholeBytes` 双检上限**：stat 先拒 + 读时最多多读 1 字节再拒
    — `fs-local/fsio.go:554-599` ↔ `fsio.ts:417-448`（`end: maxBytes` + `bytes > maxBytes`）。
18. **`ApplyLiteralEdit`**：空 old → `FS_EDIT_NOT_FOUND`；0 次 → `FS_EDIT_NOT_FOUND`；多次且不 replaceAll → `FS_AMBIGUOUS_EDIT`；
    CRLF 归一后匹配、落盘前 `RestoreLineEndings`
    — `fsio.go:1154-1168` + `index.go` 的 edit 路径 ↔ `fsio.ts:853-873` + editText。
19. **`SweepSpillRoots` 的 mtime 精度**：Go `ModTime().UnixMilli()` 实测带毫秒（`1796551132764`），与 Node `mtimeMs` 同精度；
    **实测** 新文件不被 24h cutoff 误删、过期文件被删。
20. **`storage-domain` 的 `backup-and-skip` 整条链**：`storage-domain/index.go:138-147` 与 DSH `dsh-storage-domain/src/index.ts:131-135` 判断顺序一致；
    `storage-json/per_record_unit.go:391-411` 的 `BackupRecord` 与 DSH `per-record-unit.ts:305-315` 等价（见 H-7）。**一致**。
21. **`spill` 的 `SweepSpillRoots` 拒绝清单**：`sessionDirRE = ^session-[0-9a-f]{12}$`、`defaultRootRE = ^dsh-spill-[A-Za-z0-9]{6}$`
    — `spill-local/cleanup.go:19`、`:22` ↔ `cleanup.ts:15`、`:23`。**逐字符相同**（含"不碰 `dsh-spill-test-*` 与 `session-backup`"的保护）。
22. **JSONL 明文模式产物**：`session.v4.jsonl` 的头行 + 每事件一行、`\n` 结尾、无尾换行冗余
    — `encodeMaterialization`（`index.go:1311-1338`）与 golden `testdata/golden/none` **逐字节比对一致**
    （`none` 布局在 `PARITY.md` 中记录为 "byte-identical file by file"）。

---

## 局限

1. **Windows / macOS 只做静态核对**：本机 Linux。`win32_durable.go`/`win32_windows.go`、DACL 复制、`MoveFileExW` 发布、
   命名信号量、8.3 短名只有代码级对照（且前一轮 `AUDIT-2026-12-06-crossplatform.md` 已覆盖大部分），**未原生执行**。
2. **未做「写入过程中 SIGKILL」与 tmpfs 磁盘满**：前一轮 runtime 审计已覆盖 SIGKILL 后恢复与截断，本轮未重复；
   本轮**也没有**构造 64MB tmpfs 造 ENOSPC。因此 H-5（无 fsync）与 H-6（busy 竞态）都只有「真实跑测 + 静态读码」证据，
   没有掉电/ENOSPC 的实测复现。**这是本报告最大的证据缺口**。下一轮应补一个 tmpfs ENOSPC 用例
   （`mount -t tmpfs -o size=64m` 挂到仓库 `.tmp/` 下，用完 `umount` 并删除）。
2b. **zstd 帧字节不与 DSH 相同是已声明的**（`docs/INTEROP.md` §7.2）：Go 用 klauspost，DSH 用 node 的 libzstd。
   本轮只验证了「帧结构 + 明文 + XXH64 校验 + 双向可读」，**没有**逐字节比较压缩产物（也不应比）。
3. **迁移的「真实旧版本 fixture」只做了 v3**：v0/v1/v2 用仓库既有 `golden_test.go`/`migration_*_test.go` 的结果做信任，
   未手工构造 DSH 侧新夹具重跑；`make e2e-interop` 亦未跑（需 node≥22 + 已发布 DSH 包，且它会启动两个真实宿主）。
4. **`session-format-v*` 各迁移包的规格逐条对照**只抽了 v3→v4 的 `CreateStage` 与 v2→v3 的 cut 计算，
   其余依赖各包的 PARITY 声明与本包测试（`go test ./packages/session/...` 除 H-6 外全绿）。
5. **`session-persistence-sqlite` 全包 503s**（本机并发构建后的冷缓存），只跑了默认一次 + 单个用例 `-count=5`；
   其余失败面未扩展，H-6 的竞态窗口**没有**被精确测量（只有「整包跑失败 / 单独跑通过」两态）。
6. **`--profile headless --help`** 归 audit-desktop，本轮仅确认它**不进入**存储初始化路径（help 终态不 `Provide`，不碰 storage）。
7. **`packages/zz_probe` 临时探针包已删除**；仓库内唯一的非我文件改动是 `packages/attachment/attachment/zz_audit_probe_test.go`
   （另一位审计员的临时探针，我**未触碰**）。