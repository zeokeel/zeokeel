# 性能本机基线（2026-12，开发机）

> **这是 "本机基线"，不是第 1.5 节的验收结论**（ADR-099）。第 1.5 节的指标以 zeokeel 单实例 8 vCPU / 16 GB、PG 同规格独立部署为前提；本次 zeokeel、PostgreSQL、压测驱动与其他开发任务挤在同一台 4 核小机器上。结果用于发现瓶颈与回退，不按核数线性外推。

## 1. 环境

| 项 | 值 |
|---|---|
| CPU | Intel N150，4 核 4 线程（无超线程），频率随负载变化 |
| 内存 | 11.4 GiB，交换 11.7 GiB（压测期间交换已用 6–9 GiB：机器上同时运行着约 30 个其他测试用 PG 容器与其他代理的 zeokeel 进程，系统负载在 3–18 之间波动） |
| 系统 | Debian 13，Linux 6.12 |
| 数据库 | `postgres:19.0` 容器（PostgreSQL 19.0），数据卷在 `/data` 下；`shared_buffers=2GB`、`effective_cache_size=6GB`、`max_connections=300`、`work_mem=16MB`、`shared_preload_libraries=pg_stat_statements`、`max_wal_size=8GB`、`checkpoint_timeout=15min`；`synchronous_commit=on`；fdatasync 约 2.3 ms |
| zeokeel | 当前工作区构建（`-tags ne`，CGO 关闭），单实例 `roles: [api, worker]`，连接池默认（runtime 16），日志 info / json；直连容器 IP（绕过 docker-proxy） |
| 压测驱动 | `test/perf/loadgen`（本机没有 k6，ADR-099），与 zeokeel 同机；`-xff`（`server.trusted_proxies: 127.0.0.1/32`） |
| 数据规模 | 50 个应用、5000 个用户、每个应用 `item` 20000 行（共 100 万行，`datagen -seed-dsn` 直接写库）；大表应用 `big01` 的 `item` 1000 万行（见第 5 节）；平台设置 `ratelimit.read_rps / write_rps = 100000` |

## 2. 命令

```sh
# 造数（7 分 2 秒；创建 5000 个用户的 argon2 哈希占大头）
ZEOKEEL_PERF_ADMIN_PASSWORD=… PGPASSWORD=… go run ./test/perf/datagen -base http://127.0.0.1:18480 -origin http://localhost:18480 \
  -apps 50 -users 5000 -rows 20000 -seed-dsn postgres://postgres@127.0.0.1:55901/zeokeel -mcp \
  -ratelimit-read 100000 -ratelimit-write 100000 -out manifest.json
# 读取 / 写入（预分配 VU = 最大 VU，避免压测中途扩容引发登录风暴；见第 4.1 节）
go run ./test/perf/loadgen -scenario read  -manifest manifest.json -rate 500 -duration 5m -vus 300 -max-vus 300 -xff -prelogin
go run ./test/perf/loadgen -scenario write -manifest manifest.json -rate 100 -duration 5m -vus 150 -max-vus 150 -xff -prelogin
# 并发在线、MCP、快照（快照在 serve 重启后立即运行；MCP 令牌有效期 10 分钟，运行前重新执行 datagen -mcp）
go run ./test/perf/loadgen -scenario concurrent -manifest manifest.json -online 500 -ramp 2m -duration 10m -xff
go run ./test/perf/loadgen -scenario mcp -manifest manifest.json -rate 300 -duration 3m
ADMIN_PASSWORD=… go run ./test/perf/loadgen -scenario snapshot -manifest manifest.json -publish-apps 5
# 启动时间（重复 3 次）
test/perf/startup.sh bin/zeokeel zeokeel.yaml http://127.0.0.1:18480/readyz 10
# 判定与入库（结果库 zeokeel_perf_results，运行 1 = 目标速率，运行 2 = 本机可达速率）
go run ./test/perf/perfresult ingest -dsn …/zeokeel_perf_results -label local-baseline -revision perf-local <结果 JSON…>
```

每个场景同时记录：zeokeel 进程 CPU / RSS 与 PG 容器 CPU / 内存（每 3 秒）、`/metrics` 前后快照、`pg_stat_statements` 前 20 条（场景开始前 `pg_stat_statements_reset()`）。原始结果在部署目录 `results/<场景>/`（不入库）。

## 3. 结果

延迟单位毫秒；"达标" 指第 1.5 节阈值（get P95 ≤ 50、query P95 ≤ 150、create / update P95 ≤ 150、失败率 < 0.1%、没有丢弃的迭代）。

| 场景 | 参数 | 实际吞吐 | 关键延迟 P95（中位数） | 失败率 | 本机达标 | 资源（zeokeel / PG CPU） |
|---|---|---|---|---|---|---|
| read（目标） | 2000 次/秒 × 5 分钟，300 VU | 819 次/秒，丢弃 35.4 万次迭代 | get 630（304）、query 632（307） | 0 | 否 | 约 1.4 核 / 2.0–2.3 核 |
| read 阶梯（各 60 秒） | 1000 / 750 / 600 次/秒 | 828 / 734 / 596 | get 612 / 554 / 87–483 | 0 | 否 | — |
| **read（本机可达）** | **500 次/秒 × 5 分钟** | **500 次/秒，无丢弃** | **get 17.2（4.8）、query 21.1（7.0）** | 0 | **是** | 0.8 核 / 1.5 核 |
| write（目标） | 300 次/秒 × 5 分钟，150 VU | 243 次/秒，丢弃 16862 次 | create 1023（497）、update 960（474） | 0 | 否 | 0.6–0.8 核 / 1.7–2.1 核 |
| write 阶梯（各 60 秒） | 200 / 150 / 100 / 50 次/秒 | 达到 | create 567 / 335 / 73 / 44 | 0 | 100 及以下是 | — |
| **write（本机可达）** | **100 次/秒 × 5 分钟** | **100 次/秒，无丢弃** | **create 65.9（21.3）、update 74.4（23.8）** | 0 | **是** | 0.6 核 / 1.3–2.0 核 |
| **concurrent** | **500 VU（2 分钟爬升 + 10 分钟），轮转 5000 用户，思考 1–5 秒** | 157 次/秒（含登录） | get 35.2、query 60.3、create 64.5、update 77.7、login 311 | 0 | **是** | 1.0–1.6 核 / 0.7–0.8 核 |
| **mcp** | **300 次/秒 × 3 分钟** | 300 次/秒 | tools/list 5.4、tools/call get 8.7、query 13.7 | 0 | **是** | 1.05 核 / 0.4 核 |
| mcp（探测 60 秒） | 600 次/秒 | 600 次/秒 | tools/list 11.6、get 20.7、query 22.9 | 0 | 是 | 1.75 核 / 0.7 核 |
| **snapshot** | 50 个应用冷启动后首次 tools/list；5 个应用发布 | — | 首次 tools/list 12.2（7.6）；发布到新快照可见 193（125） | 0 | **是**（阈值 1000 / 10000） | — |
| **startup** | 51 个应用，到 `/readyz` 200 | — | 2568 / 2587 / 2682 ms | — | **是**（≤ 10 秒） | — |
| big-table 1000 万行 | get / query 各半 + 翻页，300 次/秒 × 3 分钟 | 148 次/秒 | query 1567、get 1430（被 query 拖慢） | 0 | 否 | 0.35 核 / 2.8–3.5 核 |
| big-table 5000 万行 | 只读 get，300 次/秒 × 2 分钟 | 300 次/秒 | get 5.3（2.7） | 0 | 是 | — |
| big-table 5000 万行 | get / query 各半 + 翻页，100 次/秒 × 2 分钟 | 32 次/秒 | query 13228、get 12628 | 0 | 否 | 0.1 核 / 3.2–3.7 核 |

"本机可达" 一行是本机上满足全部阈值的最高速率（阶梯探测结果之后以 5 分钟确认）。目标速率下没有失败的请求：超出能力时表现为排队变慢与丢弃迭代，而不是错误。

## 4. 瓶颈分析

### 4.1 登录风暴：argon2id 无并发上限（已修复）

- **现象：** k6 脚本在每个 VU 的第一次迭代登录。读取场景按需把 VU 从 100 扩到 300 时，200 个登录同时到达，每个 argon2id 计算分配 64 MiB：机器开始换页，单次登录 33 秒，get P95 32 秒，实际吞吐 29 次/秒（smoke2）。
- **复现：** `BenchmarkVerifyPasswordParallel`（16 × GOMAXPROCS 个并发校验）每次 1.91 秒（单次串行 98 ms）。
- **修复（TDD）：** `internal/crypto` 每进程最多 `max(1, GOMAXPROCS/2)` 个 argon2 同时计算，其余排队（第 4.4 节）。同一基准降到 68 ms/次（吞吐约 28 倍）；同样的登录风暴下吞吐从 29 次/秒升到 212 次/秒，登录 P95 从 33 秒降到 20 秒（仍是排队，但不再拖垮其他请求的内存）。
- **压测口径：** 之后读写场景用 `-prelogin` 且预分配 VU = 最大 VU，测量读写本身；登录成本由 concurrent 场景覆盖（500 VU 每 20 次迭代重新登录，login P95 311 ms）。

### 4.2 读取：每次浏览器请求的数据库语句数

- **数据：** read 500 次/秒 5 分钟共约 196 万条语句，**每次请求约 13 条**；MCP 600 次/秒只有约 13.2 万条，**每次请求约 3.7 条**（30% 是不访问数据库的 tools/list）。语句本身的执行时间很少（`total_exec_time` 合计约 50 秒 / 5 分钟），PG 的 CPU 花在每条语句的协议处理、事务开始与提交上：读取 500 次/秒时 PG 用 1.5 核，即每次请求约 3 ms PG CPU。
- **来源：** 浏览器会话每次请求都在一个独立的只读事务中查 `platform.web_session JOIN platform.users`（`begin` + 准备 + 查询 + `commit`），而 MCP 的 Bearer 令牌校验与用户状态有 60 秒缓存（第 9 章）；有效角色缓存（60 秒）未命中时另有两个事务（角色、部门 / 职级、所属公司）；业务读取本身一个事务。
- **已做的低成本优化：** 运行时事务的准备语句（`SET LOCAL ROLE` + 会话变量 + 语句超时）从 2–3 条合并为 1 条（`store.InTx`，TDD），每个事务少 1–2 次往返。由于机器负载波动大（其他任务），600–1000 次/秒的探测结果在改动前后都在噪声范围内（最大吞吐 818 → 828 次/秒），不宣称收益数值。
- **应用进程：** `BenchmarkPerfCallGet`（进程内生产装配 + `-cpuprofile`）显示处理器 CPU 中约 26% 是 `registry` 第 ⑨ 步的输出 Schema 校验（结果先 JSON 序列化、再解码、再按 outputSchema 校验），其次是 JSON 编解码与 GC；单次 get / query 的应用 CPU 约 0.7 ms。

### 4.3 写入：后台任务与按应用串行的审计链

- **每次写入约 54 条数据库语句**（write 100 次/秒 5 分钟共 161 万条）：写事务本身（快照号检查、业务 INSERT/UPDATE、变更历史、审计哈希链、outbox），加上 outbox 分发与 `search.index` 任务的认领 / 完成（`platform.job` 的 UPDATE 在 5 分钟内 7.4 万次）。
- **检索索引跟不上：** 每条记录写入产生一个 `search.index` 任务（对象未声明 `search` 时也按标题字段兜底索引，ADR-103）。300 次/秒写入的 5 分钟内积压 6.1 万个任务，结束后以约 250 个/秒消化了 4 分钟；第 13.2.2 节 "延迟通常 < 2 秒" 在本机持续写入 > 100 次/秒时不成立。
- **审计哈希链：** 每个应用一条链，链头行锁持有到事务提交（含 WAL 刷盘）。`pg_stat_statements` 中耗时最多的是各应用 `audit_chain` 的 `INSERT … ON CONFLICT DO NOTHING`（平均 3.5 ms、0 行——在等前一个事务的行锁）。同一应用的写入因此串行，单应用写入吞吐的上限约为 1 / (链头锁持有时间)。
- **连接池不是瓶颈：** runtime 池从 16 调到 48 后 300 次/秒的写入吞吐不变（243 → 245 次/秒）。

### 4.4 其他观察

- 冷启动后首次 `tools/list` 很快（P95 12 ms）：快照在启动时已全部编译，MCP 服务器按请求构建的成本很小。
- 发布到新快照可见（写快照、`NOTIFY`、重新编译、`/api/capabilities` 可见）P95 193 ms。
- 50 个应用的启动到就绪约 2.6 秒。
- 测量期间压测驱动自身用 0.1–0.2 核；zeokeel 常驻内存 0.55–0.65 GiB（登录风暴时 1.2 GiB）。

### 4.5 压测工具与脚本问题（已修复）

- `k6/snapshot.js` 修改对象标题的正则没有考虑已发布 DSL 中 `name` 与 `title` 之间的 `id: obj_…` 行，标题从未改变，"新快照可见" 必然超时（每个应用等 60 秒）。已修正 `k6/snapshot.js` 与 loadgen，冒烟假服务端返回带 `id` 的 DSL 以覆盖此情况。
- MCP 访问令牌有效期 10 分钟：长时间压测中途需要重新运行 `datagen -mcp` 签发。

## 5. 大表（big-table）

- **造数：** `datagen -apps 1 -key-prefix big -rows 10000000 -seed-dsn …`（`SQLSeeder`，每批 5 万行 `INSERT … SELECT generate_series`）：1000 万行用时 **11 分 11 秒**（约 1.5 万行/秒），PG 数据目录增加 **8.6 GB**（含 WAL；表 2.4 GB、6 个索引 0.85 GB）。按线性外推 5000 万行约 56 分钟、约 43 GB，未超过 2 小时，因此继续灌到 5000 万行（结果见 5.2）。
- **压测：** read 场景，清单的样本 ID 换成 `TABLESAMPLE SYSTEM` 随机抽取的 2000 个（datagen 的样本是查询结果的前 200 条，全部是热数据）；`-get-share 0.5 -query-pages 3`（query 第一页 + 沿 `nextCursor` 翻两页）；300 次/秒 × 3 分钟，200 VU。

### 5.1 1000 万行

| 指标 | 结果 |
|---|---|
| 实际吞吐 | 148 次/秒（目标 300，丢弃 4 万次迭代） |
| get P95 | 1430 ms（被 query 拖慢；单独的主键读很快） |
| query P95 / 翻页 query_next P95 | 1567 / 1567 ms；数据库内平均 120 ms / 条 |
| 资源 | PG 2.8–3.5 核，zeokeel 0.35 核 |

**原因：** `query` 按 `status` 过滤、按 `due_date` 排序，编译器总是追加 `id` 作为稳定排序（第 7.2.2 节）。对象只有索引 `(status, due_date)`，排序 `due_date, id` 只能 "增量排序"：每次要读出第一个 `due_date` 分组的全部行（本数据每组约 4900 行）再按 `id` 排序取 50 条，每行还要求值一次 RLS 策略。单条查询 21 ms，300 次/秒时 PG CPU 饱和。

**验证：** 临时建索引 `(status, due_date, id)` 后同一查询从 20.8 ms 降到 **0.29 ms**（只读 50 行；建索引 66 秒，验证后已删除）。翻页条件 `(due_date > $k OR due_date IS NULL) OR (due_date = $k AND id > $id)` 也无法形成紧凑的索引区间。

**附带发现：** 直接写库的大表没有检索索引，系统任务 `search_index_gaps` 随即入队 `app.search_reindex`；该任务在本机约 114 行/秒（受回填节流控制，zeokeel 0.15 核），1000 万行需要约 24 小时。本次压测前在隔离部署中取消了该任务（`platform.job.cancel`）。

### 5.2 5000 万行

- **造数：** 在 1000 万行基础上补 4000 万行用时 43 分 17 秒，合计约 54.5 分钟（线性外推成立）；之后 `VACUUM ANALYZE` 346 秒。表 12 GB、索引 3.5 GB，PG 数据目录共 25 GB。

| 测试（各 2 分钟，随机 2000 个样本 ID） | 结果 |
|---|---|
| 只读主键 get，300 次/秒 | **get P95 5.3 ms**（中位数 2.7 ms），无丢弃，达标 |
| get / query 各半 + 翻页 3 页，100 次/秒 | 实际 32 次/秒；query P95 13.2 s，数据库内平均约 570 ms / 条；get 被拖慢到 P95 12.6 s；PG 3.2–3.7 核 |

主键读取不受表规模影响；query 的退化与 1000 万行时同因（每个 `(status, due_date)` 分组约 2.4 万行全部读出后再按 `id` 排序），表越大越严重。

## 6. 是否达标（本机口径）

| 第 1.5 节指标 | 本机结果 | 结论 |
|---|---|---|
| get P95 ≤ 50 ms、query P95 ≤ 150 ms | 500 次/秒时 17 / 21 ms；500 并发在线时 35 / 60 ms | 本机在 500 次/秒以内达标 |
| 读取 ≥ 2000 次/秒 | 最高约 830 次/秒（延迟已不达标），达标的最高约 500 次/秒 | 本机不达标 |
| create / update P95 ≤ 150 ms | 100 次/秒时 66 / 74 ms；500 并发在线时 65 / 78 ms | 本机在 100 次/秒以内达标 |
| 写入 ≥ 300 次/秒 | 最高约 245 次/秒（延迟不达标），达标的最高约 100 次/秒 | 本机不达标 |
| 5000 用户、500 并发在线 | 全部阈值通过 | 达标 |
| 50 个应用、启动 ≤ 10 秒 | 2.6 秒 | 达标 |
| 单表 5000 万行 | 主键 get P95 5.3 ms；按非唯一索引排序的 query 不达标（数据库内 570 ms / 条） | get 达标；query 需 "排序索引带 id"（第 7 节建议 0） |

## 7. 与验收环境的差距与建议

- **差距：** 本机 CPU 为 4 核低功耗处理器且由 zeokeel、PG、压测驱动与其他任务共享；验收环境为 zeokeel 与 PG 各 8 vCPU / 16 GB 独立部署。本机两个吞吐指标的瓶颈都在 PG 的每语句开销与共享 CPU 上，在独立部署的 8 核 PG 上会显著缓解，但**不做线性外推**：必须在目标硬件上重跑 `test/perf/run.sh`（无 k6 时自动使用 loadgen）后才能下结论。
- **建议（按收益排序，留待决策）：**
  0. **排序索引带上 `id`：** DDL 生成器为 DSL 声明的索引追加 `id` 列（或为可排序的索引另建 `(…, id)`），并把 keyset 翻页条件改为行比较 `(col, id) > ($k, $id)`（可空列另行处理）。大表 query 的数据库耗时可从几十毫秒降到亚毫秒（第 5.1 节）。需要迁移引擎为已有索引生成重建计划，属于结构变更，应单独决策。
  1. 浏览器会话校验加进程内短缓存（例如 ≤ 5 秒，`auth_revoked` 事件失效，与 Bearer 令牌的用户状态缓存同口径），去掉每次请求一个只读事务（约 4 条语句）。
  2. `search.index` 合并：同一记录排队中的任务按 `unique_key = search.index:<app>:<record>` 去重，处理器一次认领同一应用的多条并在一个事务中重建；或提高 `default` 队列的并发。
  3. 生产环境对记录类能力（`get` / `query`，outputSchema 全部字段可选）跳过运行时输出 Schema 校验，契约测试继续校验；可省下约 1/4 的处理器 CPU。
  4. 审计链：缩短链头锁的持有时间（例如把链头更新放到事务最后一条语句），或评估按应用分片的链。
  5. 读事务的 `begin` + 准备语句可以用 pgx 批量发送（再省一次往返）。
- **复测方法：** 同一部署上 `perfresult ingest -baseline local-baseline` 与本次（运行 2）比较。
