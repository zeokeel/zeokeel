# 并发热点包 `-race` 抽检（2026-12-03）

范围：19 个最可能出竞态的包（`packages/agent` 不存在，以 `packages/core/agent` 顶替）。
口径：`CGO_ENABLED=1`、`go test -tags purego -race -count=2 -p 1`；修过的包再跑 `-count=10`。
环境：`HOME=/data/zeokeel/.local/home`、`GOCACHE=/data/zeokeel/.gocache`、`TMPDIR=GOTMPDIR=/root/.cache/zeokeel-tmp`，Go 1.27.4，gcc 14.2，4 核（同期有十余个 agent 在同一工作区改动，`load avg` 常年 11~14）。

## 结论速览

- 19 包 `-race -count=2` 全绿；12 个高并发包另加跑 `-race -count=10 -shuffle=on`。
- **已提交代码上零 DATA RACE**：全程只出现过 1 次 `WARNING: DATA RACE`，来自他人尚未提交的新用例文件（`persist-rest2` 正在写），该文件随即被作者改成加锁版本，现版本复跑干净（见「观测到的 1 次 DATA RACE」）。
- 抽检中抓到 **2 个真竞态，都是「测试侧」竞态**（产品代码本身加锁正确），已修根因并各配一条回归用例：
  1. `session-projection-cache`：测试同步点选错（用磁盘文件当信号，读路径落后于磁盘写）→ 偶发 panic。
  2. `remote-connection`：测试夹具 `memoryStore.ModifyRecord` 不是原子读-改-写 → 并发创建远端签名密钥时丢失更新。
- 1 处**未定位的偶发**（`schedule` 组合投递用例，1 次，未能再复现）记录在「残余风险」。

## 结果总表（`-race -count=2 -p 1`）

| 包 | count=2 | count=10 加压 | 备注 |
|---|---|---|---|
| `packages/core/session` | PASS | PASS | |
| `packages/core/agent-loop` | PASS | — | 首次失败是他人并发改动导致编译不过（`fakePersistHooks` 缺字段），改完后 PASS |
| `packages/core/agent` | PASS | PASS | |
| `packages/api/gateway` | PASS | PASS | 他人正在改 `index.go`，只读不改 |
| `packages/api/session-controller` | PASS | PASS | 同上（他人正在改 `skill_catalog.go`） |
| `packages/session/session-projection` | PASS | PASS | |
| `packages/session/session-projection-cache` | PASS（修复后） | PASS（修复后） | **发现 1**，修复前 count=10 失败 |
| `packages/session/session-persistence-jsonl` | PASS | — | 首次失败是他人未完成改动的功能失败，非竞态 |
| `packages/session/session-persistence-sqlite` | PASS | — | 整体复跑 398s；中途一次 RACE 报告来自他人未提交用例，见下节 |
| `packages/mcp/mcp-client` | PASS | PASS | |
| `packages/mcp/mcp-manager` | PASS | — | 他人正在改 `status_gateway.go` |
| `packages/subprocess/subprocess-local` | PASS | PASS | 20 处 `go func`，PTY 生命周期全为锁内状态机 |
| `packages/terminal/terminal-bash` | PASS | PASS | count=10 需 5.5min（grace/超时类用例） |
| `packages/schedule/schedule` | PASS | — | 最终轮 PASS；早前 1 次偶发见「残余风险」 |
| `packages/subagent/subagent` | PASS | — | 他人正在改 `index.go`；最终轮出现过 1 次挂起（见残余风险），复跑 19s 通过 |
| `packages/llm/token-meter` | PASS | PASS | |
| `packages/compaction/compaction-basic` | PASS | PASS | |
| `packages/boot/app-boot` | PASS | — | 他人正在改（多次编译中断），最终 PASS |
| `packages/client/remote-connection` | PASS（修复后） | PASS（修复后） | **发现 2**，修复前整包 count=10 失败 1 次 |

## 发现 1：`session-projection-cache` 的测试同步点选在磁盘而不是读路径（测试竞态）

- **现象**：`TestMandatoryWritePointsAndListing` 偶发 `panic: invalid memory address or nil pointer dereference`（`cache_test.go:160`）；`CachedSnapshot` 返回 `ok=true` 但 `AsOfSeq=-1`、`Values["title"]` 是 nil `*string`，而同一时刻磁盘文件里已经是 `title.seq=1, val="Hello"`。
- **复现（修前）**：单测独立 `-count=50` → 4 次 panic（8%）；两用例成对跑时，凡 `TestColdSnapshotSeedsAndWritesBack` 先跑的 shuffle 种子（1..8 中 2/4/5/6）→ 4/8 失败；整包 `-race -count=10 -shuffle=1796304053033835624` → 稳定复现。
- **根因**：`storagedomain.KvTable.Put` 在同一个写链作业里**先落盘、再刷新内存读面**（`domain.go:280-291`：`unit.PutRecord` → 加锁 `t.set`）。用例的 `waitFor` 轮询的是磁盘文件（`readDoc`），于是它可以在内存读面刷新前先返回，紧接着的 `CachedSnapshot` 仍读到创建时那条 `seq=-1` 的检查点。属"用旁路信号做同步点"的测序竞态，不是产品缺陷。
- **修法**：把等待条件换成被测读路径本身（`CachedSnapshot(...).AsOfSeq == 1`），磁盘断言仍保留在其后。不引入 sleep。
- **证据**：修后 seed 2/4 全绿；`-count=200` 单测 0 失败（修前 4/50）；整包 `-race -count=10` 绿；`-race -count=2` 绿。

## 观测到的 1 次 DATA RACE（归属他人未提交改动，只记录）

`session-persistence-sqlite` 在最终一轮 `-count=2` 中报过 1 次 `WARNING: DATA RACE`：

- 写方：archiver goroutine（`cold_store.go:105` → `persistence.go:116` warn 回调）→ `testLogger.Warn` → 用例的收集闭包；
- 读方：用例主 goroutine 的轮询（`cold_extra_test.go:385`）读同一收集变量。
- 归属：`cold_extra_test.go` 是他人（`persist-rest2`）**尚未提交的新文件**，报错时该文件在 5 秒内被作者改过（mtime 21:57:26，报错轮次编译于 21:52）。当前版本 `warningLog` 已用 `sync.Mutex` 保护 `add/snapshot`，复跑 `-race -count=3`、整包 `-race -count=2 -p 1`（398s）均干净。
- 结论：竞态在"调用方回调由产品 goroutine 触发 + 用例收集器未同步"这一层，属测试竞态；因其文件正被他人在改，本轮只记录、未改动。

## 发现 2：`remote-connection` 夹具 `ModifyRecord` 丢失更新（测试夹具竞态）

- **现象**：`TestRemoteBrowserAuthAtomicallyCommittedKeyWins` 偶发 `remote_auth_test.go:152: writes: 2`（期望 1）。
- **根因**：`memoryStore.ModifyRecord` 是"锁内读 `current` → 解锁 → hook/mutate → 再加锁写"，两次并发 `CreateRemoteBrowserAuth` 都读到 `nil`，于是**都写入**，后者覆盖前者，两个实例各持一把密钥。而 `credentials.CredentialProvider.ModifyRecord` 契约要求"对单条记录的串行读-改-写，返回写完后的记录（mutate 放弃时返回当前记录）"。产品侧 `initializeSecret` 拿到返回记录后直接用（`readSecret(stored)`），因此夹具违约就把产品正确行为测成了失败。
- **修法**：提交前做比较-交换——若 `m.records[key]` 在 `current` 之后被别处（含模拟的外部写入方）改过，则**不改写、直接采用已提交记录**；同时新增回归用例 `TestRemoteBrowserAuthOverlappingCreationAdoptsTheCommittedKey`，用夹具既有 `hook`（正处于读→提交窗口）确定性地把竞争方排到前面。
- **证据**：
  - 修前：新回归用例 **5/5 必现** `writes: 2`；整包 `-race -count=10 -shuffle` 1 次天然失败；单测 `-cpu=2 -count=300` 2 次、`-cpu=8 -count=300` 1 次。
  - 修后：新回归用例 **30/30 通过**；`TestRemoteBrowserAuthAtomicallyCommittedKeyWins -count=50` 绿；整包 `-race -count=10` 绿（10.8s）；`-race -count=2` 绿。

## 与他人改动的冲突（只记录，未改动）

同一工作区有十余个 agent 并发写。以下包在本轮处于"被他人修改"状态，我只读未改；其瞬时失败均为他人半成品导致：

- `packages/boot/app-boot`（`config_schema_*`、`compatibility_preflight.go`、`index.go`，改动中）→ 一度 `undefined: jsonMarshal/schemaAccepts`，连带 `schedule`、`subagent`、`api/session-controller` 编译失败。
- `packages/api/gateway`、`packages/api/session-controller`、`packages/subagent/subagent`、`packages/mcp/mcp-manager`、`packages/core/agent-loop`（测试夹具字段在改）、`packages/session/session-persistence-jsonl`（`catalog_migration_test.go` 功能失败，非竞态）。
- 我自己的改动只有 3 个测试文件：`remote_auth_test.go`、`support_test.go`、`session-projection-cache/cache_test.go`（+75/−5）。

## 残余风险

- **`schedule/schedule` `TestCompositionSourceInstancesThroughTheLoader` 一次偶发失败**（`composition_e2e_test.go:434`：`the model saw [1 id], want [2 ids]`；发生在 `-shuffle -count=2` 且机器高负载时）。之后再跑：单测 `-count=30 -cpu=1,2,4` 90 次、整包 `-count=2 -shuffle=on` 3 次全绿，未能再复现。若复现，优先查"投递 receipt 已落库但模型请求只带了一条输入"的窗口（可能是编排侧可见性顺序，而非数据竞争——race detector 未报告）。
- **`subagent/subagent` 1 次挂起**：最终轮里测试进程 12 分钟只用 0.01s CPU（阻塞而非计算），随后同一命令复跑 19s 全绿、`-count=2` 通过。当时该包文件自 20:51 未再变动，故不是半成品编译问题，更像某用例在极端负载下等待的定时器/信号被饿死；未定位到具体用例（挂起时无输出）。建议后续用 `-timeout 120s` 复跑以拿到 goroutine dump。
- `terminal-bash`、`subprocess-local` 的 PTY/grace 用例在 4 核高负载下耗时长（单包 count=10 可达 5.5min），`-race` 下更容易碰 `-timeout`，建议 CI 给这两包更长的超时。
- 本轮只抽检 19 包；`packages/core/agent-loop` 的 `tool_batch_abort`、`api/gateway` 的 `appReady` 门控都在他人改动中，改动落定后应补一轮 `-race -count=10`。

## 复现命令

```bash
export HOME=/data/zeokeel/.local/home GOTMPDIR=/root/.cache/zeokeel-tmp \
       TMPDIR=/root/.cache/zeokeel-tmp GOCACHE=/data/zeokeel/.gocache CGO_ENABLED=1
go test -tags purego -race -count=2 -p 1 ./packages/session/session-projection-cache/ 
go test -tags purego -race -count=10 -p 1 ./packages/client/remote-connection/
go test -tags purego -race -count=200 -run '^TestMandatoryWritePointsAndListing$' ./packages/session/session-projection-cache/
go test -tags purego -race -count=30  -run '^TestRemoteBrowserAuthOverlappingCreationAdoptsTheCommittedKey$' ./packages/client/remote-connection/
```