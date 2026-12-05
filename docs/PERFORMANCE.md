# ZeoKeel 性能基线

这份文档给 `master` 上的 ZeoKeel 定一组**可复跑的**性能数字：冷启动、首屏、内存、
会话读写与搜索、单轮对话、构建产物，以及与已发布 DSH（node）的同项对照。全部数字由
`tools/perf/baseline.sh` 一把跑出（脚本 + JSON + 表），不是手抄的估算。

- 被测版本：`master` @ **56c2a1f2**（干净工作树，`CGO_ENABLED=0 go build -tags purego`）
- 测量时刻：2026-12-04 03:2x（UTC+8）
- 一键复跑：`bash tools/perf/baseline.sh`（产物落在 `.local/perf/<UTC 时间戳>/`，含 `results.json`）
- 本文数字的机器可读原件：`docs/perf-baseline-2026-12-04.json`（run5 的 `results.json` 原样拷贝，
  含每轮样本、每个阶段的 loadavg、完整统计）

> **先说一句最要紧的**：本机在同一时间段还跑着别的编译/测试（loadavg 3.8–31，见每节的
> 负载记录）。墙钟时间因此整体偏高且抖动大；文档给了**每个数字的负载**，并把「宿主实际
> 烧掉的 CPU 时间」一起量了——那个不受并发影响，是更可比的口径。要一个干净的参考值，
> 请在空载机器上重跑本脚本。

## 1. 结论速览

| 项 | 中位 | p90 | 说明 |
| --- | --- | --- | --- |
| 冷启动到可交互（Go，空 HOME） | **2.42 s** | 2.81 s | 打印 URL 2.40 s，登录 + `/api` 可用只多 ~20 ms |
| 冷启动到可交互（已发布 DSH，node） | 2.51 s | 3.43 s | 页缓存冷时会到 10 s+（见 §6） |
| 首屏 HTTP 请求 / 明文响应体 | **33 个 / 10.72 MiB** | — | JS 占 10.54 MiB（4 个请求），ws 下行 40.3 KiB |
| 空闲 RSS（空 HOME，n=10） | **102.4 MiB** | 121.6 MiB | Go 堆 + 内嵌前端资源；峰值 VmHWM 中位 113.9 MiB |
| 打开 1003 条事件的会话后 RSS | 122.0 MiB | — | 同进程 118.1 → 122.0（+3.9 MiB），峰值 122.6 → 127.3 |
| `session/list`（1003 条事件库） | 5.4 ms | 10.0 ms | 响应 2.1 KiB |
| `session/events`（整段 1003 条） | 21.6 ms | 37.3 ms | 响应 335 KiB |
| `session/search`（暖） | 9.2 ms | 11.4 ms | 首次搜索 137 ms（含派生索引建库） |
| 单轮对话 用户发出 → `turn/end`（假模型） | **35.0 ms** | 42.1 ms | 其中宿主自身 CPU 15.9 ms；不含模型耗时 |
| `make build`（GOCACHE 热，删产物重跑） | **3.0 s** | — | 并发编译时观测到 15 s |
| `bin/zeokeel` | **76.1 MiB** | — | `-s -w -buildid=` 之后 |

## 2. 环境

| 项 | 值 |
| --- | --- |
| CPU | Intel(R) N150（4 核，无 HT，低功耗桌面级） |
| 内存 | 11.4 GiB（`MemTotal` 11 996 608 kB） |
| OS / 内核 | Debian GNU/Linux 13 (trixie) / Linux 6.12.95+deb13-amd64 |
| go / node | go1.27.4 / v24.16.0 |
| 构建参数 | `CGO_ENABLED=0 go build -tags purego -trimpath -buildvcs=false -ldflags "-s -w -buildid="` |
| 网络 | 全程不访问外网；模型往返由进程内假 Messages 端点承担 |
| 磁盘 | 会话库在 scratch 目录（本文那次是 `/root/.cache/zeokeel-perf/run5/session/home`） |
| 负载 | 各阶段 loadavg 已写进对应 JSON（本机当时还在跑别的 `go test`） |

## 3. 口径

- **median / p90**：median 是排序中位数；p90 用 nearest-rank（n=10 时即第 9 个值），
  和 Prometheus/`histogram_quantile` 的中位数口径一致，不做插值。
- **冷启动**：每一轮都用**全新的空 HOME**（`ZEOKEEL_HOME`/`DSH_HOME` 指过去），
  `--port 0` 由系统分配端口，宿主打印带令牌的 URL 后，客户端做一次真实令牌登录
  （303 + cookie），再发一条真实一元调用 `session/list` —— 这三件事都成功才算「可交互」。
  分别记 `urlMs`（打印 URL）、`apiMs`（可交互）、`loginMs`。
- **CPU 时间**：读 `/proc/<pid>/task/*/schedstat` 按线程求和（Go 的工作线程不在组长线程上，
  只看 `/proc/<pid>/stat` 会得到接近 0 的假象）。这个数与并发负载无关，是「宿主真的算了多少」。
- **RSS**：在 3 s 窗口里每 250 ms 采一次 `/proc/<pid>/status`，报窗口中位数（稳态）与
  `VmHWM`（进程峰值，不会回落）。宿主带子进程时按进程树求和。
- **单轮对话**：假模型（`tools/e2e/messages-mock.mjs`）固定脚本、零 chunk 延迟，只回一段
  文本且 `end_turn`；计时从 `session/prompt` 请求发出算到 `session/follow` 流上收到
  `turn/end`。第 1 轮（会触发标题生成）当预热，不计入样本。
- **首屏字节**：`tools/dshrecord` 记录的**明文**响应体（它替浏览器删掉了 `Accept-Encoding`，
  好让轨迹可读）。真实浏览器会协商 gzip/br，线上字节比这个数小。
- **可重复性**：假模型固定、端口固定为 0、每个宿主独立 HOME/TMPDIR；唯一不可控的是机器负载，
  所以每个阶段都把负载写进 JSON。

## 4. 怎么跑

```bash
bash tools/perf/baseline.sh                          # 默认 10 次冷启动、1000 条事件的会话
bash tools/perf/baseline.sh --runs 5 --turns 5        # 更快的一次
bash tools/perf/baseline.sh --skip-build --skip-dsh --skip-browser   # 改脚本时快速回归
bash tools/perf/baseline.sh --repo /path/to/clean/worktree           # 对确定的 rev 测
```

参数：`--runs`（每项重复次数）、`--events`（会话事件数目标）、`--turns`（单轮测量轮数）、
`--out`（产物目录）、`--bin`（用现成二进制）、`--repo`（`make build` 与 `bin/zeokeel`
所在目录，用来对干净工作树测量）。跳过开关：`--skip-build`、`--skip-dsh`、
`--skip-browser`、`--skip-querybench`。

环境变量沿用本机约定（脚本里有同样的缺省，调用方显式设过就优先）：

```bash
export HOME=/data/zeokeel/.local/home GOTMPDIR=/root/.cache/zeokeel-tmp \
       TMPDIR=/root/.cache/zeokeel-tmp GOCACHE=/data/zeokeel/.gocache CGO_ENABLED=0
```

产物（`--out` 目录）：

| 文件 | 内容 |
| --- | --- |
| `facts.json` | 环境事实（CPU/内存/OS/go/node/git/负载） |
| `build.json` / `build.log` | 二进制字节数与 `make build` 耗时 |
| `cold-zk.json` / `cold-dsh.json` | 两个宿主的冷启动样本（10 次逐轮） |
| `session.json` | 1003 条事件的会话、单轮延迟、打开前后 RSS |
| `rpc.json` | `session/list`、`session/events`、`session/search` 的冷/暖样本 |
| `probe.json` | 默认 profile 下 `session/search` 的回答（内容搜索默认关闭的证据） |
| `query.json` | 进程内 `sessionQuery` 引擎耗时 |
| `firstscreen.json` | 首屏请求数/字节（来自 `tools/e2e/boot-trace.sh` 的轨迹） |
| `results.json` | 以上全部合并 |
| `*/trace.ndjson`、`boot-trace/boot.png` | 首屏轨迹原件与截图（可复核） |

工具分工（都在 `tools/perf/`）：

- `baseline.sh` — 编排，写 `facts.json`/`build.json`，调下面四个，最后汇总。
- `measure.mjs` — node 测量端，三个子命令：`cold`（冷启动 ×N）、`session`（造会话 +
  单轮 + RSS）、`rpc`（RPC 冷/暖），另有 `probe`（默认 profile 的搜索行为）。
- `querybench/main.go` — 在进程内 mount 一套与宿主相同的
  `session + 投影 + jsonl 持久化 + sqlite 派生索引`，直接量 `ctx.sessionQuery` 的方法。
- `firstscreen.py` — 把 `boot-trace.sh` 的 `trace.ndjson` 压成请求数/字节/帧数。
- `report.py` — 合并 + 排版，输出 `results.json` 与本文引用的表。

## 5. 结果

以下均取自 **run5**（本机负载最轻的一次：冷启动阶段 loadavg 6.8 → 6.2，会话阶段 3.8 → 5.0，
RPC 阶段 5.4 → 5.6）。其它几次复跑见 §6。

### 5.1 冷启动到可交互（空 HOME，n=10）

| 宿主 | 打印 URL 中位 | 打印 URL p90 | 可交互 中位 | 可交互 p90 | 宿主 CPU 中位 | 空闲 RSS 中位 | 空闲 RSS p90 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| ZeoKeel（Go，单二进制） | 2404 ms | 2796 ms | **2422 ms** | 2812 ms | 3504 ms | **102.4 MiB** | 121.6 MiB |
| 已发布 DSH（node） | 2268 ms | 3127 ms | 2508 ms | 3425 ms | 3341 ms | 313.6 MiB | 314.7 MiB |

逐轮样本（`urlMs / apiMs`，ms）：

```
ZeoKeel  1952/2028  1785/1805  2404/2422  2414/2427  2796/2812
         2671/2691  2388/2403  2710/2725  3172/3212  2228/2238
DSH      3127/3425  2352/2568  2370/2604  2201/2501  8143/9712
         2268/2508  2327/2558  2199/2457  2177/2399  2254/2468
```

读法：登录 + 第一条真实 `/api` 调用只比打印 URL 多 10–20 ms（个别轮 40–76 ms），也就是说
成本全在「打印 URL 之前」——profile 组合、服务图装配、39 MiB 内嵌前端产物装载那一段
（本脚本没有分段计时，要细分得把 boot 的 span 打出来）。DSH 的 8.1 s 那一次是本机
页缓存/调度最差的一轮（同一二进制前一轮是 2.2 s），说明**这项指标的尾部比中位更重要**。

### 5.2 首屏（空 HOME，真实 Chromium + `tools/dshrecord` 反代录制）

| 项 | 值 |
| --- | --- |
| HTTP 请求 | 33 个（1×303 令牌登录 + 32×200） |
| 明文响应体合计 | **10.72 MiB**（11 243 099 B） |
| 其中 JS | 10.54 MiB / 4 个请求（7.91 MiB + 2.39 MiB 的 `/plugins/` 批次 + 0.71 MiB `index.js` + 39 KiB） |
| 其中 HTML + CSS | 46.9 KiB + 4.2 KiB |
| 其中 JSON（宿主 `/api/*`） | 26 个请求 / 133.7 KiB（`settings/describe` 各 58 KiB ×2 最大） |
| WebSocket | 1 条连接；上行 8 帧 / 940 B，下行 8 帧 / **39.4 KiB** |
| 时间线 | 首条请求 → ws 打开 3.19 s → 最后活动 12.44 s（末尾是 `drive.mjs` 故意等的稳定窗口，不是耗时） |

最大的四个响应：`/plugins/` 7 911 884 B、`/plugins/` 2 394 416 B、`/assets/index-*.js` 709 548 B、
`/api/settings/describe` 59 270 B。首屏的成本几乎全在这 4 个 JS 批次（10.54 MiB 明文）上；
要压首屏，先看这两条 `/plugins/` 批次能不能按需加载或换成压缩产物。

### 5.3 内存（RSS）

| 状态 | RSS 中位 | 宿主峰值 VmHWM | 备注 |
| --- | --- | --- | --- |
| 空闲（冷启动落定后，空 HOME，n=10） | 102.4 MiB | 113.9 MiB（中位）/ 125.7 MiB（最大） | 与启动时的堆增长有关 |
| 空闲（单进程，登录 + 一次 `list` 之后，仍是空 HOME） | 118.1 MiB | 122.6 MiB | 与上一行差 15 MiB 是进程间差异（10 次 vs 1 次），不是会话带来的 |
| 打开 **1003 条事件** 的会话后 | 122.0 MiB | 127.3 MiB | 中位 +3.9 MiB，峰值 +4.7 MiB |

会话本身不贵：1003 条事件的 zstd 日志是 **130 KiB**，整段读出成 JSON 是 **335 KiB**；
进程常驻大约 100–120 MiB 是宿主基座（内嵌前端 + profile + 服务图），与一个会话多大基本无关。
注意 Go 的 RSS 会随 GC 时机上下摆 10% 量级，**峰值 VmHWM 比瞬时 VmRSS 稳定**，看增长用峰值。

### 5.4 1003 条事件会话上的 RPC（`--events 1000` 造出来的库，n=10 暖调用）

| RPC | 冷（本进程首次） | 暖 中位 | 暖 p90 | 响应体 |
| --- | --- | --- | --- | --- |
| `session/list` | 4.6 ms | **5.4 ms** | 10.0 ms | 2.1 KiB |
| `session/events`（`maxMessages=5000`，整段 1003 条） | 45.9 ms | **21.6 ms** | 37.3 ms | 335 KiB |
| `session/search`（会话内容检索） | 136.9 ms | **9.2 ms** | 11.4 ms | 288 B |

- 冷/暖差最大的两项是 `events`（首次要把 jsonl 日志解析 + 校验一遍）和 `search`
  （首次要建派生索引，`openAt=first-search`）。列表本身很便宜：元数据只读日志里的折叠块。
- **默认 profile 的 `session/search` 是关闭的**（`dsh-base`/`dsh-web-app` 的 patch 层把它配成
  `openAt: never`）。`probe.json` 里的产品原文：
  `session search is disabled: this deployment configures the session-query index with openAt "never"`。
  上表的搜索数字来自 `baseline.sh` 用 `--patch` 把 `openAt` 改成 `first-search` 的实例
  （索引落到 scratch 的持久文件），也就是「部署方启用内容搜索」时的真实成本。
- 会话 fixture：1003 条事件 / 110 轮，造数据总计 5.8 s（110 轮，含每 5 轮一次的整段核对、
  每轮的标题折叠与投影；单轮不含核对的成本见 5.6）。`session/list` 的冷（4.6）与暖（5.4）
  在这里小于噪声（n=10，p90 10.0），列表本来就没有「首次要付的」大成本。

### 5.5 `sessionQuery` 引擎耗时（进程内，不经 gateway/JSON/套接字）

| 调用 | 冷（首次） | 暖 中位 | 暖 p90 |
| --- | --- | --- | --- |
| `ListSessions` | 1.5 ms | 0.08 ms | 0.15 ms |
| `ReadSession`（1003 条，含 replay 校验） | 100.9 ms | 68.4 ms | 85.5 ms |
| `ListEvents` | 26.4 ms | 23.0 ms | 34.3 ms |
| `ReadSurface` | 27.7 ms | 28.3 ms | 42.2 ms |
| `SearchSessions` | 108.0 ms（建库） | 6.1 ms | 14.6 ms |
| `SearchEvents` | 4.3 ms | 3.9 ms | 4.1 ms |

读法：`session/events` 的 21.6 ms（RPC）与进程内 `ListEvents` 的 23.0 ms 量级一致——
这条路径的成本几乎全在查询引擎里，gateway 那层（鉴权 + JSON 编解码 + 套接字）在 335 KiB
响应上只占几毫秒。反过来看 `session/list`：引擎侧 `ListSessions` 只要 0.08 ms，5.4 ms 基本
就是一次 RPC 往返的固定开销——列表接口的成本不在查询上。

### 5.6 单轮对话（假模型，用户发出 → `turn/end`，n=10）

| 口径 | 中位 | p90 | 样本 |
| --- | --- | --- | --- |
| `turn/end` 全链路（干净进程，新会话） | **35.0 ms** | 42.1 ms | 25.0–45.6 ms |
| 宿主自身 CPU（同一轮） | **15.9 ms** | 30.6 ms | 14.9–33.2 ms |
| 其中 `session/prompt` 受理（HTTP 返回） | 8.0 ms | 22.3 ms | — |
| 长会话（110 轮 / 1003 事件）前 10 轮 | 19.2 ms | 33.1 ms | 同一进程、同一会话 |
| 长会话末期 10 轮 | 38.7 ms | 62.7 ms | 比前 10 轮慢约 2 倍 |

- 假模型零延迟、零 chunk 间隔，所以这 35 ms 全是宿主编排：会话事件落盘（zstd）、
  投影折叠、请求头组装（含工具 schema）、follow 流推帧。
- 长会话里继续对话会变慢（19 ms → 39 ms，2 倍）：每轮要处理的历史与投影更多。
  这是本基线里唯一随「会话长度」增长的交互指标。

### 5.7 二进制与构建

| 项 | 值 |
| --- | --- |
| `bin/zeokeel` | **79 839 356 B = 76.1 MiB**（`-s -w -buildid=`，内嵌 39 MiB 前端产物） |
| `make build`（删掉旧产物后重跑，GOCACHE 热） | **3.0 s**（同机并发编译时 15.0 s） |
| 链接方式 | 纯 Go，`CGO_ENABLED=0 -tags purego`，无 cgo 依赖 |

### 5.8 与已发布 DSH（node）的对照

同机、同一次脚本、同样的「空 HOME + 端口 0 + 令牌登录 + `/api` 探测」：

| 指标 | ZeoKeel（Go） | 已发布 DSH（node） | 差异 |
| --- | --- | --- | --- |
| 冷启动到可交互（中位 / p90） | 2.42 s / 2.81 s | 2.51 s / 3.43 s | 基本相同；DSH 尾部更重 |
| 空闲 RSS（中位） | 102.4 MiB | 313.6 MiB | DSH 约 3.1 倍 |
| 页缓存冷 + 机器忙时 | 4.3 s（run1） | 11.1 s（run1，最差单轮 46 s） | DSH 对 I/O/调度更敏感 |
| 冷启动宿主 CPU 中位 | 3.5 s | 3.3 s | 同一量级（node 一次性加载大量模块） |

结论：**稳态冷启动两者已经同级**（都是 2.4–2.5 s），ZeoKeel 的优势在内存（约 1/3）与
「单二进制、不吃 node_modules 页缓存」——本机页缓存冷、机器又忙的那一轮（run1），DSH 的
冷启动中位是 11.1 s、最差单轮 46 s，而 ZeoKeel 是 4.3 s。这不全是 node 的锅：那一轮机器
负载也在爬（10.5 → 16.9），但 DSH 对 I/O 与调度的依赖明显更强。搜索/会话这些 DSH 侧没有
等价远程调用的指标不做对比。

## 6. 会随负载抖动的指标（同一套脚本的 5 次复跑）

本机在同一时段跑着别人的 `go test ./...`、race 抽样与打包，loadavg 3.8–31 不等。这是同一套
脚本连续 5 次的结果（单位 ms，取各自的中位）：

| 次 | 冷启动阶段 loadavg（起→止） | 冷启动 中位 | DSH 冷启动 中位 | 单轮 墙钟 中位 | `events` 暖 中位 | `search` 暖 中位 | 首搜 中位 | `make build` |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| run1 | 10.5 → 16.9 | 4270 | 11 147 | 77.8 | 77.2 | 37.0 | 300 | 4.5 s |
| run2 | 10.0 → 8.1 | 2433 | 2950 | —（旧口径） | 42.0 | 23.4 | 233 | 5.0 s |
| run3 | 8.8 → 18.7 | 3576 | 5488 | 78.6 | 82.6 | 42.3 | 333 | 7.5 s |
| run4 | 17.4 → 7.4 | 2847 | 5174 | 35.5 | 23.5 | 11.9 | 218 | 15.0 s |
| run5 | 6.8 → 8.5 | **2422** | **2508** | **35.0** | **21.6** | **9.2** | **137** | **3.0 s** |

按「抖不抖」把指标分三类：

1. **只抖时间、不抖大小（确定性）**：首屏请求数（33 个）、首屏明文字节（10.72 MiB）、
   会话 fixture 的事件数（1003 条）、会话日志大小（130 KiB）、二进制大小（76.1 MiB）。
   这些由代码与产物决定，5 次复跑里逐字节一样，适合做回归门槛。
2. **强依赖机器负载（墙钟）**：冷启动、单轮对话、`session/events`、`search` 暖调用、
   `make build`。负荷从 load 6 涨到 load 17，单轮从 35 ms 涨到 78 ms（2.2 倍），
   `make build` 从 3.0 s 涨到 15 s（5 倍）。**所以墙钟数字必须带负载一起看**。
   宿主自身 CPU 时间（`schedstat`，按线程求和）在同样条件下稳定在 15–17 ms/轮、
   2.0–3.5 s/启动，是更可比的量。
3. **只跟数据量有关（与负载无关）**：`sessionQuery` 的 `ReadSession` / `ListEvents` /
   `SearchSessions`（暖）随事件数线性走，1003 条时分别是 68 / 23 / 6 ms；
   首次搜索额外付一次建索引（108–333 ms，随会话数×事件数变化）。这部分要对比不同版本，
   用「每千条事件多少毫秒」比绝对值更稳。

另外两点容易误读：

- **页缓存温度**决定 DSH 冷启动在 2.2 s 与 10 s 之间跳；ZeoKeel 也会受影响（1.8 s ↔ 3.2 s），
  但幅度小得多。
- **RSS 的瞬时值**会因 GC 时机上下摆 10%（本机观测 100–128 MiB），比较用 `VmHWM` 峰值。

## 7. 已知限制与下一步

- **首屏字节是明文**：`tools/dshrecord` 会删掉 `Accept-Encoding` 以便录出可读轨迹，
  所以 10.72 MiB 是未压缩的响应体。真实浏览器拿到的是 gzip/br 之后的大小（本机未测；
  要测就得抓线上字节，不是改这个代理）。请求数（33）、JS 批次构成、ws 帧数是可信的。
- **单轮对话不含模型耗时**：假模型零延迟。真实部署下这一项由模型与服务网络主导，
  本基线只说明「宿主编排 + 落盘」的地板值是 ~35 ms（宿主 CPU ~16 ms）。
- **只测了单机单进程**：没有并发会话、没有多会话同时 follow、没有桌面壳（Wails + GTK）
  的内存与启动成本。桌面壳需要 GUI 工具链，本机不构建。
- **搜索默认关闭**：上面所有搜索数字都是在 `--patch` 打开 `openAt: first-search` 的实例上
  量的。默认部署（`openAt: never`）根本不建索引，搜索直接返回 `SESSION_QUERY_SEARCH_DISABLED`，
  内存与启动成本也就不用付。
- **负载**：本文所有墙钟都受同机并发影响（loadavg 已逐节标注）。要得到「干净机器」的绝对值，
  请在空载时重跑 `bash tools/perf/baseline.sh`；同一台机器上相对比较（改前/改后）可以直接
  用本脚本连跑两次，看 CPU 与「每千条事件毫秒数」这类负载无关的量。
- 还没做但值得补：`session/page` 的分页成本（大会话滚动）、`session/follow` 的首次快照成本
  （打开大会话时 UI 的实际等待）、并发 10/50 个会话同时 follow 的内存斜率、以及
  `--events 10000` 量级的退化曲线。