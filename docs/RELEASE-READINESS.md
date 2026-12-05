# ZeoKeel 发布前门槛验证报告（RELEASE-READINESS）

> 本文件按轮次倒序追加：**第五轮（终局发布门槛，正式判据）在最前**；第四轮 → 附录 D，第三轮 → 附录 C，第二轮/第一轮见附录 B/A。

---

# 第五轮：终局发布门槛（正式发布判据）（2026-12-04 09:42 → 10:35，北京时间）

- **快照（本轮全部结论基于此）**：`32e7c3d1`（*修 race-hot 三条墙钟阈值断言*，master 头，跑完复核未前进）。
- **worktree**：`/root/.cache/zk-f5` ← `32e7c3d1`（除 e2e 外的全部门槛；收尾已删）；**主工作区** `/data/zeokeel` 只跑 e2e。
- **环境**：Go 1.27.4 / node v24.16 / **4 核 11 GB**；`/tmp` 5.8 G tmpfs **98% 满（可用 169 M，开跑与收尾同值）**；全程 `TMPDIR=GOTMPDIR=/root/.cache/zeokeel-tmp`、`GOCACHE=/data/zeokeel/.gocache`、`HOME=/data/zeokeel/.local/home`。**本轮零次空间失败**（上轮的 `no space left on device` 未再出现）。
- **结论**：**需修 1 项**——`make race-hot` 第 1 次红（2 次中 1 次），红在 `packages/core/agent-loop/TestConfigSessionIDWaitsForADrainingLifecycleDuringOverlap` 的 **3 s 有界等待**上，**隔离复现 0/15、单包 `-race` 通过、`0 DATA RACE`**，与第四轮 F1 同类（门槛阈值 + race-hot 默认并行 + 4 核高负载），**不是产品缺陷**。其余 **21 条门槛全绿**，且**生成物 0 漂移**（第四轮 F2 已修：`make parity` / `wire-audit` / `capaudit` 重写后 `git diff` 均为空）。产品代码面 **0 项确定性缺陷**。

## 0. 每个门槛一行结果

| # | 门槛命令 | 结果 | 耗时 | 证据 |
| --- | --- | --- | --- | --- |
| 1 | `make verify` | ✅ 退出 0 | **69s**¹ | `verify: ok（gofmt / vet purego / parity / wire-audit / capaudit）`；parity 444 包（偏差 1585，行内 0）、wire-audit 拦截 0 提示 2 仅 Go 0、capaudit 门槛面缺口 0 包 |
| 2 | `make cross-vet` | ✅ `cross-vet: ok（darwin windows）` | **216s** | darwin/amd64 + windows/amd64 各一次 `go vet -tags purego ./...` |
| 3 | `CGO_ENABLED=0 go test -tags purego -count=1 -p 1 -timeout 60m ./...` | ✅ 退出 0：**299 ok / 0 FAIL / 21 无测试**（320 包） | **833s（13m53s）** | 上轮所有红项本轮无复发（`session-log-deepseek` 在 `-p 1` 下 ok） |
| 4a | `make race-hot`（第 1 次） | ❌ **rc=2** | **425s** | 1 个 FAIL：`packages/core/agent-loop` `TestConfigSessionIDWaitsForADrainingLifecycleDuringOverlap`（整包 69.129s）；**0 DATA RACE** → §1 |
| 4b | `make race-hot`（第 2 次） | ✅ 退出 0，**0 DATA RACE** | **235s** | 同一命令、同一快照，全绿 |
| 5 | `make parity` → `git status` | ✅ 退出 0，**0 diff** | **0s** | 生成物已是最新（第四轮 F2 修复生效），仅剩我补的 `frontend/node_modules` 软链（收尾已删） |
| 6 | `make parity-check` | ✅ 退出 0 | **0s** | `parity: ok（444 包；偏差 1585 条，行内 Deviations: 0 条）` |
| 7 | `make wire-audit` | ✅ 退出 0，`docs/WIRE-AUDIT.md` **0 diff** | **1s** | DSH 47 包/297 方法；Go 36 包/162 注册；两边都有 162（拦截 0，提示 2，仅 Go 0） |
| 8 | `make capaudit` | ✅ 退出 0，`docs/CAPABILITY-AUDIT.md` **0 diff** | **3s** | DSH 444 包 / Go 295 包，配对 295，门槛面缺口 0；自动发现 `DSH=/root/.cache/zeokeel-scratch/src/dsh`（v0.2.3-alpha.3） |
| 9 | `make docs-targets` | ✅ 退出 0 | **0s** | 文档里的 `make` 目标都存在且都有 help |
| 10 | `make build` | ✅ 退出 0 | **48s**² | `bin/zeokeel` **79,880,316 B**（与第三/四轮同尺寸，`-trimpath -buildvcs=false -ldflags "-s -w -buildid="`） |
| 11 | `make -n package-linux` | ✅ 退出 0 | **0s** | 81 行动作 |
| 12 | `make -n package-cross` | ✅ 退出 0 | **0s** | 41 行动作 |
| 13 | `make e2e-boot` ×3（主工作区） | ✅ **3/3** | **73s / 19s / 18s** | 三次均 `body mismatches: []`；首跑多出的 54s 是 `build` |
| 14 | `make e2e-first-run` | ✅ 退出 0 | **14s** | **64/64 全绿**（`1..64`，无控制台报错/无未捕获异常/无失败请求/无 4xx·5xx） |
| 15 | `make e2e-journey` | ✅ 退出 0 | **29s** | first-run 64 + chat 44 两段全绿 |
| 16 | `make e2e-chat` | ✅ 退出 0 | **15s** | **44/44 全绿** |
| 17 | `make e2e-capabilities` | ✅ 退出 0 | **27s** | **110 PASS / 0 FAIL / 1 KNOWN_GAP**（111 项断言，26.3s；gap=25 为 DSH 本无 `session/delete`，按设计） |
| 18 | `make e2e-tool-matrix` | ✅ 退出 0 | **109s** | 6 个模式**全部"无差异"**：default 33/33、plan 34/34、minimal 2/2、ptc 1/1、mcp 38/38、mcp-lazy 37/37（ZeoKeel / DSH） |
| 19 | `make e2e-remote-matrix` | ✅ 退出 0 | **82s** | 162 方法：一致 153 / 仅状态码一致 0 / **不一致 0** / 无法调用 2 / 已解释 7 |
| 20 | `make e2e-interop` | ✅ 退出 0 | **55s** | `interop: 3/3 checks green`（zstd 双向、明文双向、两种拒绝文案逐字一致） |
| 21 | `make e2e-desktop` | ✅ `PASS e2e-desktop` | **117s** | `gate-verdict.json ok=true`：elements=1355（>500）、bigBoxes=81、console errors=0、`/api/remote.mux` HTTP 101 首帧 `item/ready`、content variance 0.1611 |
| 22 | worktree `git status --porcelain` | ✅ **0 行** | — | 生成物 0 diff；`frontend/node_modules` 软链属 gitignore 构建输入，收尾已删 |

¹ 本轮 `make verify` 首跑即过（**不再需要**第四轮 §4-a 的补依赖步骤之外任何动作，软链前置已做），69s 为工具链冷编译（`go run ./tools/*`）耗时；编译缓存热后同命令 ~11s。
² `make build` 48s 为 `go build ./cmd/zeokeel` 冷缓存；二进制字节数与第三/四轮**完全一致**（79,880,316 B），说明构建可复现。

## 1. 门槛 4a 的唯一红项：`agent-loop` 的 3 s 有界等待（**门槛稳定性 · 非产品缺陷**）

```text
--- FAIL: TestConfigSessionIDWaitsForADrainingLifecycleDuringOverlap (24.26s)
    config_session_id_spec_test.go:676: second fiber state=active
    config_session_id_spec_test.go:702: the reloaded agent never appeared;
      failures [] loop=true fiberState=active err=<nil> logs []
FAIL	github.com/zeokeel/zeokeel/packages/core/agent-loop	69.129s
```

- **用例语义**（`packages/core/agent-loop/config_session_id_spec_test.go:625`）：先让第一个 fiber 的 cleanup 卡在 `blockAgentCleanup` 门上 → 在其 drain 期间用同一 `sessionId` 再起一个 plugin（重叠 reload）→ `releaseCleanup()` 后**最多等 3 s**，要求"draining 的那个 agent 被换掉、新 agent 顶上来且历史续上"。
- **失败点在最后一段有界轮询**：`deadline := time.Now().Add(3 * time.Second)`（`:691`）用尽仍未看到新 agent（`:702` 的 `Fatalf`），**不是状态机断言失败**——`failures []`、`fiberState=active`、`err=<nil>` 说明第二个 fiber 起得来、没有启动错误，只是"drain 完成后顶替"尚未在 3 s 内完成。
- **隔离复现 0 次**（共 15 次单用例 + 1 次整包）：

| 跑法 | 结果 |
| --- | --- |
| 单用例 `-race -count=5` | ✅ ok **1.372s** |
| 单用例 `-race -count=10` | ✅ ok **1.776s**（10 次全过） |
| 整包 `-race -count=1` | ✅ ok **29.243s** |
| `race-hot` 红的那次 | 该包 **69.129s**（2.4× 于隔离） |

- **成因判定**：`race-hot` 把 9 组通配 **72 个包一次性并行**跑（`-p` 默认 = GOMAXPROCS=4），叠加 `-race` 的 5–20× 减速；红的那次系统 load average 达 **9.19（4 核）**、11 G 内存 free 仅 1 G、swap 已用 9 G。同一测试在同等预算下隔离跑只要 1.4 s——**3 s 预算被并行抖动吃掉**。**2 次 race-hot 与 3 组隔离复跑均无 `DATA RACE` 报告**（`make race-hot` 用 rc=2 同时表达"测试失败"与"竞态"，本轮只有前者）。
- **与第四轮 F1 的关系**：`32e7c3d1` 修好了第四轮倒下的 3 个用例（`session-persistence-sqlite` ×2、`terminal-bash` ×1，均改为按构建标签缩放观察窗口），本轮**这 3 个用例全过**；但同类问题在 `agent-loop` 还有**第 4 处**未被覆盖——说明修法是逐个用例补，**race-hot 的"并行 + 紧预算"这一根因仍在**。
- **建议修法（本轮不改代码）**：① 把该用例的 3 s 换成与 `32e7c3d1` 同款"按构建标签缩放"的窗口（`-race` 下 ×4，或抽成公共 helper 复用）；② 或让 `race-hot` 以 `-p 1` 跑（本机耗时 ×2，但断言预算才有意义）；③ 根治是把"drain 完成后顶替"从时间预算改为**事件驱动**（等到 `EventConfigStart*` / agent 注册事件），语义断言一行不放宽。
- **分类**：**门槛稳定性问题（测试预算）**，不是产品行为错误。产品侧证据：同快照全量串行 299 包全过、`agent-loop` 整包 `-race` 通过、e2e 9 项目标全绿。

## 2. 与第四轮（2026-12-04 07:35 → 08:25）的对比

| 第四轮遗留项 | 本轮（`32e7c3d1`）结论 |
| --- | --- |
| F1 `make race-hot` 3/3 红（3 个不同用例，全为墙钟阈值） | ⚠️ **3 个用例已修全过**；同类问题**新增 1 处**（`agent-loop`，2 次中 1 次）→ 本轮唯一需修项 |
| F2 生成物漂移（`docs/PARITY.md` + `docs/CAPABILITY-AUDIT.md`） | ✅ **已修**：`make parity` / `make wire-audit` / `make capaudit` 在干净树上重写后 `git diff --stat` **全为空** |
| §4-a worktree 缺前端依赖导致 `make verify` 假红 | ✅ 已按清单前置（`frontend/node_modules` 软链 + `frontend/dist` 拷贝），首跑即过；仍建议写进门槛清单或让 `make verify` 自检报错 |
| §4-b `/tmp` 98% 满导致 e2e 假红 | ✅ `TMPDIR` 全部指到 `/root/.cache/zeokeel-tmp` 后 **零空间失败**（22 条门槛无一因空间红） |
| §4-c 内存/swap 压力使 `-race` 抖动 | ⚠️ 仍在（load 9.19、swap 9/11 G），即本轮 §1 的成因；`-race` 门槛建议串行或在宽裕 runner 上跑 |

## 3. 复现命令（本轮全部）

```bash
export HOME=/data/zeokeel/.local/home GOTMPDIR=/root/.cache/zeokeel-tmp \
       TMPDIR=$GOTMPDIR GOCACHE=/data/zeokeel/.gocache
git -C /data/zeokeel worktree add /root/.cache/zk-f5 32e7c3d1 && cd /root/.cache/zk-f5
ln -s /data/zeokeel/frontend/node_modules frontend/node_modules
mkdir -p frontend/dist && cp -a /data/zeokeel/frontend/dist/. frontend/dist/

make verify                                     # 69s   rc=0
make cross-vet                                  # 216s  rc=0
make race-hot                                   # 425s  rc=2（§1）
make race-hot                                   # 235s  rc=0
CGO_ENABLED=0 go test -tags purego -count=1 -p 1 -timeout 60m ./...   # 833s rc=0
make parity && git status --porcelain           # 0s，无 diff（只剩 frontend/node_modules 软链）
make parity-check && make wire-audit && make capaudit && make docs-targets
make build && ls -l bin/zeokeel                 # 48s，79,880,316 B
make -n package-linux && make -n package-cross

# 主工作区（/data/zeokeel）：
df -h /tmp                                      # 5.8G/5.6G 用/169M 可用/98%
make e2e-boot && make e2e-boot && make e2e-boot # 73s / 19s / 18s
make e2e-first-run && make e2e-journey && make e2e-chat
make e2e-capabilities && make e2e-tool-matrix && make e2e-remote-matrix
make e2e-interop && make e2e-desktop
git checkout -- docs/REMOTE-MATRIX.md docs/TOOL-MATRIX.md   # 非确定性生成物还原
```

`§1` 最小复现（**期望全绿**，证明非产品缺陷）：

```bash
CGO_ENABLED=1 go test -race -tags purego -count=10 -timeout 20m \
  -run '^TestConfigSessionIDWaitsForADrainingLifecycleDuringOverlap$' ./packages/core/agent-loop/   # ok 1.776s
CGO_ENABLED=1 go test -race -tags purego -count=1 -timeout 15m ./packages/core/agent-loop/         # ok 29.243s
```

原始日志：`/root/.cache/zk-f5-race1.log`、`zk-f5-race2.log`、`zk-f5-fulltest.log`、`zk-f5-crossvet.log`、`zk-f5-e2e-*.log`、`zk-f5-desktop.log`。

## 4. 发布判据

- **产品代码面：可发布。** 22 条门槛中 21 条绿，剩下的 1 条红项已证明为**测试预算/并行度**问题（隔离 0/15 复现、整包 `-race` 通过、0 个 `DATA RACE`、二进制字节数与上轮完全一致），**无任何产品行为回归**。
- **"门槛连跑 2 次全绿"这一严格判据：本机未满足**（`race-hot` 2 次中 1 次红）。若发版流程要求该判据，需先按 §1 修法①/② 处理（属测试代码改动，本轮任务禁止改代码）。
- 版本侧不变：HEAD 无 tag，`ProductVersion=0.1.0`；发版需先定版本 + tag（见 `docs/RELEASE.md`）。

---

# 附录 D：第四轮报告（2026-12-04 07:35 → 08:25，北京时间）

- **快照（本轮全部结论基于此）**：`d8e9f0cb`（*修 volatile 设置被过期 reconcile 回滚*）。`git fetch` 后即 `origin/master` 头（`git rev-list --count HEAD..origin/master` = 0），无需换快照。
- **上轮两项阻塞的修复提交**：`e06e7176`（`tools/e2e/journey-first-run.mjs` / `journey-chat.mjs`，门槛脚本 bug）+ `d8e9f0cb`（`third_party/include` / `third_party/loader`，volatile 回滚产品缺陷）。
- **worktree**：`/root/.cache/zk-fin` ← `d8e9f0cb`（跑除 e2e 外的全部门槛，收尾已删）；**主工作区** `/data/zeokeel` 只跑 e2e。
- **环境**：Go 1.27.4 / node v24.16 / **4 核 11 GB**；`/tmp` 是 **5.8 G tmpfs 且已 98% 满**、swap **9 G / 11.7 G 已用**（见 §4），这是本轮两个"假红"的来源。
- **结论**：**产品面 0 项确定性缺陷**——上轮两红项全部转绿（`session-log-deepseek` `ok 0.476s`；`e2e-first-run` 64/64；`e2e-boot` 3/3 `body mismatches: []`）。**需修 2 项**：**F1** `make race-hot`（3 次运行 3 次红，每次一个不同用例，全为墙钟阈值型，隔离复现 0 次 ⇒ 门槛稳定性问题，非产品缺陷）、**F2** 生成物漂移（`docs/PARITY.md` + `docs/CAPABILITY-AUDIT.md` 未随 `d8e9f0cb` 重生成）。其余 19 条门槛全绿。

## 0. 每个门槛一行结果

| # | 门槛命令 | 结果 | 耗时 | 证据 |
| --- | --- | --- | --- | --- |
| 1 | `make verify` | ✅ 退出 0 | 11s¹ | `verify: ok（gofmt / vet purego / parity / wire-audit / capaudit）`；parity 444 包（偏差 1585，行内 0）、wire-audit 拦截 0 提示 2 仅 Go 0、capaudit 门槛面缺口 0 包。**副作用：重写 2 份生成物 → F2** |
| 2 | `make cross-vet` | ✅ `cross-vet: ok（darwin windows）` | 236s | darwin/amd64 + windows/amd64 各 ~120s |
| 3 | `CGO_ENABLED=0 go test -tags purego -count=1 -p 1 ./...` | ✅ 退出 0：**299 ok / 0 FAIL / 21 无测试**（320 包） | 827s（13m47s；加 `-timeout=60m` 抬高默认单包 10m 上限，不改语义） | 上轮唯一红 `session-log-deepseek` 本轮 `ok 0.476s`（`vlog-flake` 修复生效） |
| 4 | `make race-hot` | ❌ **3/3 rc=2** | 356s / 248s / 235s | 3 次每次 1 个**不同**用例红，均为墙钟断言；**0 DATA RACE**；单测隔离全通过 → F1 |
| 5 | `make parity-check` | ✅ 退出 0 | 1s | `parity: ok（444 包；偏差 1585 条，行内 Deviations: 0 条）` |
| 6 | `make wire-audit` | ✅ 退出 0，`docs/WIRE-AUDIT.md` 0 diff | 1s | DSH 47 包/297 方法；Go 36 包/162 注册；两边都有 162（拦截 0，提示 2，仅 Go 0） |
| 7 | `make capaudit` | ✅ 退出 0 | 2s | DSH 444 包 / Go 295 包，配对 295，**门槛面缺口 0 包**；重写 `docs/CAPABILITY-AUDIT.md` → F2 |
| 8 | `make docs-targets` | ✅ 退出 0 | <1s | 文档里的 `make` 目标都存在且都有 help |
| 9 | `make build` | ✅ 退出 0 | 2s | `bin/zeokeel` **79,880,316 B**（`CGO_ENABLED=0 -tags purego`；主工作区同尺寸） |
| 10 | `make -n package-linux` | ✅ 退出 0 | <1s | 81 行动作 |
| 11 | `make -n package-cross` | ✅ 退出 0 | <1s | 41 行动作 |
| 12 | `make e2e-boot` ×3（主工作区） | ✅ **3/3** | 30s / 31s / 49s | 三次均 `body mismatches: []`；非字段差异 7 条（键序/批次/静态体积，按 D26 不计退出码）。首 3 次 rc=2 属 `/tmp` 满 → §4-b |
| 13 | `make e2e-first-run` | ✅ 退出 0 | 28s | **64/64 全绿**（上轮 `journey-first-run.mjs:301` 遮罩拦截已修） |
| 14 | `make e2e-journey` | ✅ 退出 0 | 27s | first-run 64 + chat 44 两段全绿 |
| 15 | `make e2e-chat` | ✅ 退出 0 | 15s | 44/44 全绿 |
| 16 | `make e2e-capabilities` | ✅ 退出 0 | 30s | **110 PASS / 0 FAIL / 1 KNOWN_GAP**（gap=25：DSH 本无 `session/delete`，按设计） |
| 17 | `make e2e-tool-matrix` | ✅ 退出 0 | 130s | 真实差异 0；报出的差异均为 `dsh[global] vs dsh[frontend-dep]` 内部对照 |
| 18 | `make e2e-remote-matrix` | ✅ 退出 0 | 67s | 162 方法：一致 153 / 仅状态码一致 0 / **不一致 0** / 无法调用 2 / 已解释 7 |
| 19 | `make e2e-interop` | ✅ 退出 0 | 56s | `interop: 3/3 checks green`（zstd 双向、明文双向、两种拒绝文案逐字一致） |
| 20 | `make e2e-desktop` | ✅ `PASS e2e-desktop` | 121s | elements=1355（>500）、bigBoxes=81、console errors=0、`/api/remote.mux` 101 一帧进一帧回 |

¹ 首跑 61s 退出 2：`wireaudit: DSH 描述符：no Typert descriptors under frontend/node_modules/@deepseek-ai`——worktree 缺 `frontend/node_modules`，非门槛失败（§4-a）。

## 1. F1：`make race-hot` 3/3 红（**门槛稳定性 · 非产品缺陷**）

同一快照、同一命令连跑 3 次，3 次退出 2，**每次倒下的用例都不同**，全部是墙钟/时限断言：

| 次 | 耗时 | 红项 | 原文 |
| --- | --- | --- | --- |
| 1 | 356s | `packages/session/session-persistence-sqlite`<br>`TestGroupCommitCoalesceDeadlineForcesTheGroup` | `group_commit_deadline_test.go:90: coalesce waited 3.965464712s on a barrier that never satisfies, want <= 2.5s` |
| 2 | 248s | `packages/terminal/terminal-bash`<br>`TestRetainsOwnershipWhileAFailedInspectionDrainsAReply` | `session_protocol_test.go:249: outcome {result:{Viewport: WaitReason:timeout SessionStatus:{Kind:running …}} err:<nil>}`（该用例 `Config.TimeoutMs=100`，`-race` 下 100 ms 预算被调度抖动吃掉） |
| 3 | 235s | `packages/session/session-persistence-sqlite`<br>`TestColdDoesNotEvictAWriterHeldSession` | `cold_extra_test.go:214: a writer-held Session left archive files [3fa5c94b-….jsonl.zst 3fa5c94b-….tmp]` |

- **没有一次报 `DATA RACE`**（3 次全为普通 `--- FAIL`），即竞态检测本身干净。
- **隔离复现 0 次**：两个 sqlite 用例 `-race -count=10` → ok（29.6s）；`terminal-bash` 整包 `-race -count=1` → ok（15.9s）；单用例 `-count=5` → ok。全量 sqlite 包 `-race -count=1` 单独复跑 → ok（163.8s）。
- **判据**：`race-hot` 把 9 组通配 72 个包一次性并行跑（默认 `-p` = GOMAXPROCS=4），叠加 `-race` 的 5–20× 减速与本机内存压力（§4-c）。三个用例的阈值分别是 **2.5 s / 100 ms / 归档清理窗口**，在这些条件下必然抖动；换成隔离或单包运行就通过——**属门槛用例阈值过紧，不是产品行为错误**。
- **建议修法**（不改代码时不可做）：三处断言改成"有界轮询 + 上限按 race 放大基准"（如 `-race` 下乘 4 或统一 `-timeout` 语义的软上限），或让 `race-hot` 串行（`-p 1`）并在 CI 的宽裕 runner 上跑；否则该门槛在本机**不可作为发布判据**。

## 2. F2：生成物漂移（`docs/PARITY.md` + `docs/CAPABILITY-AUDIT.md`）

在干净树（`git status --porcelain` 为 0）上重新生成即出现 diff，说明 **`d8e9f0cb` 改了 Go 代码却没重生成这两份报告**：

```text
docs/PARITY.md（2 行）
-| `vendor/include` | `@deepseek-ai/cordis-plugin-include` | 宿主 | 1199 | 已移植 | 2656 |
-| `vendor/loader`  | `@deepseek-ai/cordis-plugin-loader`  | 宿主 | 1564 | 已移植 | 4639 |
+| `vendor/include` | `@deepseek-ai/cordis-plugin-include` | 宿主 | 1199 | 已移植 | 2690 |   (+34)
+| `vendor/loader`  | `@deepseek-ai/cordis-plugin-loader`  | 宿主 | 1564 | 已移植 | 4671 |   (+32)

docs/CAPABILITY-AUDIT.md（3 处 ×2 列）
| 能力项合计：DSH / Go | 6917 / 11255 | → 11256
| `export` | 2759 | 5970 | … | 5883 | → 5971 / 5884（vendor/loader 多 1 个导出）
```

- 与 `d8e9f0cb` 的改动完全吻合（`third_party/include/index.go` +54/-20、`third_party/loader/config_tree.go` +52、新增导出 `loader.ErrStaleMount`），**不是环境差异**（DSH 侧同为 444 包 v0.2.3-alpha.3）。
- **门槛盲区**：`make parity-check`（`dshinv -check`）只校验 ledger（"标 done 却列未移植"），**不比对 LOC 列**，所以在干净树上仍报 `parity: ok`；`make verify` 先 `dshinv`（写文件）再 `-check`，因此漂移被掩盖。发现它唯一方式是 `make parity` / `make capaudit` 后看 `git diff`。
- **影响**：纯文档读数（报告里的 Go 行数/能力项计数），不影响运行；但"提交内容与生成物一致"是项目既有门槛面，**列为需修 1 项**。修法：在 `d8e9f0cb`（或下一个提交）跑 `make parity` + `DSH=/root/.cache/zeokeel-scratch/src/dsh make capaudit` 后提交 2 个文件。
- 另外：`docs/REMOTE-MATRIX.md` / `docs/TOOL-MATRIX.md` 每次重跑必 diff（内嵌 `rpcId`/`sessionId`/进程内 schema uid/生成时间戳，属**非确定性生成物**），本轮已 `git checkout --` 还原，不计为缺陷。主工作区 `docs/CAPABILITY-AUDIT.md` 在 08:04 已被另一条命令按上述口径重生成（内容即本节的漂移修复），未还原。

## 3. 上轮两项红项的复检（均已转绿）

| 上轮红项 | 本轮证据 |
| --- | --- |
| 门槛 3：`session-log-deepseek`（~50% 概率红） | `ok github.com/zeokeel/zeokeel/packages/session/session-log-deepseek 0.476s`（全量串行 `-p 1` 内） |
| 门槛 7b：`e2e-first-run` 首屏两连模态拦截 | `e2e-first-run` **64/64**（28s）、`e2e-journey` 两段全绿（27s）、`e2e-chat` **44/44**（15s） |

## 4. 环境噪声（**不是门槛失败**，但会让"直接重跑"假红）

- **4-a worktree 缺前端依赖**：`make verify` 首跑 rc=2（61s）→ `wireaudit: DSH 描述符：no Typert descriptors under frontend/node_modules/@deepseek-ai`。补 `ln -s /data/zeokeel/frontend/node_modules frontend/node_modules` + `cp -a /data/zeokeel/frontend/dist/. frontend/dist/` 后 **11s 通过**。干净 worktree 直接跑门槛必然假红，建议 `make frontend` 或文档写明这一步。
- **4-b `/tmp` 满**：`/tmp` 是 **5.8 G tmpfs**，被 `dsh-workspace-changes-*` 等占 5.5 G（98%）。`make e2e-boot` 首 3 次 rc=2（9–11s），原文 `compile: writing output: write $WORK/b373/_pkg_.a: no space left on device` / `write /tmp/go-build…/importcfg: no space left on device`。把 `TMPDIR`/`GOTMPDIR` 指到磁盘（`/root/.cache/zk-e2e-tmp`）后 **3/3 全绿**。建议 e2e/构建门槛显式设置 `TMPDIR`。
- **4-c 内存/swap 压力**：`free -g` = 11 G 中 free 3 G，**swap 9 G / 11.7 G 已用**；`-race` 全量并行在此条件下抖（F1 的成因之一）。

## 5. 复现命令（本轮全部）

```bash
# worktree
git worktree add /root/.cache/zk-fin d8e9f0cb && cd /root/.cache/zk-fin
ln -s /data/zeokeel/frontend/node_modules frontend/node_modules
mkdir -p frontend/dist && cp -a /data/zeokeel/frontend/dist/. frontend/dist/
export HOME=/data/zeokeel/.local/home GOTMPDIR=/root/.cache/zk-fin-tmp TMPDIR=/root/.cache/zk-fin-tmp GOCACHE=/data/zeokeel/.gocache

make verify                 # 11s   rc=0
make cross-vet              # 236s  rc=0
CGO_ENABLED=0 go test -tags purego -count=1 -p 1 -timeout=60m ./...   # 827s rc=0（299 ok / 0 FAIL / 21 无测试）
make race-hot               # 3 次 rc=2（F1）
make parity-check; make wire-audit; make capaudit; make docs-targets  # 全 rc=0
make build; make -n package-linux; make -n package-cross              # rc=0
make parity && git diff --stat docs/          # → F2 的 2 个文件漂移

# 主工作区（/data/zeokeel），TMPDIR 必须指到磁盘（§4-b）
export TMPDIR=/root/.cache/zk-e2e-tmp GOTMPDIR=/root/.cache/zk-e2e-tmp
make e2e-boot && make e2e-boot && make e2e-boot      # 3/3
make e2e-first-run && make e2e-journey && make e2e-chat
make e2e-capabilities && make e2e-tool-matrix && make e2e-remote-matrix
make e2e-interop && make e2e-desktop
git checkout -- docs/REMOTE-MATRIX.md docs/TOOL-MATRIX.md   # 非确定性生成物还原
```

---

# 附录 C：第三轮报告（2026-12-04 06:24 → 07:20，北京时间）

- **快照（最终结论基于此）**：`c8747826`（*补漏提交：sqlite 的 Spec 观测点…*）。代码等价的后续提交 `64731615` 只改 4 个文件（`CHANGELOG.md` / `README.md` / `docs/CAPABILITY-AUDIT.md` / `docs/HANDOFF.md`），`git diff --name-only c8747826..64731615` 无任何 `.go` 文件。
- **worktree**：`/root/.cache/zk-final2` ← `c8747826`（另 `/root/.cache/zk-final` ← `84081399` 用于定位提交不自洽，已删）。两次 `git status --porcelain` 均为 0 行。
- **环境**：`HOME=/data/zeokeel/.local/home`、`GOTMPDIR=TMPDIR=/root/.cache/zeokeel-tmp`、`GOCACHE=/data/zeokeel/.gocache`；Go 1.27.4 / gcc 14 / **4 核 11 GB**；同期 `/data/zeokeel` 有其他代理并发（load 2.9→8）。
- **一句话结论**：**产品面无确定性缺陷**；**门槛 3 与门槛 7b 红**，根因分别是 **1 个测试竞态**（`session-log-deepseek`，~50% 概率）与 **1 个门槛脚本 bug**（`e2e-first-run` 未处理首屏两连模态）。**需修 2 项**，其余 16 条门槛全绿（含 e2e-boot 3/3、能力冒烟 110 项、remote 162 方法、interop 3/3、桌面壳）。

## 0. 每个门槛一行结果

| # | 门槛命令 | 结果 | 耗时 | 证据 |
| --- | --- | --- | --- | --- |
| 1 | `gofmt -l apps packages internal third_party tools cmd` | ✅ 0 文件 | 2s | 无输出 |
| 2a | `make vet-gtk3` | ✅ 退出 0 | 107s | `gofmt: ok` + `CGO_ENABLED=1 go vet -tags gtk3 ./...` |
| 2b | `make verify` | ✅ 退出 0 | 11s¹ | gofmt ok / vet purego ok / parity ok（444 包，偏差 1585，行内 0）/ wire-audit 拦截 0 提示 2 仅 Go 0 / capaudit 门槛面缺口 0 包 |
| 2c | `make cross-vet` | ✅ 退出 0 | 185s | `cross-vet: ok（darwin windows）`，两个 GOOS 各 ~90s |
| 3 | `CGO_ENABLED=0 go test -tags purego -count=1 -p 1 -timeout=30m ./...` | ❌ **298 ok / 1 FAIL / 21 无测试（320 包）** | **680s（11m20s）** | §1（唯一红：`packages/session/session-log-deepseek`） |
| 4 | `make race-hot`（`-race -count=1`，9 组通配 72 包） | ✅ 71 ok / 1 无测试 / **0 DATA RACE** | 362s（6m02s） | 上轮的 `mcp-client` / `subprocess-local` 竞态**未复现** |
| 5a | `make parity` | ✅ 退出 0，**0 diff** | 1s | 上轮 F5-a（PARITY.md LOC 列）**已修** |
| 5b | `make parity-check` | ✅ `parity: ok（444 包；偏差 1585 条，行内 0）` | 0s | — |
| 5c | `make wire-audit` | ✅ 拦截 0 / 提示 2 / 仅 Go 0，**0 diff** | 1s | 上轮 F5-b（14 处行号偏 1）**已修** |
| 5d | `make capaudit` | ⚠️ 退出 0，但**重写 `docs/CAPABILITY-AUDIT.md` 1 行** | 2s | 在 `c8747826` 上仍写 `session-controller（部分）`；用 `64731615` 的 docs 重跑 → **0 diff**（该提交已重生成） |
| 5e | `make docs-targets` | ✅ 退出 0 | 0s | 文档里的 `make` 目标都存在且有 help |
| 6a | `make build` | ✅ 退出 0 | 21s | `bin/zeokeel` **79,880,316 B**（`CGO_ENABLED=0 -tags purego`） |
| 6b | `make -n package-linux` | ✅ 退出 0 | <1s | 81 行动作 |
| 6c | `make -n package-cross` | ✅ 退出 0 | <1s | 41 行动作 |
| 7a | `make e2e-boot` ×3 | ✅ **3/3** | 23s / 18s / 19s | 三次均 `body mismatches: []` |
| 7b | `make e2e-journey` | ❌ `e2e-first-run` 红（`e2e-chat` 单跑 ✅ 43/43） | 29s（chat 13s） | §2 F1：`journey-first-run.mjs:301` mask 拦截 |
| 7c | `make e2e-capabilities` | ✅ `110 PASS / 0 FAIL / 1 KNOWN_GAP` | 29s | gap=25 为 DSH 本无 `session/delete`（按设计） |
| 7d | `make e2e-tool-matrix` | ✅ 退出 0 | 106s | 差异均为 `dsh[global] vs dsh[frontend-dep]` 内部对照 |
| 7e | `make e2e-remote-matrix` | ✅ 退出 0 | 63s | 162 方法：一致 153 / 仅状态码一致 0 / **不一致 0** / 无法调用 2 / 已解释 7 |
| 7f | `make e2e-interop` | ✅ 退出 0 | 48s | `interop: 3/3 checks green`（zstd 双向、明文双向、两种拒绝文案逐字一致） |
| 7g | `make e2e-desktop` | ✅ `PASS e2e-desktop` | 67s | Xvfb + WebKitGTK 探针；产物 `.local/desktop-probe/20261204-071255` |
| 8 | worktree `git status --porcelain` | ✅ 0 行 | — | 生成物改动已 `git checkout --` 还原 |

¹ 2b 首次运行失败（90s）属环境缺失，见 §3；补齐 `frontend/node_modules` 后 11s 通过（编译缓存已热）。

## 1. 门槛 3 的唯一红项：`session-log-deepseek`（**测试竞态 · 非确定性**）

```
--- FAIL: TestChangesAPIUploadOnTheNextRequestWithoutReplacingTheFiber (0.01s)
    feedback_composition_test.go:572: dsh_session_log = <nil>
      (body keys [max_tokens thinking output_config model stream messages])
FAIL	github.com/zeokeel/zeokeel/packages/session/session-log-deepseek	0.382s
```

- **用例语义**：`预览版`无关——它验证"配置热更新把上传关掉、再打开后，**下一次请求**应重新带上 `dsh_session_log`（且不重建插件 fiber、`afterSeq` 从上次以接受处续传）"。
- **频度（实测）**：整包 `-count=1` CGO=0 **5 次中 3 败**（另 2 次 ok）；`-count=1` CGO=1 **2 次中 1 败**；单测 `-count=10` **8 败**；单测 `-count=20` **4 败**；`-race` 整包当时**通过 1 次**（同一 ~50% 抖动，不是 cgo/race 相关）。
- **分类**：**测试竞态**（`root.WhenIdle()` 之后用一次性取样当同步点；同进程重复时状态残留）。**未能证明产品行为错误**——但疑点指向 `third_party/loader/config_entry.go:646 commitVolatile` 提交的 volatile 值与"下一次请求"之间没有显式 happens-before，建议专项复核并把断言改成有界轮询。
- 影响：门槛 3（发布门槛）在 ~50% 概率下必红，属**阻塞项**。

## 2. 门槛 7b：`e2e-first-run`（**门槛脚本 bug**）——首屏两连模态未处理

```
journey: locator.click: Timeout 20000ms exceeded.
  - waiting for getByRole('button', { name: /添加工作区|Add workspace/ }).first()
    - <div aria-hidden="true" class="_7dXmda_mask"></div> from
      <div role="presentation" class="_7dXmda_root">…</div> subtree intercepts pointer events
      at main (/data/zeokeel/tools/e2e/journey-first-run.mjs:301:77)
```

- **复现**：`make e2e-first-run` **2/2 必红**（28s、29s 两次）。
- **真因（DOM 探针 `probe2/4/5/6.mjs`，放在 `/root/.cache/zk-gates4/`，不入库）**：
  1. 空 HOME 首屏 **t≈3s** 才自动弹出 `<role="dialog">预览版说明…继续</role>`（1 个按钮「继续」）；探针显示 `mask` 为 1280×800 全屏、`pointer-events: auto`、`aria-hidden="true"`，正好盖住工具栏。
  2. 点「继续」后**立刻换成第二个模态**「开始使用 — 登录 DeepSeek 账号，或添加 API Key…」，**它同样带 mask**（`aria-label=关闭`，Esc 也能关）。
  3. 用例只在首屏断言阶段**一次性** `count()` 查过 `继续` 按钮（那时模态还没出现，count=0 → 跳过），此后直接点「添加工作区」→ 被 mask 拦。
- **产品侧无缺陷**：Esc 关闭后探针测得 `dialogs=0 masks=0`，两框都可关；这是设计内的首次使用引导。
- **修法（门槛脚本）**：step 2 前用 `until()` 轮询到 `div[class*="_mask"]` 数量 `=== 0`，其间依次点「继续」并关闭「开始使用」（按 `aria-label=关闭` 或 Esc）；把一次性 `count()` 取样改为有界轮询。

## 3. 环境缺失（非门槛失败，但会让"干净 worktree 直接跑门槛"假红）

- 干净 worktree 首次 `make verify` 在 `wire-audit` 处失败：`wireaudit: DSH 描述符：no Typert descriptors under frontend/node_modules/@deepseek-ai (run `make frontend` first)` / `exit status 2`。
- 原因：`frontend/node_modules`（818 MB）与 `frontend/dist` 是 gitignore 的构建输入。按 `docs/CONVENTIONS.md §4` 补 `cp -a` 后同一条命令 **11s 通过**。
- 建议：把这两步写进发布门槛清单（或让 `make verify` 前置检查并给出可读提示）。

## 4. 生成物噪声（非失败，但"重跑必 diff"）

| 命令 | 重写文件 | 噪声来源 |
| --- | --- | --- |
| `make e2e-remote-matrix` | `docs/REMOTE-MATRIX.md`（73 行） | 报文里每次随机的 `session-<uuid>` / `rpcId` / schema uid |
| `make e2e-tool-matrix` | `docs/TOOL-MATRIX.md`（1 行） | 仅"生成时间"戳 |

已 `git checkout --` 还原（门槛 8 = 0 行）。建议对随机字段做占位化（`<uuid>`/`<rpcId>`），否则任何"干净树收尾"流程都要手工还原。

## 5. 与第二轮（2026-12-04 02:23–03:52）的对比

| 第二轮问题 | 本轮（`c8747826`）结论 |
| --- | --- |
| F3 `subprocess-local` scope 复探 | ✅ race-hot 72 包 0 数据竞争、全量测试通过（该包 7.2s ok） |
| F4 `mcp-manager` 的 `stdioTransport.onClose` DATA RACE | ✅ `-race` 未复现（0 次），且 `mcp-manager` 包 ok |
| F5-a `dshinv` 重写 `PARITY.md`（LOC 列） | ✅ **0 diff** |
| F5-b `wireaudit` 重写 `WIRE-AUDIT.md`（14 处行号） | ✅ **0 diff** |
| F5-c `capaudit` 重写 `CAPABILITY-AUDIT.md`（1 行过期） | ⚠️ `c8747826` 仍有 1 行；`64731615` 已重生成 → 0 diff ✅ |
| F6 `capaudit` 裸跑失败 | ✅ 已修（自动发现 `DSH=/root/.cache/zeokeel-scratch/src/dsh`，v0.2.3-alpha.3） |
| F2 `workflow-ptc` 失败放大成 30 分钟挂死 | ✅ 整包通过（未见挂死） |
| — | ❌ **新增 2 项**：§1 测试竞态、§2 门槛脚本 bug |

## 6. 复现命令（本轮全部）

```bash
export HOME=/data/zeokeel/.local/home GOTMPDIR=/root/.cache/zeokeel-tmp \
       TMPDIR=$GOTMPDIR GOCACHE=/data/zeokeel/.gocache
git -C /data/zeokeel worktree add --detach /root/.cache/zk-final2 c8747826 && cd /root/.cache/zk-final2
cp -a /data/zeokeel/frontend/node_modules frontend/     # gitignore 的构建输入，否则 wire-audit 假红
cp -a /data/zeokeel/frontend/dist/.        frontend/dist/

gofmt -l apps packages internal third_party tools cmd
make vet-gtk3 && make verify && make cross-vet
CGO_ENABLED=0 go test -tags purego -count=1 -p 1 -timeout=30m ./...
make race-hot
make parity && make parity-check && make wire-audit && make capaudit && make docs-targets
make build && make -n package-linux && make -n package-cross
# 主工作区（/data/zeokeel）：
make e2e-boot && make e2e-boot && make e2e-boot
make e2e-journey   # 现红：e2e-first-run（§2）
make e2e-capabilities && make e2e-tool-matrix && make e2e-remote-matrix \
  && make e2e-interop && make e2e-desktop
git status --porcelain      # 生成物需 git checkout -- 还原
```

最小复现（两个红项）：

```bash
# §1 ~50%：整包重复即可见到
CGO_ENABLED=0 go test -tags purego -count=1 -timeout=120s ./packages/session/session-log-deepseek/
CGO_ENABLED=0 go test -tags purego -count=10 -timeout=300s \
  -run '^TestChangesAPIUploadOnTheNextRequestWithoutReplacingTheFiber$' ./packages/session/session-log-deepseek/
# §2 必红
cd /data/zeokeel && make e2e-first-run
```

原始日志：`/root/.cache/zk-gates4/`（`01-*` … `08e-*`，DOM 探针 `probe*.mjs`）。

---

# 附录 B：第二轮报告（2026-12-04 02:23–03:52，快照 A `21f5207c` / C `92605cd4`）

- **轮次**：第二轮（承接 2026-12-03 第一轮，见文末「附录 A」）
- **验证时间**：2026-12-04 02:23 → 03:52（北京时间）
- **快照**：master 在本轮期间持续前进（10+ 个代理并行提交），故给两个快照：
| 快照 | 提交 | 用途 |
| --- | --- | --- |
| **A** | `21f5207c`（*互通终验：make e2e-interop 三条全绿*） | 任务开始时的 HEAD，**8 条门槛全部跑完** |
| **C** | `92605cd4`（*apps 三包能力复核：4 处桌面真实缺口修复*，比 A 前进 12 个提交） | 收尾时对 4 个失败项做的最小复检（§0.1） |
- **验证方式**：**干净 git worktree**（`/root/.cache/zk-rel2` ← A，`/root/.cache/zk-rel5` ← C，只含提交内容，`git status` 全程 0 行）。未改动任何产品代码或测试；本文件是唯一产出。
- **一句话结论**：快照 A **不可发布，需修 4 项**；其中 **F1（取消语义回归）在快照 C 已修复**，故**当前 HEAD 需修 3 项**（1 项产品数据竞争 + 2 项门槛/测试自身的竞态与放大因素），另有 3 份 docs 生成物仍与提交内容不一致、1 条门槛命令不可独立运行。

## 0. 结论总览

| # | 门槛 | 结果 | 耗时 | 证据 |
| --- | --- | --- | --- | --- |
| 1 | `gofmt -l apps packages internal third_party tools cmd` | ✅ 0 文件 | 1.7s | 无输出 |
| 2a | `go vet -tags gtk3 ./...` | ✅ | 87s | 退出 0 |
| 2b | `CGO_ENABLED=0 go vet -tags purego ./...` | ✅ | 85s | 退出 0 |
| 2c | `GOOS=windows go vet -tags purego ./...` | ✅ | 78s | 退出 0 |
| 2d | `GOOS=darwin go vet -tags purego ./...` | ✅ | 82s | 退出 0 |
| 3 | `CGO_ENABLED=0 go test -tags purego -count=1 -p 1 ./...` | ❌ **297 ok / 2 FAIL / 20 无测试** | **3129s（52m09s）** | §1 |
| 4 | `CGO_ENABLED=1 go test -tags purego -race -count=1 -p 1`（热点 19 包） | ❌ **18 ok / 1 FAIL / 1 DATA RACE** | 602s（10m02s） | §2 |
| 5a | `go run ./tools/dshinv` | ⚠️ 退出 0，但**重写 `docs/PARITY.md`（3 行 LOC 列）** | 3s | §3.1 |
| 5a' | `go run ./tools/dshinv -check` | ✅ `parity: ok（444 包；偏差 1570 条，行内 0）` | 1s | 不校验 LOC 列 |
| 5b | `go run ./tools/wireaudit` | ✅ 拦截 0 / 提示 2 / 仅 Go 0 | 4s | 但**重写 `docs/WIRE-AUDIT.md`（14 处行号）** §3.2 |
| 5c | `go run ./tools/capaudit` | ⚠️ **裸跑失败**（需 `-dsh`/`$DSH`）；带 `$DSH` 通过：`门槛面缺口 0 包` | 4s | 且**重写 `docs/CAPABILITY-AUDIT.md`**、输出顺序不稳定 §3.3 |
| 6a | `make build` | ✅ | 16s | `bin/zeokeel` 79,831,164 B（`CGO_ENABLED=0 -tags purego`） |
| 6b | `make -n package-linux` | ✅ | <1s | 81 行动作 |
| 6c | `make -n package-cross` | ✅ | <1s | 41 行动作 |
| 7a | `make e2e-boot` ×3 | ✅ 3/3 | 39s / 24s / 30s | 三次 `body mismatches: []` |
| 7b | `make e2e-journey` | ✅ | 41s | first-run **60 项全绿** + chat **43 项全绿** |
| 7c | `make e2e-capabilities` | ✅ | 43s | `110 PASS / 0 FAIL / 1 KNOWN_GAP`（gap 25 = DSH 产品面本无 `session/delete`，按设计） |
| 7d | `make e2e-interop` | ✅ | ~62s | `interop: 3/3 checks green`（13 条 PASS，zstd 双向 + 明文双向 + 两种 encodingMismatch 文案逐字一致） |
| 8 | `git status --porcelain`（worktree 内） | ✅ 0 行 | — | 生成物改动已 `git checkout --` 还原 |

**判定（快照 A `21f5207c`）：需修 4 项（F1–F4），文档生成物不一致 3 项（F5），门槛脚本可用性 1 项（F6）。
判定（快照 C `92605cd4`，收尾复检）：F1 已修 → **只剩 F3、F4 两项阻塞**，F5/F6 仍在（见 §0.1）。**

## 0.1 快照 C（`92605cd4`）最小复检：F1 已修，F3/F4/F5 仍在

| 项 | 快照 A `21f5207c` | 快照 C `92605cd4` | 结论 |
| --- | --- | --- | --- |
| F1 `workflow-ptc` 取消语义 | ❌ 必失败（1/1） | ✅ **PASS（0.070s）** | 已在 A→C 的 12 个提交里修好（`71017f74` *subagent 与 tool-subagent 升 done* 一带） |
| F5-a `dshinv` 重生成 `docs/PARITY.md` | ⚠️ 3 行 LOC 差 | ⚠️ **8 行 LOC 差**（更差） | 仍在；`e828fb26 docs: PARITY 重生成` 依旧是脏树生成的 |
| F3 `subprocess-local` scope 复探 | ❌ 单跑 1/3、`-count=30` 1 败 | ❌ `-count=20` **3 败（15%）** | 仍在，且更频繁 |
| F4 `mcp-manager` DATA RACE | ❌ 1 次 | ❌ `-race -count=10` **1 次** | 仍在 |
| F2 失败路径放大成 30 分钟挂死 | ❌ 实测 | ⚠️ 未触发（F1 已绿，但"fatal → provider 不放行 → `Manager.Drain` 无界等待"的**潜在**结构还在） | 建议仍修 |

由此：**当前 HEAD 的阻塞项为 F3、F4（+ 建议修 F2），F5/F6 是"重跑门槛必产生 diff"的流程问题。**

## 1. 门槛 3（全量串行 purego 测试）：2 个 FAIL

统计：318 个包 → **297 ok / 2 FAIL / 20 无测试文件**，总耗时 3129s（本轮机器 4 核，同期 `/data/zeokeel` 有 10+ 个代理并发跑 `go test`/`go vet`，load 2.9→15+，故比第一轮的 25–28 分钟更慢）。

### F1（**产品缺陷 · 确定性** · 快照 C 已修）`packages/workflow/workflow-ptc`：取消没有 abort 待发布的外部启动

```
--- FAIL: TestCancellationWaitsForALateProviderPublication
    host_lifecycle_spec_test.go:654: the pending start's signal did not abort
panic: test timed out after 30m0s
FAIL	github.com/zeokeel/zeokeel/packages/workflow/workflow-ptc	1800.279s
```

- 断言位置 `host_lifecycle_spec_test.go:649-655`：`run.Cancel("cancel pending startup")` 之后要求 `request.Signal.Err() != nil`（DSH 语义：取消必须传播到 pending 的外部 provider 启动），实际 `Err() == nil`。
- **确定性**：单测单独跑 **1/1 必失败**（`-count=3 -timeout=90s` 首轮即挂）。
- **回归定位（bisect）**：`0390a68f` PASS（0.06s）→ 其下游 `0199…`；实测 `d817c198`（父提交）**PASS**、`0d7c89f4`（*subagent/subagent 补 33 函数：external-activation 11 + external-lifecycle 7 + out-of-process 9*）**FAIL**。即 **`0d7c89f4` 引入的回归**（`packages/subagent/subagent` 的 external start 取消路径）。
- 该包其余 36 个用例全绿（`-skip TestCancellationWaitsForALateProviderPublication` → ok 1.6s），故这是单点回归。

### F2（**门槛放大因素 · 测试设计 + 无上限等待**）同一用例失败后把整包拖进 30 分钟挂死

goroutine dump（关键 3 条）：

```
goroutine 145 [chan receive, 30 minutes]:
  subagent.(*Manager).beginDrain.func1()  packages/subagent/subagent/manager.go:368
  …← kernel.DisposeAll ← workflow-ptc_test.mountSpec.func2 (host_spec_support_test.go:62)
  …← testing.(*common).runCleanup ← …Fatal (host_lifecycle_spec_test.go:654 的 t.Fatal)
goroutine 147 [chan receive, 30 minutes]:
  workflow-ptc_test.(*latePublicationProvider).Start  host_lifecycle_spec_test.go:610  (<-p.release)
```

- 机制：用例在 `t.Fatal` 处提前退出 → `close(provider.release)` 永不执行 → provider 的 `Start` 永久阻塞 → `t.Cleanup` 里 `ctx.DisposeAll()` → subagent `Manager.Drain` 等这个子任务，**无超时** → 整个包 30 分钟后才被 `-timeout` 打死。
- 后果：单点功能失败被放大成"一个包 30 分钟"，并直接掩盖了同包其余用例的结论。
- 分类：**测试自身 bug**（fatal 路径未释放夹具），叠加产品侧 `Manager.Drain` 无界等待的健壮性问题（可考虑有上限的 drain，与 RACE-SWEEP-2 发现 9 的擦除器超时同类）。

### F3（**测试/环境相关竞态 · 非确定性**）`packages/subprocess/subprocess-local`：scope 复探判定取样过早

```
--- FAIL: TestScopeReprobesAfterALaunchThatNeverStarted (0.20s)
    linux_scope_e2e_test.go:231: decision after the failed launch
      &{Kind:scope Reason:manager-confirmed LiteralArgv:[--expand-environment=no] Generation:1 Probe:}
```

- 期望第二次 Spawn 后 `scopeDecision()` 为 `Generation:2 / Probe:scope-not-started`，实际读到**上一次**（Gen 1、manager-confirmed、Probe 空）的判定。
- 频度：单跑 3 次 **1 败**；`-count=30` 单测 **1 败**；整包 `-count=3` 全绿。属"用 `scopeDecision()` 当同步点"一类（`linux_scope_selector.go:133-140` 的 `manager-confirmed` 复用路径 vs `ScopeNotStarted` 置 unprobed 的次序）。
- 分类：**测试竞态**（真实 systemd user scope 下的可见性），未能证明产品行为错误；需专项复核 `ScopeNotStarted` 与 `Select` 的次序或改用轮询断言。

## 2. 门槛 4（race 热点 19 包）：1 个真 DATA RACE

`-race -count=1 -p 1`，602s，**18 ok / 1 FAIL**，race 报告 **1 次**。

### F4（**产品缺陷 · 真实 DATA RACE**）`packages/mcp/mcp-client`：`stdioTransport.onClose` 无同步

```
WARNING: DATA RACE
Write at 0x00c00025c6a8 by goroutine 126:
  mcp-client.(*stdioTransport).OnClose()      transport_stdio.go:287   ← t.onClose = observer
  ← Client.Connect (jsonrpc.go:257) ← McpGeneration.Connect.func2 (generation.go:77)
Previous read at 0x00c00025c6a8 by goroutine 127:
  mcp-client.(*stdioTransport).emitClose.1()  transport_stdio.go:271   ← if observer := t.onClose
  ← sync.(*Once).doSlow ← McpGeneration.Close.func1 (generation.go:221)
FAIL: TestRemoteMethods
FAIL	github.com/zeokeel/zeokeel/packages/mcp/mcp-manager	0.521s
```

- `stdioTransport.onClose`（同型还有 `receiver`/`onError`）是**裸字段**：`OnClose` 写入与 `emitClose`（`sync.Once` 内）读取无任何 happens-before，场景真实——**连接建立与 dispose/关闭并发**（`supervisor.dispose → closeRecord → McpGeneration.Close`）。
- 复现率：`mcp-manager -race -count=10` → **1 次 RACE**（约 10%）；`mcp-client` 自身用例 `-race -count=5` 未触发（说明只有 manager 侧的交错能碰到）。第一轮两次抽检（含 RACE-SWEEP 的 `-count=2`）没有抓到，属低频。
- 归属与新旧：`transport_stdio.go` 自阶段 1（`da51c989`）未改动 → **不是新回归，是长期存在的产品竞态**，需要修（`onClose` 用锁或 `atomic.Value`/once 化）。

其余 18 包 `ok`，含 `session-persistence-sqlite`（第一轮的 golden 绝对路径问题已修，可移植）、`schedule`、`credentials-local`、`lsp-stdio` 等第一轮的抖动包本轮全部干净。

## 3. docs 生成物与提交内容不一致（"提交内容与 golden/生成物不一致"单列）

### F5-a `docs/PARITY.md`：Go 行数列是"脏工作区"里生成的

在干净 worktree 上 `go run ./tools/dshinv` 会重写 3 处 LOC：

| 包 | 提交值 | 干净树实际值 |
| --- | ---: | ---: |
| `apps/desktop` | 5673 | **5667** |
| `packages/core/agent-loop` | 3338 | **3297** |
| `third_party/loader` | 4621 | **4619** |

- 证据：`agent-loop` 提交值 **3338 恰好等于 `/data/zeokeel` 主工作区（含未提交改动）当前行数**——说明 `1546a39e`（*docs: PARITY 重生成*）是在共享脏工作区里生成的，与它自己提交的源码不对应。
- 影响：`dshinv -check` **只校验结构 parity，不校验 LOC 列**，所以门槛不报错；但"重跑门槛必产生 diff"，任何按 `git status 干净` 收尾的流程都会被它绊到。

### F5-b `docs/WIRE-AUDIT.md`：14 处 Go 行号整体偏 1

`wireaudit` 重写后 `14 insertions / 14 deletions`，全部是 Go 证据行号 `index.go:203→204` 一类（`session-controller/index.go` 后来被改动过，报告没重生成）。审计结论（拦截 0 / 提示 2）不变。

### F5-c `docs/CAPABILITY-AUDIT.md`：状态过期 + **生成顺序不稳定**

重写后 6 行变化，其中两类问题：

1. **实质过期**：`packages/sdk/server` 由 `（部分）` 变 `（已移植）`——`d817c198` 已升 done，审计报告没重生成。
2. **工具 bug（顺序不确定）**：`无法判定（DSH）` 的条目列表每次运行**顺序都变**（`:47` 与 `:49` 互换、`:58/:60/:62` 换序），疑似对 map 遍历直接输出。这使该文件**无论源码是否改动，每次重跑都 diff**。

### F6 `go run ./tools/capaudit` 不能裸跑

```
capaudit: 需要 -dsh 或 $DSH 指向 DSH 源码检出
exit status 2
```

任务书/门槛清单里写的是裸命令；实际需 `DSH=/root/.cache/zeokeel-scratch/src/dsh`（HANDOFF §A 有定义）。带上后通过：`DSH 444 包 / Go 295 包；配对 295；门槛面有缺口 0 包`。属**门槛脚本/文档 bug**（应在 README/门槛清单里写全命令，或在缺少 `$DSH` 时给出跳过语义）。此外它没有 `-check` 模式，只能"写文件"，与 §4「门槛不得产生 diff」的精神冲突。

## 4. 与第一轮（2026-12-03）的对比

第一轮的 5 项阻塞**全部已修并本轮验证通过**：

| 第一轮问题 | 本轮结论 |
| --- | --- |
| `apps/cli` config-schema golden 与提交内容不一致（3 行 → 2 行） | ✅ 已修（`962bd5f0`）；`apps/cli` 整包 **ok 55.5s** |
| `session-persistence-sqlite` golden 内嵌 `/data/zeokeel` 绝对路径 | ✅ 已修（`4e4be933`）；race 轮通过，干净 worktree 也通过 |
| `test-support/session-snapshot` 缺 3 个 fixture | ✅ 已入库（`962bd5f0`）；通过 |
| `e2e-chat` 断言 19 一次性取样 | ✅ 已改轮询（`4e4be933`）；chat 43/43 全绿 |
| `e2e-boot` `web.revision` 抖动 | ✅ 已修（`eb49630d`）；本轮 **3/3** `body mismatches: []` |
| `lsp-stdio` / `credentials-local` / `schedule` 竞态 | ✅ 本轮 race 与全量均干净 |

新增的 4 项（F1–F4）都是 **`0390a68f` 之后**才出现的：F1 明确由 `0d7c89f4` 引入（**快照 C `92605cd4` 已修，见 §0.1**）；F4 是长期存在但本轮首次抓到；F3 首次在本门槛中暴露。

## 5. 环境与方法

```bash
export HOME=/data/zeokeel/.local/home GOTMPDIR=/root/.cache/zeokeel-tmp \
       TMPDIR=/root/.cache/zeokeel-tmp GOCACHE=/data/zeokeel/.gocache
git -C /data/zeokeel worktree add /root/.cache/zk-rel2 21f5207c
cp -a /data/zeokeel/frontend/node_modules /root/.cache/zk-rel2/frontend/   # 818 MB，gitignore 的构建输入
cp -a /data/zeokeel/frontend/dist/.       /root/.cache/zk-rel2/frontend/dist/
cd /root/.cache/zk-rel2
```

- Go 1.27.4 / gcc 14.2 / **4 核 11 GB**；整轮与 `/data/zeokeel` 上 10+ 个代理并发（load 2.9→15+）。
- **e2e 本轮改在 worktree 里跑**（任务书建议在主工作区跑，理由是 `.local/bin` 与 `node_modules`）：`node_modules` 已按上法拷入；playwright 在 `/root/.cache/zeokeel-scratch/pw`（与仓库无关，两处都可用）；`.local/bin/zeokeel` 只是 `journey-first-run.mjs` 的**缺省值**，Makefile 显式传 `ZEOKEEL_BIN=$(BIN)/zeokeel`，实测不需要 `.local/bin`。改在 worktree 跑的好处是**这批 e2e 验证的是提交内容而不是主工作区的未提交改动**（主工作区当时有 9 个文件被其他代理改动）。
- 原始日志：`/root/.cache/zk-gates2/`（`0*-*.log`、`repro-*.log`、`05*-*.diff`）。

## 6. 建议（按优先级）

1. ~~**修 F1**~~ ✅ **已在快照 C `92605cd4` 修复并复检通过**（`0d7c89f4` 让 `packages/subagent/subagent` 的外部启动不再把取消信号传给 pending 的 `ResolvedStartRequest.Signal`；`d817c198` 绿、`0d7c89f4` 红、`92605cd4` 又绿，回归链完整）。
2. **修 F4（当前阻塞）**：`mcp-client/transport_stdio.go` 的 `onClose`/`receiver`/`onError` 改为加锁或 once 化的原子发布；补一条"Connect 与 Close 并发"的 `-race` 回归。
3. **修 F2（建议）**：`workflow-ptc` 用例在 `t.Fatal` 前 `close(provider.release)`（或 `t.Cleanup` 里兜底），并给 `Manager.Drain` 加有上限等待——否则任何一条该包用例失败都会变成 30 分钟挂死。
4. **修 F3（当前阻塞）**：`TestScopeReprobesAfterALaunchThatNeverStarted` 改为有界轮询 `scopeDecision()`（或钉死 `ScopeNotStarted`→`Select` 的次序），断言不放宽。
5. **修 F5/F6（不阻塞但必须修，否则"重跑门槛必 diff"）**：① 提交前在**干净树**上重跑 `dshinv` / `wireaudit` / `capaudit` 并提交生成物；② 给 `capaudit` 的"无法判定"输出排序（去掉 map 遍历顺序）；③ 门槛清单把 `capaudit` 的命令补全为 `DSH=… go run ./tools/capaudit`。
6. 发布前建议重跑顺序（全部在干净 worktree）：`gofmt → vet×4 → 全量 purego 串行 → race 19 包 → dshinv -check → wireaudit → build → e2e-boot×3 → e2e-journey → e2e-capabilities → e2e-interop`，结束后 `git status` 必须 0 行。
7. 版本侧不变：HEAD 无 tag，`make version` 仍为 `0.1.0-dev`（`ProductVersion=0.1.0`）；真正发版需先定版本 + tag（`docs/RELEASE.md` §3）。

## 7. 复现命令（本轮全部命令）

```bash
export HOME=/data/zeokeel/.local/home GOTMPDIR=/root/.cache/zeokeel-tmp \
       TMPDIR=$GOTMPDIR GOCACHE=/data/zeokeel/.gocache
git -C /data/zeokeel worktree add /root/.cache/zk-rel2 21f5207c && cd /root/.cache/zk-rel2
cp -a /data/zeokeel/frontend/node_modules frontend/
cp -a /data/zeokeel/frontend/dist/. frontend/dist/

gofmt -l apps packages internal third_party tools cmd
go vet -tags gtk3 ./...
CGO_ENABLED=0 go vet -tags purego ./...
GOOS=windows CGO_ENABLED=0 go vet -tags purego ./... && GOOS=darwin CGO_ENABLED=0 go vet -tags purego ./...
CGO_ENABLED=0 go test -tags purego -count=1 -p 1 -timeout=30m ./...
CGO_ENABLED=1 go test -tags purego -race -count=1 -p 1 -timeout=30m \
  ./packages/core/session ./packages/core/agent-loop ./packages/core/agent ./packages/api/gateway \
  ./packages/api/session-controller ./packages/session/session-projection ./packages/session/session-projection-cache \
  ./packages/session/session-persistence-jsonl ./packages/session/session-persistence-sqlite \
  ./packages/mcp/mcp-client ./packages/mcp/mcp-manager ./packages/subprocess/subprocess-local \
  ./packages/terminal/terminal-bash ./packages/schedule/schedule ./packages/subagent/subagent \
  ./packages/llm/token-meter ./packages/compaction/compaction-basic ./packages/boot/app-boot \
  ./packages/client/remote-connection
go run ./tools/dshinv && go run ./tools/dshinv -check && go run ./tools/wireaudit
DSH=/root/.cache/zeokeel-scratch/src/dsh go run ./tools/capaudit
make build && make -n package-linux && make -n package-cross
make e2e-boot && make e2e-boot && make e2e-boot
make e2e-journey && make e2e-capabilities && make e2e-interop
git status --porcelain        # 生成物改动需 git checkout -- 还原
```

复现 F1 / F3 / F4 的最小命令：

```bash
# F1：确定性失败（1/1），失败后整包挂 30 分钟，务必带短 -timeout
go test -tags purego -count=1 -timeout=90s -run '^TestCancellationWaitsForALateProviderPublication$' ./packages/workflow/workflow-ptc/
#   bisect：d817c198 PASS / 0d7c89f4 FAIL
# F3：约 1/30
go test -tags purego -count=30 -timeout=300s -run '^TestScopeReprobesAfterALaunchThatNeverStarted$' ./packages/subprocess/subprocess-local/
# F4：约 1/10
CGO_ENABLED=1 go test -tags purego -race -count=10 -timeout=300s ./packages/mcp/mcp-manager/
```

---

## 附录 A：第一轮报告（2026-12-03）摘要

第一轮验证了快照 A `8da9b0c4` 与 B `87444951`，结论"不可发布"，5 项需修：`apps/cli` config-schema golden 与提交不一致、`session-persistence-sqlite` golden 内嵌绝对路径、`session-snapshot` 缺 fixture、`e2e-chat` 断言 19 取样过早、`lsp-stdio` 写-退出赛跑。**这 5 项本轮全部验证通过**（见 §4）。完整原文见 `git show 21f5207c:docs/RELEASE-READINESS.md`（本轮提交前的版本）。
