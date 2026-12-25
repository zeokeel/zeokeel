# 06 DDL 迁移引擎

本章 SQL 示例以应用 key `crm` 为例；角色名与 schema 名的通用形式见第 4.1、4.2 节（`zeokeel_app_<key>_owner`、`zeokeel_app_<key>_migrator`、`zeokeel_app_<key>_rw`、`zeokeel_app_<key>_bi`；`app_<key>`、`app_<key>_sys`、`app_<key>_trash`、`app_<key>_bi`）。

## 6.1 职责

迁移引擎把 "当前已发布的 DSL 版本" 变更为 "目标 DSL 版本"，负责：

1. 校验目标 DSL（调用第 5.16 节校验器）。
2. 把 DSL 编译成**物理模型**。
3. 与当前物理快照比较，生成**迁移计划**。
4. 预检、预演。
5. 按阶段执行计划，处理并发、锁、失败、续跑、中止。
6. 发布：切换快照、通知所有实例。
7. 回填计算字段和默认值。
8. 管理回收站和清理。
9. 检测漂移。
10. 生成 BI 视图（6.18）；应用的创建与删除（6.19）。

迁移引擎**不**负责：业务数据的读写（第 7 章）、能力的生成（第 10 章）。

## 6.2 代码位置

| 包 | 内容 |
|---|---|
| `internal/schema/physical` | 物理模型的类型定义、从 DSL 编译、序列化 |
| `internal/schema/diff` | 两个物理模型的差异 → 变更操作 |
| `internal/schema/plan` | 变更操作 → 分阶段的计划；风险分级；拓扑排序 |
| `internal/schema/ddl` | 生成 SQL（唯一允许拼接标识符的地方） |
| `internal/schema/exec` | 执行器：迁移权、阶段、重试、续跑、中止 |
| `internal/schema/backfill` | 回填 |
| `internal/schema/introspect` | 读取 `pg_catalog`，用于漂移检测和测试 |
| `internal/schema/trash` | 回收站与清理 |
| `internal/schema/bi` | BI 视图定义（由 DSL 与物理模型生成 `Model.BIViews`）、重建计划、`<app>.bi.credentials.reset`（6.18） |

## 6.3 物理模型

物理模型是 DSL 中与存储有关的部分编译后的结果，以 JSON 形式存在 `schema_snapshot.model` 中（6.17）。Go 类型：

```go
type Model struct {
    App       string
    FormatVer int                 // 物理模型格式版本，当前为 1
    Tables    map[string]*Table   // key = 对象稳定 ID
    M2M       map[string]*Table   // key = 字段稳定 ID
    Functions []*Function         // app_<key>_sys 中的生成函数：汇总函数（Name、Kind = rollup、Definition = 函数体、ObjectID、FieldID）；
                                  // 过渡触发器函数随步骤创建与删除，不进入模型
    BIViews   []*View             // 6.18；未开启 BI 时为空
}

type Table struct {
    ObjectID   string
    Name       string             // = 对象 api_name
    Columns    []*Column          // 系统列在前，业务列按 DSL 顺序
    Indexes    []*Index
    ForeignKeys []*ForeignKey
    Policies   []*Policy          // RLS 策略
    Triggers   []*Trigger         // 只有过渡触发器
    CalcRev    int                // 计算字段版本号：任一公式或汇总的定义（表达式、汇总函数、过滤、关系）变化时 +1
}

type Column struct {
    FieldID    string             // 系统列为 "sys:<名>"
    Name       string
    PGType     string             // 规范化后的类型，如 "numeric(18,2)"、"text[]"
    NotNull    bool               // 业务列的 NOT NULL 一律是命名约束 nn_<对象短码>_<字段短码>
    Default    *string            // SQL 表达式。业务列只允许非 volatile 常量，且始终与 DSL default 一致；
                                  // 系统列另允许 uuidv7()、now()
    Transition string             // 见下表
}

type Index struct {
    ID      string                // 稳定 ID：DSL 中的 idx_，或自动生成的 "auto:<kind>:<稳定 ID>"（6.4）
    Name    string                // pk_/ix_/ux_/gx_ 前缀，见 6.4
    Columns []string
    Unique  bool
    Where   string                // 唯一索引固定为 "deleted_at IS NULL"
    Method  string                // btree | gin
}
```

`Column.Transition` 的取值：

| 值 | 含义 |
|---|---|
| `active` | 正常 |
| `expanding` | expand 阶段已加列或已加 NOT VALID 约束，发布前回填（6.11.2）尚未完成；运行时照常读写 |
| `backfilling` | 计算字段已发布，发布后回填（6.11.1）尚未完成；读写限制见 6.11.1 第 4 条 |
| `migrated` | P2 扩展-收缩：数据已迁到 `_mig_` 新列，等待 contract 删除旧列 |

编译规则：

| DSL | 物理模型 |
|---|---|
| 对象 | 一张表，表名 = api_name |
| 系统列 | 第 4.7 节的 10 列。`id` 默认值为 `uuidv7()`（PG 19 内置，见第 2.1.1 节）。`uuidv7()` 是 volatile 函数，只在建表时作为默认值，**禁止**用于 `ADD COLUMN` |
| 系统默认索引 | 第 4.7 节的 `(owner_id)`、`(updated_at DESC)`、`(created_at DESC)`，名称见 6.4 |
| 字段 | 按第 5.5.4 节类型表生成列；`multiref` 生成中间表；`file` 生成 uuid 列；`multifile` **不**建列、**不**建中间表，关联存于 `app_<key>_sys.file_link`（第 13.1.2 节）；`x-zeokeel-db.notNull` 生成命名约束 `nn_…` |
| 字段的 `default` | 列的 DB `DEFAULT`，与 DSL `default` 始终一致（只允许非 volatile 常量；`$me`、`$today` 等运行时默认值不生成 DB DEFAULT，由写入管道第 7 步填充） |
| `x-zeokeel-ref`（同应用） | FK，`ON DELETE RESTRICT`；自动索引 |
| `file` | uuid 列 + FK `fk_<对象短码>_<字段短码>` → `app_<key>_sys.files(id)`（第 5.5.4 节）；自动索引 |
| `x-zeokeel-ref`（跨应用，P1） | uuid 列，无 FK |
| `multiuser`、`multienum` | GIN 索引 |
| `autonumber` | 唯一索引（`WHERE deleted_at IS NULL`） |
| 汇总字段 | 一列 + `app_<key>_sys` 中的汇总函数（第 7.7 节）；`count`、`sum` 汇总列 `DEFAULT 0`（新建记录即为 0，第 5.5.6 节），`min`、`max`、`avg` 无 DB 默认值 |
| `spec.indexes` | 索引 |
| `Role` 中的行级规则 | 每张表 `ENABLE` + `FORCE ROW LEVEL SECURITY`，一条 RLS 策略 `rls_<对象短码>`（形状见第 8.10 节：`AS PERMISSIVE FOR ALL TO zeokeel_app_<key>_rw`；`USING` 为 `rol_admin` ∨ 各角色读行谓词 ∨ 共享谓词 ∨ "本事务中由当前用户写入的行"（`updated_by = U AND updated_at = transaction_timestamp()`）；`WITH CHECK (true)`）；行谓词中的 `round(x, n)` 引用 `app_<key>_sys.round_half_even`（6.19.1 第 4 步创建）。表属主 `zeokeel_app_<key>_owner` 与 `zeokeel_app_<key>_migrator` 具有 BYPASSRLS，不受策略约束（第 8.10 节），BI 视图因此不需要额外策略。策略只是兜底，权限判定以应用层为准 |
| `Application.spec.bi` | BI 视图（6.18） |

## 6.4 派生对象命名

| 对象 | 名称 | 自动生成的稳定 ID | 示例 |
|---|---|---|---|
| 主键 | `pk_<对象短码>` | `auto:pk:<对象 ID>` | `pk_t9q2w7e4r5` |
| 系统默认索引 | `ix_<对象短码>_sys_owner`、`ix_<对象短码>_sys_upd`、`ix_<对象短码>_sys_crt` | `auto:sys_owner:<对象 ID>`、`auto:sys_upd:<对象 ID>`、`auto:sys_crt:<对象 ID>` | `ix_t9q2w7e4r5_sys_owner` |
| 普通索引 | `ix_<对象短码>_<索引短码>` | DSL 中的 `idx_` ID | `ix_t9q2w7e4r5_a1b2c3d4e5` |
| 唯一索引 | `ux_<对象短码>_<索引短码>` | DSL 中的 `idx_` ID | |
| 自动 FK 索引 | `ix_<对象短码>_<字段短码>` | `auto:fk:<字段 ID>` | |
| GIN 索引（multiuser、multienum） | `gx_<对象短码>_<字段短码>` | `auto:gin:<字段 ID>` | |
| 自动编号唯一索引 | `ux_<对象短码>_<字段短码>` | `auto:autonumber:<字段 ID>` | |
| 外键 | `fk_<对象短码>_<字段短码>` | `auto:fk:<字段 ID>` | |
| NOT NULL 约束 | `nn_<对象短码>_<字段短码>` | — | |
| RLS 策略 | `rls_<对象短码>` | — | |
| 过渡触发器 | `tg_<对象短码>_<迁移短码>`，函数同名放在 `app_<key>_sys` | — | `tg_t9q2w7e4r5_2v4x6z8b1c` |
| 汇总函数 | `app_<key>_sys.rollup_<对象短码>_<字段短码>` | — | |
| 中间表 | `m2m_<对象短码>_<字段短码>`（列 `source_id`、`target_id`，均为 uuid NOT NULL） | 模型中以字段 ID 为键（`Model.M2M`） | `m2m_t9q2w7e4r5_a1b2c3d4e5` |
| 中间表主键 | `pk_<中间表名>`（`source_id, target_id`） | `auto:pk:<字段 ID>` | `pk_m2m_t9q2w7e4r5_a1b2c3d4e5` |
| 中间表 target 索引 | `ix_<中间表名>_t`（`target_id`） | `auto:m2m_target:<字段 ID>` | |
| 中间表外键 | `fk_<中间表名>_s`（`source_id` → 本对象）、`fk_<中间表名>_t`（`target_id` → 目标对象），均为 RESTRICT | `auto:m2m_source:<字段 ID>`、`auto:m2m_target:<字段 ID>` | |
| 回收站中的列 | `_trash_<字段短码>` | — | |
| 加密字段的盲索引列（P2） | `_bidx_<字段短码>`（bytea，第 5.5.10 节） | — | |
| 盲索引列的索引（P2） | `bx_<对象短码>_<字段短码>`（`WHERE deleted_at IS NULL`） | `auto:bidx:<字段 ID>` | |
| 迁移前备份表 | `app_<key>_trash.bak_<迁移短码>_<对象短码>` | — | |
| 扩展-收缩的新列（P2） | `_mig_<字段短码>_<迁移短码>` | — | |
| BI 视图 | `app_<key>_bi.<对象 api_name>`；中间表视图 `app_<key>_bi.<对象 api_name>__<字段 api_name>`（总长超过 63 字节时 DSL 校验失败，6.18） | — | `app_crm_bi.opportunity` |

- 短码的定义见第 00 章（README）：稳定 ID 中 ULID 部分的后 10 位小写。
- **迁移 ID** 为 `mig_` + ULID（例如 `mig_01JG2K8M4N6P8R0T2V4X6Z8B1C`）；**迁移短码**为其后 10 位小写（`2v4x6z8b1c`）。
- 普通索引与自动编号唯一索引同为 `ux_` / `ix_` 前缀，但索引短码与字段短码取自不同的 ULID，不会冲突；生成时仍断言同一表内名称唯一。
- 生成时断言名称不超过 63 字节；超过即为程序缺陷。
- 中间表的派生名以中间表名为前缀（`pk_m2m_…`、`ix_m2m_…_t`、`fk_m2m_…_s/_t`），最长 `fk_` + 25 + `_s` = 30 字节；`source_id` 由主键覆盖，不另建索引。删除 multiref 字段时中间表整表移入回收站（6.12），名称不变。
- 改 api_name 时，除 BI 视图（6.18）外，派生对象**不需要**改名。

## 6.5 名称规则

1. api_name 规则见第 00 章（README）。额外禁止：系统列名（`id`、`created_at` 等第 4.7 节全部列名）、PG 系统列名（`xmin`、`xmax`、`cmin`、`cmax`、`ctid`、`tableoid`）、以 `_` 开头、包含 `__`。
2. **保留名**（与第 00 章（README）"保留名" 表、第 10.2 节一致）：
   - 应用 key 禁止：`platform` `zeokeel` `public` `pg` `sys` `app` `admin` `sql` `bi`；
   - 对象名、应用级 `Action` 名禁止：`file` `approval` `job` `catalog` `confirmation` `dsl` `migration` `role` `trash` `ui` `search` `assistant` `comment` `audit` `webhook` `view` `sql` `flow` `bi` `secret`；
   - 流转名、对象级 `Action` 名禁止：`query` `get` `aggregate` `create` `update` `assign` `delete` `restore` `history` `share` `unshare` `shares` `bulk_update` `bulk_transition` `bulk_delete` `import` `export`。
3. **禁止重用物理名：** 一个名字（表名或列名）在以下情况下不能被另一个稳定 ID 使用：
   - 该名字在回收站中（保留期内）；
   - 该名字是某个字段改名前的旧名，且仍在别名保留期内；
   - 在同一次迁移中被释放。
4. 违反规则时校验失败（第 5.16 节第 4 步），提示可用的时间。
5. **别名期满清理：** 改名时旧名记入物理模型的 `aliases`（`{name, until}`，`until` = 发布时间 + `retention.aliasDays` 天）；以后每次发布沿用未期满的别名。`aliasDays` 改小时，已有别名的 `until` 在该次发布收紧到 "发布时间 + 新天数"；改为 0 时该次发布即去掉全部别名，之后的改名不再产生别名。期满的别名由平台内置定时任务 "别名期满清理"（每天 03:00，第 11.6 节；任务 `schema.alias_expiry`，队列 `maintenance`，每个应用一条）清理：
   - 别名**只存在于快照元数据**（物理模型的 `aliases`，注册表据此生成旧名 → 新名映射），不对应任何数据库对象（不建兼容视图或列别名）。因此清理不生成迁移：在 owner 事务中锁 `current_state`，从当前模型去掉 `until ≤ 当前时间` 的表别名与列别名，写入新快照（`reason = alias_expiry`，沿用当前 DSL 版本号，`migration_id` 为空）并发 `snapshot_changed`，注册表随之重建，不再接受旧名；没有期满别名时不写快照。
   - 有未结束的迁移时本次跳过（下次再试）；该迁移的发布本身也会按期满规则去掉别名。
   - 若将来别名涉及数据库对象（兼容视图等），清理改为生成 `kind = alias_expiry` 的系统迁移（风险低、无需确认、系统发起），与 `trash_purge` 的定时清理相同。
   - 立即触发（e2e 与运维）：应用能力 `<app>.dsl.alias.expire`（mutation，应用管理员，风险 low、确认 none，输入只有 `idempotency_key`，输出 `{removed, snapshotNo?, skipped?}`），与定时任务执行同一逻辑。

## 6.6 迁移计划

### 6.6.1 生成步骤

1. 校验目标 DSL。
2. 编译目标物理模型。
3. 读取当前快照，按稳定 ID 比较，得到变更操作。
4. 对每个操作分类：风险、阶段、执行策略。
5. 同一计划中把表或列改名、又用旧名字新建对象或字段时，计划直接阻止（新建在 expand、改名在 switch，旧名字仍被占用），提示分两次发布（ADR-470）。
6. 拓扑排序：同一计划内新建的表一律排在指向它的外键之前；已有表新增指向新表的外键（`add_foreign_key`）排在全部建表之后（ADR-464）。改名与 RLS 策略、改类型的顺序（ADR-466）：
   - 差异计算按对象稳定 ID 比较外键的引用表：被引用的表改名不算外键变化（PG 中外键按 OID 引用，改名后自动跟随），不重建引用它的外键。
   - expand、online 与预检在 switch 的改名之前执行，一律使用当前表名与列名；新建表的 RLS 策略若提到本次在 switch 中改名或改类型的表（例如新建的组成明细引用改名的父表），不在 expand 建表时创建，而是在 switch 中创建（`create_policy`），其余新建表的策略仍随建表创建。
   - switch 事务内的顺序：删除 BI 视图 → 删除引用了改类型列的策略（`drop_policy`，用改名之前的表名）→ 各操作的步骤（改名、删除进回收站、改类型、默认值、汇总函数等，按操作顺序）→ 策略步骤（`alter_policy`、延后的 `create_policy`、被删策略按目标定义重建的 `create_policy`，用目标表名）→ 回收站恢复登记 → BI 视图开启与重建 → 发布。策略因此总在全部改名、改类型之后执行，且与它们在同一个事务中。
   - 改类型的列被 RLS 策略引用时 PG 拒绝 `ALTER COLUMN … TYPE`：计划删除所在表上提到该列的策略、以及其他已有表上同时提到该表与该列的策略（按目标定义与当前定义的文本判断，宁多勿少），改类型后重建。
   - 已有引用字段改为指向本次新建的对象时，预检不连接（尚不存在的）新表，而是检查该字段是否有非空值：新表建好时是空表，已有非空值必然悬空，有则阻止并说明字段与原因；没有则照常 `NOT VALID` 添加外键并在 online 中 `VALIDATE`。
7. 只读预检。
8. 输出计划（JSON；同时生成中文说明 `text` 与面向业务用户的一句话摘要 `summary`）。`summary` 形如 "本次发布：新增 1 个字段、修改 1 个表单、修改 1 个视图，不影响已有数据。"：变更数量来自资源级差异（对象、表单、视图、导航、角色、流程等按 新增 / 修改 / 删除 计数）与计划中的字段操作（新建对象的字段不单独计数；有字段变化时不再计 "修改对象"）；对已有数据的影响来自操作种类（删除 → "删除的数据进入回收站，可恢复"，改类型、加 notNull、删枚举选项 → "会检查并转换已有数据"，否则 "不影响已有数据"；计算字段回填另注明 "发布后在后台重新计算"；有阻止项时注明数量）；不含表名、列名、SQL 与内部 ID；耗时无法可靠估计，不给出（ADR-040）。`dsl.publish` 的输出同样带 `summary`；其确认预览为 `summary + 空行 + text`（第 12.4 节）。`<app>.dsl.draft.plan` 只返回计划，不写表；`<app>.dsl.publish` 把计划写入 `migration.plan`（6.17）。`publish`、`migration.resume` / `abort`、`drift_repair`、`trash.restore` / `purge` 以 `zeokeel_app_<key>_rw` 写入或更新 `migration` 行后，在同一事务中入队任务 `migration.run`（队列 `maintenance`，`unique_key = migration.run:<迁移 ID>`），由 `worker` 实例的 migrator 池执行。

计划的风险 = 其中所有操作风险的最高值。风险等级 低 / 中 / 高 / 严重 分别对应第 10.1.2 节的 `low` / `medium` / `high` / `critical`。6.6.2 表中没有 "严重" 的操作，因此 `<app>.dsl.publish`（以及其迁移的续跑、中止）的计划风险最高为 `high`（大表有损变更、删除字段或对象等）；`critical` 只用于删除应用（`platform.app.delete`，6.19.2）与漂移修复（`<app>.migration.drift_repair`，6.14），二者要求重新认证。

### 6.6.2 变更操作与策略

| 操作 | 风险 | 阶段与步骤 | MVP |
|---|---|---|---|
| 新建对象 | 低 | expand：建表（含系统默认索引）、索引、`ENABLE` / `FORCE ROW LEVEL SECURITY`、RLS、FK；RLS 策略提到本次改名或改类型的表时改在 switch 中、改名与改类型之后创建（6.6.1 第 5 步，ADR-466） | 是 |
| 新增字段（可空） | 低 | expand：`ADD COLUMN`（可带非 volatile 常量默认值，不重写表（PG 19，见第 2.1.1 节）） | 是 |
| 新增字段（`notNull`） | 低 | DSL 中必须给出常量 `default`，否则校验失败；expand：`ADD COLUMN <列> <类型> CONSTRAINT nn_… NOT NULL DEFAULT <常量>`（不重写表） | 是 |
| 修改字段默认值 | 低 | switch：`ALTER TABLE … ALTER COLUMN … SET DEFAULT <常量>` / `DROP DEFAULT` | 是 |
| 新增公式或汇总字段 | 低 | expand：加列 → switch：生成汇总函数（`CREATE OR REPLACE FUNCTION`，以 migrator 创建，第 7.7 节）、发布 → backfill（6.11.1） | 是 |
| 修改公式或汇总定义 | 低 | 汇总：switch 中 `CREATE OR REPLACE FUNCTION` 重建汇总函数；`CalcRev + 1` → backfill（6.11.1） | 是 |
| 汇总函数体变化（父或子对象、关系字段、被汇总字段改名） | 低 | switch：在改名之后 `CREATE OR REPLACE FUNCTION`（不回填） | 是 |
| 删除汇总字段 | 随删除字段 | switch：`DROP FUNCTION IF EXISTS`（以 migrator 执行） | 是 |
| 改名（对象或字段） | 中 | switch：`ALTER TABLE … RENAME TO` / `ALTER TABLE … RENAME COLUMN`；重建 BI 视图 | 是 |
| 非存储变更（标题、描述、界面、新增枚举选项、视图、表单、流程、角色中非行级部分） | 低 | 无 DDL，只发布 | 是 |
| 新增普通索引 | 低 | online：`CREATE INDEX CONCURRENTLY` | 是 |
| 新增唯一索引 | 中 | 预检重复 → online：`CREATE UNIQUE INDEX CONCURRENTLY … WHERE deleted_at IS NULL` | 是 |
| 删除索引 | 低 | online：`DROP INDEX CONCURRENTLY` | 是 |
| 索引定义变化、名字不变（含 ADR-535 追加 `id` 后已有应用的首次发布） | 低 | online：以临时名 `<索引名>_zkn` `CREATE INDEX CONCURRENTLY` → `swap_index`：短事务内 `DROP INDEX` 旧索引 + `ALTER INDEX … RENAME TO` 原名；重建期间旧索引一直可用 | 是 |
| 新增 FK（已有列） | 中 | 预检悬空值（引用本次新建的对象时预检非空值，6.6.1 第 5 步）→ expand：过渡触发器 + `ADD CONSTRAINT fk_… FOREIGN KEY … NOT VALID` → online：`VALIDATE CONSTRAINT` | 是 |
| 新增 NOT NULL（已有列） | 中 | 预检空值 → expand：过渡触发器 + `ADD CONSTRAINT nn_… NOT NULL <列> NOT VALID` → online：回填 + `VALIDATE CONSTRAINT`，见 6.9 | 是 |
| 删除 NOT NULL | 低 | switch：`ALTER TABLE … DROP CONSTRAINT nn_…` | 是 |
| 删除字段 | 高 | switch：删除该列上的约束、默认值、索引（定义存入 `trash.removed_constraints`）→ 改名为 `_trash_<字段短码>` | 是 |
| 删除对象 | 高 | switch：删除指向它的 FK 和它自己的 FK → `ALTER TABLE … SET SCHEMA app_<key>_trash`；删除其 BI 视图 | 是 |
| 删除枚举选项 | 中 | 必须给出映射（映射到另一个选项；字段非 `notNull` 时可映射为空）；expand：过渡触发器 → online：发布前回填（6.11.2）→ switch：发布 → contract：删除触发器 | 是 |
| 类型变更（小表，无损） | 中 | switch：`ALTER TABLE … ALTER COLUMN … TYPE … USING …` | 是 |
| 类型变更（小表，有损） | 高 | 必须提供 `USING` 转换表达式（第 8.6 节可翻译子集）；预检失败行数，用户选择中止 / 置空 / 使用默认值；switch：同上 | 是 |

**有损类型变更的 `USING` 表达式：** 由发布选项 `migration.options.using`（`{"<字段稳定 ID>": "<CEL>"}`，与 `lossyChoices` 一起随 `<app>.dsl.publish` 提交）给出。CEL 中的 `self` 是迁移**前**的记录（当前发布版本中该对象的字段名与类型）；按第 8.6 节 `USING` 列翻译（不带表别名、字面量内联），列名取 switch 时（改名之后）同一稳定 ID 的字段名。不可翻译（不在子集中、使用 `user.*` 或时间函数、字段不存在）时发布返回 `invalid_input`。翻译结果再按 `lossyChoices` 包装：`abort`（默认）时预检 `pg_input_is_valid` 失败的行数，`null` / `default` 时在 `USING` 中以 `CASE` 处理失败的行。
| 类型变更（大表） | 高 | MVP：拒绝，提示在维护窗口用 `--maintenance` 执行（持有表锁）；P2：扩展-收缩 | 部分 |
| RLS 策略变更 | 高 | switch：`ALTER POLICY`，排在全部改名、改类型之后（6.6.1 第 5 步，ADR-466） | 是 |
| ref ↔ multiref、拆分或合并对象 | — | 不支持自动迁移 | 否 |

**无损类型变更的白名单**（其余一律视为有损）：

| 变更 | 条件与 `USING` |
|---|---|
| `integer → decimal(p,s)` | 仅当 p − s ≥ 19（`bigint` 最多 19 位整数） |
| `decimal(p,s) → decimal(p',s)` | p' ≥ p |
| `text → longtext` | — |
| `longtext → text` | 预检所有值满足 text 的 `maxLength` |
| `enum → text` | — |
| `text → enum` | 预检所有值都是合法选项 |
| `date → datetime` | `USING (<列>::timestamp AT TIME ZONE '<应用时区>')`，应用时区取 `Application.spec.timezone`，不依赖会话 `TimeZone` |

**类型变更的注意事项：** `ALTER TABLE … ALTER COLUMN … TYPE` 会重写表，与 `REPACK` 一样**不是 MVCC 安全的**：在重写提交之前取得快照的并发事务（例如 BI 工具的长事务、可重复读事务），在重写提交之后读取该表会看到空表。运行时事务为读已提交且很短，影响可以忽略；计划的中文说明必须提示该风险。

### 6.6.3 小表与大表

- 读取 `pg_class.reltuples` 和 `pg_table_size(oid)`（含 TOAST 与 FSM/VM，不含索引）。
- `reltuples = -1`（表示从未 VACUUM 或 ANALYZE）时，先在独立的读写事务中以 `zeokeel_app_<key>_owner` 执行 `ANALYZE <表>`，再进入只读预检（6.6.4）读取。只读事务中 `ANALYZE` 报错，`_migrator` 没有 `MAINTAIN` 权限时 `ANALYZE` 只发出 WARNING 并跳过。
- **小表**：行数 < 100,000 **且** 大小 < 100 MB（配置项 `migration.small_table_rows`、`migration.small_table_bytes`）。

### 6.6.4 预检（只读）

预检查询以 `zeokeel_app_<key>_migrator`（BYPASSRLS）在只读事务中执行；例外是长事务检查，见表中说明。

| 检查 | 查询 | 失败时 |
|---|---|---|
| 重复值（新增唯一索引） | `SELECT col, count(*) … WHERE deleted_at IS NULL GROUP BY col HAVING count(*) > 1 LIMIT 20` | 阻止，列出样例 |
| 悬空引用（新增 FK） | 左连接计数；引用表是本次新建的对象时不连接，查该字段的非空值（ADR-466） | 阻止，列出样例；引用新对象时说明 "已有值将指向尚不存在的记录" |
| 空值数（新增 NOT NULL） | `count(*) WHERE col IS NULL` | 有默认值时回填；没有默认值且计数 > 0 时阻止 |
| 被删除的枚举值（删除枚举选项） | `count(*) WHERE col = ANY($removed)`（multienum：`col && $removed`） | 计数 > 0 且映射不完整时阻止 |
| 转换失败（有损类型变更） | 用转换表达式试算 | 报告行数，要求用户选择 |
| 外部依赖 | `pg_depend` + `pg_rewrite`：非本应用 schema 中依赖托管对象的视图、函数 | 阻止，列出对象 |
| 长事务 | `pg_stat_activity` 中 `xact_start` 早于 5 分钟的事务（**整个数据库**）。该查询以 `zeokeel_migrator` 本身执行（不 `SET ROLE`；依赖其 `pg_read_all_stats` 成员关系，第 4.2.1 节）：`SET ROLE` 到应用角色后其他用户会话的 `xact_start`、`query` 不可见，检查会永远通过 | 警告；计划含 CIC 或 `VALIDATE CONSTRAINT` 时说明它们会等待这些事务结束（6.8.1） |
| 漂移 | 6.14 | 阻止 |
| 连接数 | 当前连接 + 迁移所需连接 < `max_connections` × 90%（第 4.3 节） | 阻止 |

### 6.6.5 预演

- **触发：** `<app>.dsl.draft.plan` 的输入 `rehearse: true`（默认 false）。计划在 rw 事务中生成后，在事务之外以 migrator 池预演，报告放在输出的 `rehearsal` 中；预演不影响 `executable`，失败只作为发布前的参考（发布时照常预检）。
- 在临时 schema 中按当前快照重建结构（用 "空模型 → 当前模型" 的计划建表、函数、触发器，最后加外键），在其中按序号执行计划的全部步骤，然后用 introspect 与目标物理模型比对，最后（无论成败）`DROP SCHEMA … CASCADE`。
- 临时 schema 与应用的四个 schema 一一对应，使用同一个随机后缀 `<x>`（8 位小写字母数字）：`app_<key>_shadow_<x>`、`app_<key>_shadow_<x>_sys`、`app_<key>_shadow_<x>_trash`、`app_<key>_shadow_<x>_bi`。计划中对 `app_<key>`、`app_<key>_sys`、`app_<key>_trash`、`app_<key>_bi` 的全部引用（包括汇总函数、过渡触发器函数的函数体）改写到对应的临时 schema，保证预演**不会**创建或替换生产 schema 中的任何对象；唯一例外是对 `app_<key>_sys.round_half_even` 的引用不改写（不可变函数，只读调用）。角色名不改写。临时 schema 由 `zeokeel_migrator` 以 `AUTHORIZATION zeokeel_app_<key>_owner` 创建，授权与正式 schema 相同（6.19.1 第 3 步，默认权限除外）；临时系统 schema 中建全部系统表的空副本（`LIKE … INCLUDING DEFAULTS`），计划中的回收站登记等写入它们。
- **抽样数据：** 重建结构后以应用 owner（BYPASSRLS）从每张业务表与中间表复制至多 1000 行（按当前模型的列），再反复删除引用了临时表中不存在的行的行，使外键成立。抽样数据让有数据依赖的步骤（类型转换、`NOT NULL`、唯一索引、预检查询、发布前回填 `backfill`）在预演中真实执行；抽样之外的行仍由预检负责（预演不能代替预检）。抽样数据随临时 schema 删除。
- 每个步骤在一个事务中执行，报告：耗时（毫秒）、事务提交前持有的表级锁（表名还原为正式名与锁模式）、回填更新的行数、失败时的语句与错误。第一个失败的步骤之后不再执行。全部成功后，临时 schema 的实际结构与目标模型的阻止性差异记入 `differences`，有差异即失败。
- 预演中 CIC（及 `DROP INDEX CONCURRENTLY`）改为普通语句；跳过备份、发布后的计算字段回填（`backfill_calc`，由数据模块执行）、盲索引回填（需要密钥）、发布（不写快照、不发 `NOTIFY`）、BI 登录角色的创建（集群级对象）与回收站表的移回（回收站中的表不复制）。
- 报告结构：`{shadow, ok, durationMs, sampleRows: {表名: 行数}, steps: [{seq, kind, phase, durationMs, skipped?, rows?, locks?: [{table, mode}], statement?, error?}], differences?, error?}`。
- **禁止**在生产表上执行任何形式的 DDL 预演。

## 6.7 迁移权

迁移权保证同一应用同时只有一个迁移，并且不依赖数据库连接的存活。

```sql
-- 抢占
UPDATE app_crm_sys.current_state
   SET open_migration_id = $1, fencing_token = fencing_token + 1, updated_at = now()
 WHERE open_migration_id IS NULL
RETURNING fencing_token;
```

- 抢占失败：返回 "已有迁移进行中"，附该迁移的 ID 和状态。
- 已有迁移处于 `paused` 或 `failed` 时，必须先续跑完成或中止，才能开始新的迁移。
- 执行器在**每一步**开始前检查 `open_migration_id` 和 `fencing_token` 仍然属于自己，否则立即停止。
- 迁移结束（`completed` / `aborted`）时清空 `open_migration_id`。
- 辅助：执行器在 migrator-lock 连接（第 4.3 节；一条专用连接，不来自连接池）上持有会话级 advisory lock，防止两个进程同时执行同一迁移的步骤：

```sql
SELECT pg_advisory_lock(hashtextextended('zeokeel:migrate:' || $1, 0));   -- $1 = 应用 key
```

  连接断开即释放，下次执行前重新获取。**禁止**在池化连接上获取会话级 advisory lock。
- 抢占迁移权之后，执行器**重新执行 6.6.1 的第 1–3 步**，确认草稿仍然基于当前发布版本（`dsl_version.parent_no` 与 `current_state.published_version_no` 相等，均为空也视为相等），否则中止，要求重新生成。

## 6.8 执行阶段

| 阶段 | 事务 | 内容 | 硬性规则 |
|---|---|---|---|
| preflight | 否 | 抢占迁移权、重新 diff、预检 | 只读 |
| expand | 是 | 建表、加列、过渡触发器、`NOT VALID` 约束（FK、NOT NULL） | 只做与旧运行时兼容的变更：**禁止**改名、删除、改类型 |
| online | 否 | 备份（6.16）、CIC、`VALIDATE CONSTRAINT`、发布前回填 | 每步幂等 |
| switch | 是 | 改名、删除（进回收站）、改类型（小表）、默认值、RLS（在改名、改类型之后，事务内顺序见 6.6.1 第 5 步）、汇总函数、BI 视图（6.18）、写快照、发布 DSL、`NOTIFY` | **禁止对业务表执行 DML**（`ALTER TABLE … ALTER COLUMN … TYPE … USING` 的重写除外）；系统表（`current_state`、`schema_snapshot`、`dsl_version`、`migration`、`migration_step`、`trash`）的写入不受此限 |
| backfill | 否 | 发布后回填 | 可续跑 |
| contract | 是 | 删除过渡触发器 | 回填全部完成后执行 |
| purge | 是 | 物理删除回收站中过期的列、表和备份表 | 单独的定时任务，每天执行一次 |

DDL 以 `zeokeel_app_<key>_owner` 执行；回填、备份数据复制、预检以 `zeokeel_app_<key>_migrator` 执行；汇总函数以 `zeokeel_app_<key>_migrator` 创建（第 7.7 节）。事务中的角色与参数一律用 `SET LOCAL`（第 4.2.3 节），例外见 6.8.1。

### 6.8.1 锁与超时

| 场景 | 设置 |
|---|---|
| 获取 ACCESS EXCLUSIVE 的 DDL：expand / switch / contract / purge 事务 | `SET LOCAL lock_timeout = '200ms'`；`SET LOCAL statement_timeout = '30s'`（含小表 `ALTER TABLE … ALTER COLUMN … TYPE` 时按表大小估算，上限 10 分钟） |
| 获取锁失败 | 退避重试，最多 20 次，间隔 200ms × 2^n（上限 5 秒）加随机抖动。仍失败则状态改为 `paused`，在 `migration.blocked_by` 记录阻塞会话的 `pid`、`query`、`xact_start`。该查询以 `zeokeel_migrator` 本身执行（不 `SET ROLE`；依赖其 `pg_read_all_stats` 成员关系） |
| online：`CREATE INDEX CONCURRENTLY`、`DROP INDEX CONCURRENTLY`、`VALIDATE CONSTRAINT` | `lock_timeout = 0`、`statement_timeout = 0`：CIC 必须等待更早的事务结束，`VALIDATE` 会与 autovacuum 争用 SHARE UPDATE EXCLUSIVE，200 ms 会使它们反复失败；依靠 6.6.4 的长事务预检，等待期间每 30 秒在迁移状态中报告阻塞会话 |
| online 步骤的连接 | CIC 不能在事务块中执行，因此按第 4.2.3 节的唯一例外处理：在从 migrator 池独占取出的连接上使用会话级 `SET ROLE zeokeel_app_<key>_owner`、`SET row_security = off`、`SET lock_timeout = 0`、`SET statement_timeout = 0`，语句结束后立即 `RESET ALL; RESET ROLE;` 再归还连接；重置失败时关闭该连接。`VALIDATE CONSTRAINT` 可以在事务中执行，使用同样的超时值（`SET LOCAL`） |
| CIC 失败 | 留下的 `indisvalid = false` 索引**立即** `DROP INDEX CONCURRENTLY IF EXISTS`，然后重试或暂停。失败的唯一索引 CIC 留下的 INVALID 索引仍会对新写入强制唯一，必须立即删除 |
| 回填批事务 | `SET LOCAL ROLE zeokeel_app_<key>_migrator`；`SET LOCAL row_security = off`（第 4.2.3 节）；`SET LOCAL lock_timeout = '1s'`；`SET LOCAL statement_timeout = '30s'`。超时的批次跳过，下一轮再处理 |
| switch 事务中的表加锁顺序 | 按表 OID 升序，用 `LOCK TABLE … IN ACCESS EXCLUSIVE MODE` 显式加锁后再执行 DDL |
| switch 事务的大小 | 改名、删除、改类型、RLS 变更必须全部位于最后一个 switch 事务（该事务写快照并发布）；前面的 switch 事务只能包含对旧运行时兼容的变更（默认值、汇总函数、BI 视图）。若最后一个事务涉及的表超过 10 张，仍在一个事务中执行，并把 `lock_timeout` 重试上限（本表第 2 行）可能使迁移暂停计入计划风险说明 |

### 6.8.2 每步的幂等检查

每个步骤在 `migration_step.done_check` 中记录 "如何判断已完成"，续跑时先检查：

| 步骤 | 完成条件 |
|---|---|
| 事务型步骤（expand / switch / contract / purge） | 步骤状态与 DDL 在同一事务中写入 `migration_step.status = 'done'`，事务提交即完成 |
| CIC | 索引存在且 `pg_index.indisvalid = true`。存在但 `indisvalid = false` 时先 `DROP INDEX CONCURRENTLY` 再重建 |
| `swap_index` | 原名索引有效且临时索引 `<索引名>_zkn` 不存在（交换已提交）；临时索引与原名索引都不存在时报错暂停。撤销：把原名改回临时名并按旧定义 `CREATE INDEX IF NOT EXISTS` 原索引。预演中与 CIC 一样去掉 `CONCURRENTLY` |
| VALIDATE | `pg_constraint.convalidated = true` |
| 备份 | 备份表存在且 `migration_step.progress.done = true`；否则 `TRUNCATE` 备份表后重新复制 |
| 回填 | `migration_step.progress.done = true` |

## 6.9 新增 NOT NULL（已有列）

NOT NULL 约束可以 `NOT VALID`（PG 19，见第 2.1.1 节）。`ADD CONSTRAINT … NOT VALID` 短暂持有 ACCESS EXCLUSIVE、不扫描表；`VALIDATE CONSTRAINT` 持有 SHARE UPDATE EXCLUSIVE，扫描表但不阻塞读写。

1. **preflight**：统计 NULL 行数；DSL 没有默认值且存在 NULL 时，计划被阻止。
2. **expand**（一个事务）：安装过渡触发器 `BEFORE INSERT OR UPDATE`：`NEW.<col>` 为 NULL 时设为 DSL 给出的默认值（旧版本运行时的写入也会经过它）；然后 `ALTER TABLE … ADD CONSTRAINT nn_… NOT NULL <col> NOT VALID`。此后新写入的行都满足约束。
3. **online**：以 `zeokeel_app_<key>_migrator` 回填存量 NULL（6.11.2）。
4. **online**：`ALTER TABLE … VALIDATE CONSTRAINT nn_…`（6.8.1 的 online 设置）。
5. **switch**：发布。不需要任何 `SET NOT NULL` 收尾：`VALIDATE` 之后约束即为有效的 NOT NULL。
6. **contract**：删除过渡触发器。

```sql
-- expand（示例：opportunity.region，字段短码 c3d4e5f6g7，迁移短码 2v4x6z8b1c，默认值 'east'）
CREATE FUNCTION app_crm_sys.tg_t9q2w7e4r5_2v4x6z8b1c() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
  IF NEW.region IS NULL THEN
    NEW.region := 'east';
  END IF;
  RETURN NEW;
END
$$;
CREATE TRIGGER tg_t9q2w7e4r5_2v4x6z8b1c BEFORE INSERT OR UPDATE ON app_crm.opportunity
  FOR EACH ROW EXECUTE FUNCTION app_crm_sys.tg_t9q2w7e4r5_2v4x6z8b1c();
ALTER TABLE app_crm.opportunity
  ADD CONSTRAINT nn_t9q2w7e4r5_c3d4e5f6g7 NOT NULL region NOT VALID;

-- online
ALTER TABLE app_crm.opportunity VALIDATE CONSTRAINT nn_t9q2w7e4r5_c3d4e5f6g7;
```

## 6.10 发布与运行时切换

**快照号**与 **DSL 版本号**是两个序列（第 00 章（README）术语）：`current_state.snapshot_no` 每次写入新快照 +1（包括发布、回填完成导致的 `Transition` 变化、漂移接受）；`current_state.published_version_no` 每次发布 DSL +1。

1. switch 的最后一个事务中：插入新的 `schema_snapshot`；`current_state.snapshot_no` + 1，`published_version_no` 设为新版本号；草稿行 `dsl_version.status` 改为 `published` 并赋 `version_no`，原 `published` 行改为 `superseded`；执行 `NOTIFY zeokeel_events, '{"type":"dsl_published","app":"crm","snapshot":42}'`。NOTIFY 在事务提交时才投递，与发布原子绑定。只改快照、不发布 DSL 时（回填完成、漂移接受），`type` 为 `snapshot_changed`。
2. 每个实例的 listen 连接收到通知后：重新加载该应用的快照、重建能力注册表快照、调用 runtime 池与 worker 池的 `Reset()`，更新 `platform.instance.loaded`。
3. 兜底：每个实例每 30 秒读取所有应用的 `current_state.snapshot_no` 与 `platform.app.status`，发现变化则同样重新加载（状态变化按第 4.3 节 `app_status` 处理）。
4. 每个**写事务**开始时读取 `current_state.snapshot_no`（与业务 SQL 在同一事务中），与请求绑定的快照不一致时：放弃当前事务，重新加载，**整笔重试一次**。
5. 仍可能出现的竞态（读到旧版本号后 switch 提交）只会导致以下错误之一，统一触发 "重新加载 + 整笔重试一次"：
   - `42703` undefined_column
   - `42P01` undefined_table
   - `0A000` feature_not_supported（cached plan must not change result type）
   - `42804` datatype_mismatch

   由于**禁止重用物理名**，旧版本 SQL 不会静默写入错误的列。
6. 外部副作用一律通过 outbox 在提交后执行（第 11 章），因此整笔重试不会产生重复的副作用。

## 6.11 回填

### 6.11.1 计算字段（发布后）

1. 发布后，新版本运行时写入时计算新公式与汇总，并把 `_calc_rev` 设为表的新 `CalcRev`。
2. 回填任务以 `zeokeel_app_<key>_migrator`（6.8.1 回填批事务设置）按主键 keyset 分页扫描：
   ```sql
   SELECT id, row_version, <依赖字段> FROM app_crm.opportunity
    WHERE _calc_rev < $rev AND id > $cursor ORDER BY id LIMIT 500;
   ```
   - 汇总字段：对本批每个父记录按 ID 升序调用汇总函数 `SELECT app_crm_sys.rollup_<对象短码>_<字段短码>($id)`（第 7.7 节），再重新读取该行。
   - 公式字段：在 Go 中按依赖顺序计算（包括依赖汇总字段的公式）后写回：
   ```sql
   UPDATE app_crm.opportunity SET total = $v, _calc_rev = $rev
    WHERE id = $id AND row_version = $ver;
   ```
   影响 0 行（期间被修改）则跳过，因为修改它的新版本运行时已经算过；如果修改者是旧版本运行时，`_calc_rev` 仍然是旧值，下一轮会再扫到。只有汇总、没有公式变化的行同样执行这条 UPDATE，只为推进 `_calc_rev`。
   **注意**：回填更新不递增 `row_version`、不更新 `updated_at`、不写变更历史、不触发自动化。
3. 一轮扫描结束后，检查 `platform.instance`：所有 `last_seen` 在 30 秒内的实例的 `loaded[app] ≥ 新快照号`。满足则再扫一轮，没有剩余行时把字段的 `Transition` 改为 `active`（写入新快照，快照号 + 1，不发布 DSL 版本）；不满足则等待 10 秒后重试。
4. 字段处于 `backfilling` 状态时：
   - `get` 能力对 `_calc_rev` 落后的行现场计算后返回；
   - `query` / `aggregate` 以及批量操作的 `filter` **拒绝**按该字段过滤、排序、聚合，返回 `unavailable`（503，第 10.5.1 节），提示 "字段正在回填，预计完成时间 …"。
5. 批大小 500，批间休眠 50ms（配置项 `migration.backfill_batch`、`migration.backfill_sleep`）。

### 6.11.2 发布前回填（NOT NULL、枚举映射）

同样的 keyset 分页，以 `zeokeel_app_<key>_migrator` 执行。过渡触发器已经保证新写入满足要求，因此一轮扫描即可。

NOT NULL（6.9）：

```sql
UPDATE app_crm.opportunity SET region = 'east'
 WHERE id = ANY($1::uuid[]) AND region IS NULL;
```

删除枚举选项（`$2` 为被删除的选项数组；映射为空时 `THEN NULL`）：

```sql
UPDATE app_crm.opportunity
   SET stage = CASE stage WHEN 'lost_old' THEN 'lost' WHEN 'paused' THEN 'negotiating' END
 WHERE id = ANY($1::uuid[]) AND stage = ANY($2::text[]);
```

multienum 用 `array_replace`（映射为空时用 `array_remove`），替换后去重并保持首次出现的顺序：

```sql
UPDATE app_crm.opportunity
   SET tags = ARRAY(SELECT v
                      FROM unnest(array_replace(array_replace(tags, 'vip_old', 'vip'), 'kp', 'key_account'))
                           WITH ORDINALITY AS u(v, n)
                     GROUP BY v ORDER BY min(n))
 WHERE id = ANY($1::uuid[]) AND tags && $2::text[];
```

删除枚举选项的过渡触发器在 `BEFORE INSERT OR UPDATE` 中对 `NEW.<col>` 做同样的映射。

## 6.12 回收站

- 删除字段：列上的约束、默认值、索引的定义写入 `trash.removed_constraints`，然后删除它们，再把列改名为 `_trash_<字段短码>`。
- 删除对象：先删除指向它的 FK 和它的所有 FK（定义写入 `trash.removed_constraints`），再 `ALTER TABLE … SET SCHEMA app_<key>_trash`。
- `zeokeel_app_<key>_rw`、`zeokeel_app_<key>_bi` 对 `app_<key>_trash` 没有任何权限；回收站中的列在 BI 视图中不出现。
- **恢复**（P1）：`<app>.trash.restore`，作为一次迁移执行（`migration.kind = trash_restore`，风险按计划计算，能力本身 medium / none）：
  1. 把登记的 `definition` 插回当前发布的 DSL（字段插回所在对象的 `spec.schema.properties`，对象作为新资源追加），按第 5.16 节校验；原名不可用（已被其他稳定 ID 使用或保留）时返回 `conflict`。
  2. 字段：以 "表中有名为 `_trash_<字段短码>`、没有任何约束的列" 为当前结构，与恢复后的目标模型比较，得到与正常迁移相同的步骤：约束、默认值、自动索引与外键的重建（含预检：悬空引用、空值）在原列上进行，switch 中改名回原名。`removed_constraints` 中与 DSL 对应的约束因此全部重建；随字段一起从 `spec.indexes` 删除的对象级索引不在恢复后的 DSL 中，不重建（需要时在 DSL 中重新添加）。
  3. 对象：expand 最前把表 `SET SCHEMA` 移回 `app_<key>`（旧运行时不引用该名字，因此与旧运行时兼容），在 expand 中重建它自己的外键（`ADD CONSTRAINT` 校验存量行）。**指向它的引用字段一并恢复：** 与该对象由同一次迁移（同一 `migration_id`）登记进回收站、DSL 片段的 `x-zeokeel-ref.object` 为该对象、所在对象仍存在且原名未被当前字段占用的字段登记，按第 2 条一起恢复（同一次迁移、同一个新 DSL 版本，各登记都在 switch 中置为 `restored`）；这些字段的外键预检时引用的表尚在回收站，因此不做悬空预检，`NOT VALID` 添加后照常 `VALIDATE`。其他迁移删除的、所在对象已删除的或原名已被占用的引用字段不自动恢复，需分别恢复（原名被占用时先改名或清理）。
  4. switch 中发布含恢复内容的新 DSL 版本，登记置为 `restored`。
  删除期间新增的行在该列为 NULL；原来有 NOT NULL 时按 DSL 默认值回填（6.9），没有默认值且存在 NULL 时预检阻止。
- **清理**：`purge_after`（= 删除时间 + `retention.trashDays`）到期后由定时任务物理删除（`DROP TABLE` / `ALTER TABLE … DROP COLUMN`）。定时清理是一次迁移（占用迁移权），风险为低，不需要确认。到期前手动清理（`<app>.trash.purge`）风险为高（6.15）。
- 记录级回收站（软删除的记录）不在本节，见第 7.8 节。

## 6.13 回滚

- 回滚到旧版本 = 一次新的正向迁移：目标为旧版本的 DSL。
- MVP 中，回滚计划**不会**自动从回收站恢复数据。被删除的字段在回滚后作为新字段重新创建（空值），**使用新的稳定 ID**（不与回收站中的列共用 ID）；计划中明确提示 "可在回收站中手动恢复"。
- 若被删除字段的原名仍被回收站保留（6.5 第 3 条），回滚计划校验失败，提示可选做法：先用 `<app>.trash.restore` 恢复原列（P1）；或在回滚目标 DSL 中为该字段换一个 api_name；或清理回收站中的该列（`<app>.trash.purge`）后再回滚。
- P2：回滚计划逐字段给出选择（反向转换 / 恢复回收站），作为高风险确认项。
- 回滚到某个历史版本的操作入口见第 6.21 节（`<app>.dsl.rollback`，ADR-097）。

## 6.14 漂移检测

introspect 读取应用四个 schema 的实际结构，与快照比较：

| 差异 | 处理 |
|---|---|
| 托管的表、列、约束、索引、策略、触发器、函数、BI 视图缺失或定义不同 | 阻止迁移 |
| 多出的索引（名称不以 `pk_`、`ix_`、`ux_`、`gx_` 开头） | 允许，报告为非托管对象 |
| 多出的表、列 | 允许，报告；与目标模型中的新名字冲突时阻止 |

检查与修复（需要应用管理员确认，风险见 6.15）：

- `<app>.migration.drift_check`：执行检测并返回差异。
- `<app>.migration.drift_accept`：以实际结构为准修复快照（只允许 "多出" 和 "索引定义不同" 两类差异），写入新快照。
- `<app>.migration.drift_repair`：按快照修复数据库（生成一次迁移）。

## 6.15 状态与能力

迁移状态机：`planned → approved → running → (paused ⇄ running) → completed`；任何非终态都可以 `→ aborted`；`running → failed → running`（续跑）。

**中止（`<app>.migration.abort`）：** 只允许 `approved`、`paused`、`failed` 且发布步骤尚未执行的迁移（已发布的只能续跑；`running` 时返回 `conflict`，等其暂停或失败）。中止在一个事务中（以 `zeokeel_app_<key>_owner`，6.8.1 的 DDL 锁超时）完成：

1. 按序号**倒序**执行已开始步骤（状态不是 `pending` / `skipped`；CIC 步骤总是执行，因为中断的 CIC 可能留下 INVALID 索引）的撤销语句。撤销语句在生成计划时随步骤写入 `migration.plan`（`steps[].undo`），全部幂等：

   | 步骤 | 撤销 |
   |---|---|
   | 建表 | `DROP TABLE IF EXISTS` |
   | 加列 | `ALTER TABLE IF EXISTS … DROP COLUMN IF EXISTS` |
   | 新增外键、`NOT VALID` NOT NULL | `DROP CONSTRAINT IF EXISTS` |
   | expand 中删除旧外键（外键重新定义） | 删除新外键后按旧定义重建 |
   | 过渡触发器 | 删除触发器与函数 |
   | CIC | `DROP INDEX IF EXISTS` |
   | online 中删除索引 | `CREATE INDEX IF NOT EXISTS`（非并发，短暂阻塞写入） |
   | 恢复对象时移回的表 | `SET SCHEMA app_<key>_trash` |

2. 置为 `aborted`，释放迁移权（`fencing_token + 1`，使仍在运行的执行器在下一步检查时停止）。

中止后数据库结构与当前快照一致（没有漂移）。不撤销的内容：发布前回填写入的数据（NOT NULL 默认值、枚举映射；高风险迁移在回填前已有备份表，6.16）；备份表留在回收站中按期清理。草稿保持 `draft`。

风险与确认与第 10.1.2 节一致：

| 能力 | 风险 | 确认 | 重新认证 |
|---|---|---|---|
| `<app>.dsl.draft.plan` | low | none | 否 |
| `<app>.dsl.publish` | 计划风险，最低 medium、最高 high（6.6.1） | human | 否 |
| `<app>.migration.get` / `list` | low | none | 否 |
| `<app>.migration.resume` / `abort` | 该迁移的风险（`migration.risk`），最低 medium：发布、恢复迁移最高 high；`drift_repair` 迁移为 critical | human | critical 时是 |
| `<app>.migration.drift_check` | low | none | 否 |
| `<app>.migration.drift_accept` | high | human | 否 |
| `<app>.migration.drift_repair` | critical | human | 是 |
| `<app>.dsl.alias.expire` | low | none | 否 |
| `<app>.trash.list` | low | none | 否 |
| `<app>.trash.restore`（P1） | medium | none | 否 |
| `<app>.trash.purge`（到期前手动清理） | high | human | 否 |
| `<app>.bi.credentials.reset`（P1，6.18） | high | human | 否 |

## 6.16 备份

- 计划风险为高（或以上）的迁移，在 online 阶段、第一个会修改该表的事务之前，备份涉及的**小表**：
  1. 以 `zeokeel_app_<key>_owner` 建表：
     ```sql
     CREATE TABLE app_crm_trash.bak_2v4x6z8b1c_t9q2w7e4r5
       (LIKE app_crm.opportunity INCLUDING DEFAULTS);
     ```
  2. 以 `zeokeel_app_<key>_migrator`（BYPASSRLS）复制数据：
     ```sql
     INSERT INTO app_crm_trash.bak_2v4x6z8b1c_t9q2w7e4r5 SELECT * FROM app_crm.opportunity;
     ```
- 备份反映复制时刻的数据；复制之后到 switch 之间的写入不在备份中，计划的中文说明必须注明。
- 大表：计划中要求勾选 "已确认存在外部备份"（`migration.options.externalBackupConfirmed`），否则不允许执行。
- 备份表登记在 `trash`（`kind = 'backup'`），按 `retention.trashDays` 清理。

## 6.17 系统表结构

本节给出迁移引擎使用的 `app_<key>_sys` 系统表的完整 DDL（第 4.6 节索引）。表属主为 `zeokeel_app_<key>_owner`；`zeokeel_app_<key>_rw` 对 `dsl_version`、`migration` 有 `SELECT, INSERT, UPDATE`（草稿保存、发布写计划、续跑与中止改状态，6.6.1 第 7 步），对其余表只有 `SELECT`（第 4.6 节）；`zeokeel_app_<key>_migrator` 有 DML。

```sql
-- DSL 版本与草稿（第 5.3.3 节）
CREATE TABLE app_<key>_sys.dsl_version (
  id            uuid PRIMARY KEY,
  version_no    int UNIQUE,                -- DSL 版本号；草稿为 NULL，发布时 = 上一个版本号 + 1
  parent_no     int,                       -- 草稿基于的已发布版本号；首次发布前为 NULL
  status        text NOT NULL,             -- draft | published | superseded | discarded
  content       jsonb NOT NULL,            -- 规范化 JSON：{"resources": [...]}，按 (kind, metadata.name) 排序
  sources       jsonb NOT NULL,            -- {"<资源稳定 ID>": "<原始 YAML 文本>"}：保留注释与键顺序，编辑器回写与导出使用
  content_hash  text NOT NULL,             -- content 的 SHA-256
  migration_id  text,                      -- 发布它的迁移
  created_by    uuid NOT NULL,
  created_at    timestamptz NOT NULL,
  updated_by    uuid NOT NULL,
  updated_at    timestamptz NOT NULL,
  published_by  uuid,
  published_at  timestamptz,
  CHECK (status IN ('draft', 'published', 'superseded', 'discarded')),
  CHECK ((status = 'draft') = (version_no IS NULL) OR status = 'discarded')
);
-- 每个应用同时最多一个草稿
CREATE UNIQUE INDEX ux_dsl_version_draft ON app_<key>_sys.dsl_version (status) WHERE status = 'draft';

-- 物理结构快照
CREATE TABLE app_<key>_sys.schema_snapshot (
  snapshot_no     bigint PRIMARY KEY,      -- 快照号
  dsl_version_no  int,                     -- 生成该快照时的 DSL 版本号（回填完成、漂移接受沿用当时的版本号）
  migration_id    text,                    -- 产生该快照的迁移；无则为 NULL
  reason          text NOT NULL,           -- provision | publish | backfill_done | drift_accept | alias_expiry
  model           jsonb NOT NULL,          -- 物理模型（6.3）
  created_at      timestamptz NOT NULL
);

-- 当前状态与迁移权（单行）
CREATE TABLE app_<key>_sys.current_state (
  singleton             boolean PRIMARY KEY DEFAULT true CHECK (singleton),
  snapshot_no           bigint NOT NULL REFERENCES app_<key>_sys.schema_snapshot (snapshot_no),
  published_version_no  int,               -- 当前发布的 DSL 版本号；首次发布前为 NULL
  open_migration_id     text,              -- 持有迁移权的迁移（6.7）
  fencing_token         bigint NOT NULL DEFAULT 0,
  updated_at            timestamptz NOT NULL
);

-- 迁移
CREATE TABLE app_<key>_sys.migration (
  id                text PRIMARY KEY,      -- mig_ + ULID（6.4）
  kind              text NOT NULL,         -- publish | trash_restore | trash_purge | drift_repair
  status            text NOT NULL,         -- planned | approved | running | paused | failed | completed | aborted
  draft_id          uuid REFERENCES app_<key>_sys.dsl_version (id),
  from_version_no   int,
  to_version_no     int,
  from_snapshot_no  bigint NOT NULL,
  to_snapshot_no    bigint,
  plan              jsonb NOT NULL,        -- 6.6.1 第 7 步
  plan_text         text NOT NULL,         -- 计划的中文说明
  risk              text NOT NULL,         -- low | medium | high | critical
  options           jsonb NOT NULL DEFAULT '{}',
                                           -- {"maintenance": bool, "externalBackupConfirmed": bool,
                                           --  "enumMappings": {...}, "lossyChoices": {...}, "using": {"<字段 ID>": "<CEL>"}}
  fencing_token     bigint,                -- 抢占迁移权时取得（6.7）
  phase             text,                  -- 当前阶段（6.8）
  blocked_by        jsonb,                 -- 暂停原因：阻塞会话的 pid、query、xact_start
  error             text,
  created_by        uuid NOT NULL,
  created_at        timestamptz NOT NULL,
  approved_by       uuid,
  approved_at       timestamptz,
  started_at        timestamptz,
  finished_at       timestamptz,
  CHECK (status IN ('planned', 'approved', 'running', 'paused', 'failed', 'completed', 'aborted')),
  CHECK (risk IN ('low', 'medium', 'high', 'critical'))
);
CREATE INDEX ix_migration_created ON app_<key>_sys.migration (created_at DESC);

-- 迁移步骤
CREATE TABLE app_<key>_sys.migration_step (
  migration_id  text NOT NULL REFERENCES app_<key>_sys.migration (id),
  seq           int NOT NULL,              -- 拓扑排序后的序号
  phase         text NOT NULL,             -- expand | online | switch | backfill | contract | purge
  txn_group     int,                       -- 同组步骤在一个事务中执行；online、回填为 NULL
  kind          text NOT NULL,             -- create_table | add_column | cic | validate | backup | backfill | rename | ...
  statements    text[] NOT NULL DEFAULT '{}',  -- 生成的 SQL（回填步骤为空，参数见 progress）
  done_check    jsonb NOT NULL,            -- 6.8.2
  status        text NOT NULL,             -- pending | running | done | failed | skipped
  progress      jsonb,                     -- 备份、回填：{"cursor": "<uuid>", "rows": 12000, "total": 50000, "done": false}（total 为表行数估计）
  attempts      int NOT NULL DEFAULT 0,
  last_error    text,
  started_at    timestamptz,
  finished_at   timestamptz,
  PRIMARY KEY (migration_id, seq)
);

-- 回收站（字段、对象、备份表）
CREATE TABLE app_<key>_sys.trash (
  id                   uuid PRIMARY KEY,
  kind                 text NOT NULL,      -- column | table | backup
  object_id            text NOT NULL,      -- 对象稳定 ID
  field_id             text,               -- kind = column 时为字段稳定 ID
  original_name        text NOT NULL,      -- 原表名或列名
  trash_name           text NOT NULL,      -- _trash_<字段短码> / app_<key>_trash 中的表名 / bak_<迁移短码>_<对象短码>
  removed_constraints  jsonb NOT NULL DEFAULT '[]',  -- 删除前的约束、默认值、索引、FK 定义（DDL 与结构化描述）
  definition           jsonb,              -- 删除时字段或对象的 DSL 片段，用于恢复
  migration_id         text NOT NULL,
  deleted_by           uuid NOT NULL,
  deleted_at           timestamptz NOT NULL,
  purge_after          timestamptz NOT NULL,   -- deleted_at + retention.trashDays
  status               text NOT NULL,      -- trashed | restored | purged
  restored_at          timestamptz,
  purged_at            timestamptz,
  CHECK (kind IN ('column', 'table', 'backup')),
  CHECK (status IN ('trashed', 'restored', 'purged'))
);
CREATE INDEX ix_trash_purge ON app_<key>_sys.trash (purge_after) WHERE status = 'trashed';
```

- 应用创建时（6.19）插入快照号 0（空模型，`reason = 'provision'`）和 `current_state` 的唯一一行（`snapshot_no = 0`，`published_version_no` 为空）。
- 迁移中止或失败后被中止时，对应草稿保持 `draft`，可修改后重新发布。

## 6.18 BI 视图

`Application.spec.bi.enabled: true` 时生成（P1）。

| 项目 | 规则 |
|---|---|
| schema | `app_<key>_bi`，首次开启时在 switch 事务中由 `zeokeel_migrator` 创建（`AUTHORIZATION zeokeel_app_<key>_owner`） |
| 视图名 | 对象：`app_<key>_bi.<对象 api_name>`；multiref 中间表：`app_<key>_bi.<对象 api_name>__<字段 api_name>`（列 `source_id`、`target_id`）；总长超过 63 字节时 DSL 校验第 4 步失败，提示缩短名称（PG 会静默截断超长名称） |
| 列 | 系统列 `id`、`created_at`、`created_by`、`updated_at`、`updated_by`、`owner_id`，加全部业务字段；列名 = 字段 api_name；`_trash_` 列不出现 |
| 敏感字段 | `x-zeokeel-sensitive: true` 的字段默认排除；对象级键 `spec.bi.includeSensitive: [<字段名>]`（第 5.5.9 节）显式列出的除外。`x-zeokeel-encrypted` 的字段与 `_bidx_` 列一律排除（第 5.5.10 节） |
| 行 | `WHERE deleted_at IS NULL`；中间表视图只含源记录与目标记录都未软删除的行（`WHERE EXISTS (… s.id = m.source_id AND s.deleted_at IS NULL) AND EXISTS (… t.id = m.target_id AND t.deleted_at IS NULL)`） |
| 重建 | switch 阶段：列集合（按列比较列名、字段稳定 ID、类型）只是在末尾追加时 `CREATE OR REPLACE VIEW`；其他变化（删列、改名、改类型、调整顺序、对象稳定 ID 变化）在同一事务中 `DROP VIEW` + `CREATE VIEW` + `GRANT`；对象删除时 `DROP VIEW`；关闭 BI 时删除全部视图（schema 保留）。视图依赖其引用的列与表，因此 `DROP VIEW` 在本事务的表结构变更（删列、改类型、删表、移入回收站）**之前**执行，`CREATE` / `CREATE OR REPLACE` / `GRANT` 在其**之后**执行；两段都以 `SET LOCAL ROLE zeokeel_app_<key>_owner` 执行。开启 BI 时每次发布都在 CREATE 前执行一次幂等的 "建 schema、建登录角色、授 USAGE"（已存在则跳过） |
| 列顺序 | 系统列（上一行的 6 列）在前，业务列按 DSL 字段顺序；`multiref` 不在对象视图中（见中间表视图），`multifile` 无列 |
| 改名 | 视图列名随字段改名而改变，计划的中文说明必须列出受影响的 BI 视图与列，提示 BI 用户调整报表 |
| 权限 | `zeokeel_app_<key>_bi`：`USAGE ON SCHEMA app_<key>_bi`、视图的 SELECT；对 `app_<key>`、`app_<key>_sys`、`app_<key>_trash` 没有任何权限 |

- 视图以属主 `zeokeel_app_<key>_owner` 的权限读取业务表。该角色具有 BYPASSRLS（第 4.2.2 节），`FORCE ROW LEVEL SECURITY` 对它不生效，视图读取全部行，行范围由视图定义（`WHERE deleted_at IS NULL`）限定，不需要额外的 RLS 策略：

```sql
-- switch 事务中；建 schema 以 zeokeel_migrator 本身执行（需要 CREATE ON DATABASE）
CREATE SCHEMA app_crm_bi AUTHORIZATION zeokeel_app_crm_owner;
SET LOCAL ROLE zeokeel_app_crm_owner;
GRANT USAGE ON SCHEMA app_crm_bi TO zeokeel_app_crm_bi;

CREATE VIEW app_crm_bi.opportunity AS
SELECT id, created_at, created_by, updated_at, updated_by, owner_id,
       name, stage, total, close_date
  FROM app_crm.opportunity
 WHERE deleted_at IS NULL;
GRANT SELECT ON app_crm_bi.opportunity TO zeokeel_app_crm_bi;
```

  `zeokeel_app_<key>_owner` 为 NOLOGIN，只能通过 `zeokeel_migrator`（本身具有 BYPASSRLS）的 `SET ROLE` 使用，因此 owner 的 BYPASSRLS 不扩大任何登录角色的权限。
- **登录角色**：首次开启 BI 时由 `zeokeel_migrator` 执行 `CREATE ROLE zeokeel_bi_<key> LOGIN CONNECTION LIMIT 5 IN ROLE zeokeel_app_<key>_bi`（成员关系 `INHERIT TRUE`；无密码，重置密码前无法登录；第 4.2.4 节）。
- **密码**：由能力 `<app>.bi.credentials.reset`（high、human）生成：平台生成 32 字节随机密码，在客户端计算 SCRAM-SHA-256 校验串，经迁移器连接池执行 `ALTER ROLE zeokeel_bi_<key> PASSWORD '<SCRAM>'`（需要 CREATEROLE 与 ADMIN OPTION，运行时不具备；明文不出现在 SQL 与服务器日志中），在确认页上**只显示一次**明文；平台不保存明文。重置会使旧密码立即失效。结果为 `{username: "zeokeel_bi_<key>", password, schema: "app_<key>_bi"}`；密码为 32 字节随机数的 base64url（无填充，43 字符）。登录角色不存在（应用未开启过 BI）时返回 `invalid_input`。
- BI 视图对 BI 用户不做应用层的行级、字段级权限裁剪；开启 BI 的风险为高，计划的中文说明必须写明。

## 6.19 应用的创建与删除

### 6.19.1 创建（`provisioning`）

`platform.app.create`（medium，第 10.13 节；v2 起应用构建者也可调用，第 8.11 节）校验应用 key（第 00 章（README）保留名、第 4.2 节长度），插入 `platform.app`（`status = 'provisioning'`，v2 另写 `description`、`origin`），并入队任务 `app.provision`（`unique_key = app.provision:<应用 ID>`）。

v2 输入 `stage`（`published` 默认 | `draft`）与 `testEnv`（默认 `stage = draft` 时为 true，否则 false）：

| `stage` | 第 6 步首次发布的内容 | 模板 DSL 去向 | `launched_at` | 测试环境 |
|---|---|---|---|---|
| `published`（默认，v1 行为） | 模板 DSL（无模板时为空白 `Application`） | 已发布 | 第 7 步时置为 `now()` | `testEnv: true` 时在第 7 步后入队创建 |
| `draft`（新建向导使用，第 14.6 节） | 空白 `Application`（`metadata.name` = key，`title` = `name`，`description` = 输入的描述前 1024 字符） | 改写 key 后保存为**草稿**（不发布） | 保持 NULL（"构建中"），首次发布到正式版时设置（第 6.20.7 节） | 总是在第 7 步后入队创建，并应用草稿（第 6.20.2 节） |

任务用迁移器连接池执行以下步骤；每一步执行前检查目标是否已存在（`pg_roles`、`pg_namespace`、`pg_class`、系统表中的行），已存在则跳过，因此任务失败后可以从头续跑；进度写入 `platform.job.progress`。

**共享对象授权串行化（ADR-033）。** 第 1 步（建角色与成员关系，一个事务）、第 3 步，以及第 6.19.2 节第 4 步（撤销运行时成员关系）、第 5 步末尾撤销平台授权的事务、第 6 步（删除角色）会修改所有应用共享的对象（`platform` schema 与平台表的 ACL、`zeokeel_runtime` / `zeokeel_migrator` 的成员关系）。PG 对同一对象的并发 ACL 更新报 `tuple concurrently updated`（XX000）而不等待，多个应用或正式版与测试环境同时创建 / 删除时会随机失败；因此这些事务开头先取事务级咨询锁 `pg_advisory_xact_lock(hashtextextended('zeokeel:shared-acl', 0))`，提交或回滚时释放。正式版与测试环境（`<sk>` 代入）相同。

1. **建角色**（`zeokeel_migrator`；创建者自动获得 ADMIN OPTION）：

```sql
CREATE ROLE zeokeel_app_crm_owner NOLOGIN BYPASSRLS;     -- 外键添加与 VALIDATE 在 FORCE RLS 下需要（第 4.2.2 节）
CREATE ROLE zeokeel_app_crm_migrator NOLOGIN BYPASSRLS;
CREATE ROLE zeokeel_app_crm_rw NOLOGIN;
CREATE ROLE zeokeel_app_crm_bi NOLOGIN;
GRANT zeokeel_app_crm_owner, zeokeel_app_crm_migrator TO zeokeel_migrator WITH INHERIT FALSE, SET TRUE;
GRANT zeokeel_app_crm_rw TO zeokeel_runtime WITH INHERIT FALSE, SET TRUE;
```

2. **建 schema**（`zeokeel_migrator`，具有 `CREATE ON DATABASE`）：

```sql
CREATE SCHEMA app_crm AUTHORIZATION zeokeel_app_crm_owner;
CREATE SCHEMA app_crm_sys AUTHORIZATION zeokeel_app_crm_owner;
CREATE SCHEMA app_crm_trash AUTHORIZATION zeokeel_app_crm_owner;
```

   `app_<key>_bi` 在首次开启 BI 时创建（6.18）。

3. **授权**（产生且只产生第 4.2.4 节表中的授权）：

```sql
BEGIN;
SET LOCAL ROLE zeokeel_app_crm_owner;
GRANT USAGE ON SCHEMA app_crm, app_crm_sys TO zeokeel_app_crm_rw;
GRANT USAGE ON SCHEMA app_crm, app_crm_sys, app_crm_trash TO zeokeel_app_crm_migrator;
GRANT CREATE ON SCHEMA app_crm_sys TO zeokeel_app_crm_migrator;          -- 汇总函数（第 7.7 节）
ALTER DEFAULT PRIVILEGES IN SCHEMA app_crm
  GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO zeokeel_app_crm_rw, zeokeel_app_crm_migrator;
ALTER DEFAULT PRIVILEGES IN SCHEMA app_crm_sys, app_crm_trash
  GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO zeokeel_app_crm_migrator;
ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC;
SET LOCAL ROLE zeokeel_app_crm_migrator;
ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC;
SET LOCAL ROLE zeokeel_platform_owner;
GRANT USAGE ON SCHEMA platform TO zeokeel_app_crm_rw, zeokeel_app_crm_owner;
GRANT SELECT ON platform.user_closure, platform.department_closure,
                platform.user_department, platform.group_member TO zeokeel_app_crm_rw;
GRANT INSERT, SELECT (unique_key, status) ON platform.job TO zeokeel_app_crm_rw;
GRANT SELECT, INSERT, UPDATE ON platform.quota_usage TO zeokeel_app_crm_rw;
COMMIT;
```

   - 函数的 PUBLIC EXECUTE 是全局默认权限，按 schema 的 `ALTER DEFAULT PRIVILEGES … IN SCHEMA … REVOKE` 无法撤销，因此对 owner 与 migrator 两个建函数的角色执行不带 `IN SCHEMA` 的撤销（第 4.2.2 节）。
   - `app_<key>_sys` 中各表对 `zeokeel_app_<key>_rw` 的权限按第 4.6 节逐表 `GRANT`（**禁止**用默认权限，第 4.2.2 节），在第 4 步建表的同一事务中执行；除 rw 与 migrator 外不向任何角色授予系统表权限（第 4.6 节）。
4. **系统表与函数**（`zeokeel_app_<key>_owner`）：创建第 4.6 节列出的全部系统表（含 6.17）、分区表的当前与未来 3 个月分区；插入快照号 0 与 `current_state` 初始行；创建银行家舍入函数 `round_half_even`（第 8.6 节 `round(x, n)` 的翻译目标，RLS 策略、汇总过滤与 `USING` 表达式依赖它，因此必须先于任何业务表与策略存在）：

```sql
SET LOCAL ROLE zeokeel_app_crm_owner;
CREATE FUNCTION app_crm_sys.round_half_even(x numeric, n int) RETURNS numeric
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE SET search_path = pg_catalog, pg_temp AS $$
  SELECT CASE
           WHEN abs(x * power(10::numeric, n) - trunc(x * power(10::numeric, n))) = 0.5
             THEN round((trunc(x * power(10::numeric, n))
                         + CASE WHEN trunc(x * power(10::numeric, n)) % 2 = 0 THEN 0 ELSE sign(x) END)
                        / power(10::numeric, n), greatest(n, 0))
           ELSE round(x, n)
         END
$$;
REVOKE ALL ON FUNCTION app_crm_sys.round_half_even(numeric, int) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_crm_sys.round_half_even(numeric, int) TO zeokeel_app_crm_rw, zeokeel_app_crm_migrator;
```

   属主为 `zeokeel_app_<key>_owner`（不是 `SECURITY DEFINER`）；`EXECUTE` 只授予 `zeokeel_app_<key>_rw`（RLS 策略求值）与 `zeokeel_app_<key>_migrator`（汇总函数以其身份执行，汇总过滤可能含 `round`，第 7.7 节）。实现与 Go 的 `decimal` 银行家舍入一致，有一致性测试（第 17 章）。
5. **内置角色与 admin 绑定**：在 `role_binding` 中把创建者绑定到 `rol_admin`（第 8.3 节）。
6. **首次发布**：以空白 `Application` 资源（或所选模板的 DSL）生成草稿，按本章正常流程迁移并发布；创建者即发布者，不再单独确认（调用 `platform.app.create` 即表示同意首次发布；v2 起该能力为 medium、无需确认，第 10.13 节）。
   - **模板的应用 key 改写**：新应用的 key 可以与模板中的应用名不同。生成草稿前先按第 5.2.4 节改写组名，再执行 `dsl.RewriteAppKey(<模板 DSL>, <新 key>)`：旧 key 取模板 `Application.metadata.name`，改写以下位置（基于原始文本，保留注释与键顺序）：
     1. `Application.metadata.name` → 新 key；
     2. 每个 `Workflow` 的 `spec.document.namespace`（等于旧 key 时）→ 新 key；
     3. `Workflow` 中 `with.capability` 的能力 ID 前缀 `<旧 key>.` → `<新 key>.`（`platform.*` 与其他应用的能力不变）；
     4. `Workflow` 中以 `<旧 key>/` 开头的字符串值（事件过滤的 `subject: <key>/<对象>`、通知参数中的角色引用 `<key>/<角色>`）→ `<新 key>/…`。
     5. `Workflow` 中 `link.app`（通知链接，第 10.13 节）等于旧 key 时 → 新 key；
     6. `Object` 字段 `x-zeokeel-ref.app` 等于旧 key（同应用引用，第 5.5.3 节）时 → 新 key；
     7. `Script` 源码中 `ctx.call(` 第一个参数为字符串字面量（`"`、`'`、`` ` ``）且以 `<旧 key>.` 开头时，前缀 → `<新 key>.`。
     指向其他应用的引用（`x-zeokeel-ref.app`、`link.app`、能力 ID 为其他 key）保持不变。
     CEL 表达式（`${ … }` 内）与其他自由文本（标题、说明、提示词）不改写；模板作者不应在其中写死应用 key。改写后的 DSL 照常经第 5.16 节校验。新 key 与旧 key 相同时不做任何改写。
7. **启用**：在 migrator 池的连接上以一个事务执行 `SET LOCAL ROLE zeokeel_platform_owner`（`zeokeel_migrator` 是其 `SET TRUE` 成员），`UPDATE platform.app SET status = 'active'`，`NOTIFY zeokeel_events, '{"type":"app_status","app":"crm","status":"active"}'`（消息类型见第 4.3 节）。

任务达到最大重试次数后保持 `provisioning`；平台管理员可以重试任务，或直接删除该应用（6.19.2 能处理部分创建的状态）。

8. **测试环境（v2）**：需要测试环境时，第 7 步之后入队 `testenv.provision`（第 6.20.2 节）。测试环境创建失败不影响正式版：应用照常 `active`，`test_env_status = 'failed'`，可由 `<app>.testenv.sync` 重试。

### 6.19.2 删除（`deleting`）

`platform.app.delete`（critical、human、重新认证）把状态置为 `deleting` 并入队任务 `app.delete`（`unique_key = app.delete:<应用 ID>`，`app_key` 为空，使第 2 步与第 8 步不波及任务自身）。任务以续推进分阶段执行（`payload.seq`：0 = 第 1 步并取消 queued 任务；1 = 每 5 秒检查第 2 步的等待条件；2 = 再等待 60 秒后执行第 3–8 步）。第 1 步只中止 `approved` / `paused` / `failed` 的迁移，`running` 的随其任务在第 2 步结束；实例确认没有超时。每步可重复执行（对象不存在时跳过）：

删除（与 `platform.app.discard`，第 6.20.8 节）同时删除测试环境（v2）：第 2 步同样等待 `env = test` 的任务与实例卸载（`loaded` 中 `"<key>@test": -1`）；第 4–6 步对测试环境以 `<sk>` = `<key>_test` 重复执行（`REVOKE zeokeel_app_<key>_test_rw FROM zeokeel_runtime`；DROP `app_<key>_test`、`_test_sys`、`_test_trash`；DROP 三个测试功能角色）；第 7 步的 `apps/<key>/` 前缀已包含测试环境附件（第 13.1.1 节）；第 8 步删除 `platform.job` 中 `app_key = <key>` 的记录不区分 `env`。测试环境不参与第 3 步的导出备份。

1. **停用**：`platform.app.status = 'deleting'`，`NOTIFY zeokeel_events, '{"type":"app_status","app":"crm","status":"deleting"}'`（第 4.3 节）；调用管道第 ② 步对该应用的全部调用返回 `unavailable`；有未结束的迁移时将其中止（`aborted`）；`ALTER ROLE zeokeel_bi_<key> NOLOGIN`（如存在）。
2. **等待进行中的请求与任务结束**：取消该应用 `queued` 状态的 `platform.job`；等待 `running` 状态的任务结束（最多 10 分钟，超时后取消）；等待所有存活实例（`last_seen` 在 30 秒内）确认收到状态变化，再等待 60 秒（大于请求超时上限）。确认方式：各实例处理 `app_status`（`deleting`）后卸载该应用，并在 `platform.instance.loaded` 中写入 `"<key>": -1`；所有 `last_seen` 在 30 秒内的实例的 `loaded->'<key>'` 都为 `-1` 即视为已确认（listen 断线的实例由 30 秒兜底轮询发现状态变化，第 6.10 节）。
3. **导出备份**（可选，删除请求中指定 `exportBackup`）：生成与 `platform.app.export` 相同的导出包，放在删除任务的结果 `{app, backup: {bytes, content}}` 中（应用附件在第 7 步删除，不能存为应用文件；超过 900 KiB 时任务失败，应先用 `platform.app.export` 导出）。
4. **撤销成员关系**：

```sql
REVOKE zeokeel_app_crm_rw FROM zeokeel_runtime;
```

5. **DROP 四个 schema**（每个 schema 一个事务；对象过多导致锁表不足时，先按表分批 `DROP TABLE`），然后清除残留的默认权限与平台授权：

```sql
BEGIN;
SET LOCAL ROLE zeokeel_app_crm_owner;
SET LOCAL lock_timeout = '200ms';
DROP SCHEMA IF EXISTS app_crm_bi CASCADE;
COMMIT;
-- app_crm_trash、app_crm、app_crm_sys 同理，各一个事务
BEGIN;
SET LOCAL ROLE zeokeel_platform_owner;
REVOKE ALL ON ALL TABLES IN SCHEMA platform FROM zeokeel_app_crm_rw;   -- 同时撤销列级授权
REVOKE ALL ON SCHEMA platform FROM zeokeel_app_crm_rw, zeokeel_app_crm_owner;
SET LOCAL ROLE zeokeel_app_crm_migrator;
DROP OWNED BY zeokeel_app_crm_migrator;        -- 默认权限等残留
SET LOCAL ROLE zeokeel_app_crm_owner;
DROP OWNED BY zeokeel_app_crm_owner;
COMMIT;
```

6. **DROP 四个功能角色**（及已创建的登录角色）：

```sql
DROP ROLE IF EXISTS zeokeel_bi_crm, zeokeel_sql_crm;
DROP ROLE IF EXISTS zeokeel_app_crm_bi, zeokeel_app_crm_rw,
                    zeokeel_app_crm_migrator, zeokeel_app_crm_owner;
```

7. **删除附件**：删除文件存储中 `apps/<key>/` 前缀下的全部对象（第 13.1 节）。
8. **清理**：删除 `platform.job` 中 `app_key = <key>` 的记录；删除 `platform.data_key` 中的应用 DEK `dek_app_<key>`（如存在，P2，第 5.5.10 节）；`platform.app.status = 'deleted'`、`deleted_at = now()`。平台审计（`platform.audit`）按其保留期保留。已删除应用的 key **不可复用**（`platform.app.key` 的唯一约束保留已删除行）。

### 6.19.3 升级导入（ADR-097）

`platform.app.import` 给出 `targetApp`（不能同时给出 `key`、`name`）时为升级导入：把导出包中的 DSL 存为**已有应用**的草稿并返回迁移计划，用于开发 → 测试 → 正式多套部署（各自独立的 PG，ADR-013）之间搬运应用版本。

1. 校验导出包（与新建导入相同：格式标识、DSL 可解析、恰有一个 Application），组名与应用 key 改写为本部署与目标应用。v2 导出包只取其中的 DSL，**不导入数据与附件**。
2. 导出包的 `Application` 稳定 ID 必须与目标应用（发布版本；尚未发布时为草稿）相同，否则 `validation_failed`（"导出包不是该应用的版本"）。从同一来源导入新建的应用会保留 `Application` 的稳定 ID，因此可以持续升级。
3. 目标应用已有内容不同的草稿时返回 `conflict`；`replaceDraft: true` 时覆盖。与导出包内容相同的草稿视为重复请求。
4. 草稿按 `<app>.dsl.draft.save` 保存（第 5.16、5.17 节：校验、稳定 ID 一致性、名称占用），草稿有效时随即生成计划。输出 `{draft: {contentHash, valid, diagnostics}, plan?: <与 dsl.draft.plan 相同>, trashDays}`；草稿有语义错误时省略 `plan`。
5. 不自动发布：发布仍走 `<app>.dsl.publish`（应用管理员，人工确认；critical 需要重新认证）。
5a. `platform.app.import` 需要人工确认（第 10.6 节）：经确认页执行时，确认结果只保留标识性字段，`draft` / `plan` 不在其中；界面与 API 调用方在确认执行后用 `<app>.dsl.draft.get` / `draft.plan` 读取草稿与计划。CLI（`app import --into`）直接执行，打印完整输出。
6. 授权：新建导入只限 `platform_admin`；升级导入为 `platform_admin` 或目标应用的应用管理员（能力级要求 `platform_admin|app_admin`，按参数判定，第 8.11 节）。目标应用须为 `active` 或 `disabled`。审计只记 `contentBytes` 或 `fileId`，不记导出包正文。

## 6.20 测试环境（测试版）与发布到正式版（v2）

每个应用可以有一个**测试环境**：一套与正式版完全隔离的 schema、PG 角色、系统表、快照与能力，运行应用的**当前草稿**。构建者和试用者在测试版站点（`/t/<key>/`，第 12.12 节）或测试版 MCP 端点上试用草稿；确认后把草稿**发布到正式版**，正式版走本章正常的迁移计划、预演与确认。隔离方案的取舍见第 19 章 ADR-020。

### 6.20.1 模型与命名

| 方面 | 正式版（`prod`） | 测试版（`test`） |
|---|---|---|
| 存储键 `<sk>` | `<key>` | `<key>_test` |
| schema | `app_<key>`、`_sys`、`_trash`、`_bi` | `app_<key>_test`、`_test_sys`、`_test_trash`（无 BI） |
| 功能角色 | `zeokeel_app_<key>_owner` / `_migrator` / `_rw` / `_bi` | `zeokeel_app_<key>_test_owner` / `_test_migrator` / `_test_rw`（无 `_bi`，无 BI / SQL 登录角色） |
| 运行的 DSL | 已发布版本 | 当前草稿（无草稿时为已发布版本），由同步任务应用（6.20.2） |
| 系统表 | 第 4.6 节全部 | 同左（同一 DDL）；`dsl_version` 记录测试环境自己的版本序列 |
| 快照、注册表 | 键 `<key>` | 键 `<key>@test`（第 3.9 节） |
| 能力 ID、MCP 工具名 | `<app>.<obj>.query` 等 | **相同**；由 `Principal.Env` 选择环境，不出现在 ID 中 |
| HTTP | `/api/call/<能力>` | 同一路由 + 请求头 `ZeoKeel-Env: test`（第 10.11 节） |
| MCP 端点 | `/mcp/apps/{app}` | `/mcp/apps/{app}/test`（独立 OAuth 资源与受众，第 10.10.2 节） |
| 站点 | `/a/<key>/` | `/t/<key>/`（顶部琥珀色 "测试版" 标识，第 12.12.3 节） |
| 附件路径 | `apps/<key>/<sha256 前 2 位>/<sha256>` | `apps/<key>/test/<sha256 前 2 位>/<sha256>`（第 13.1.1 节） |
| 审计 | `app_<key>_sys.audit`，保留 `audit.retention_days` | `app_<key>_test_sys.audit`，保留 30 天；`platform.call_log.env = 'test'` |
| 任务 | `platform.job.env = 'prod'` | `env = 'test'`，`unique_key` 带 `test:` 前缀（第 4.5.7 节） |
| 角色成员 | `app_<key>_sys.role_binding` | `app_<key>_test_sys.role_binding`（试用者）+ 正式版应用管理员隐式为测试版应用管理员（6.20.6） |
| 外部副作用 | 真实执行 | 拦截并记录到 `intercepted_effect`（6.20.4） |

`platform.app.test_env_status`：`none`（未创建）→ `provisioning` → `ready` ⇄ `syncing`；同步遇到不可执行的计划为 `blocked`，执行出错为 `failed`；删除中为 `deleting`。`blocked` / `failed` 时测试环境仍以上一次成功同步的版本运行。

### 6.20.2 生命周期：创建、同步、重置

**创建（任务 `testenv.provision`，`unique_key = testenv.provision:<应用 ID>`）。** 触发：`platform.app.create` 需要测试环境时（6.19.1 第 8 步），或对 `test_env_status = 'none'` 的应用调用 `<app>.testenv.sync`。以迁移器连接池执行 6.19.1 第 1–4 步，以 `<sk>` = `<key>_test` 代入，不创建 `_bi` 角色；产生且只产生第 4.2.4 节授权表中以 `<sk>` 代入后的授权（BI 行除外）。第 5 步不写任何绑定（应用管理员隐式拥有，6.20.6）。之后执行一次同步，成功后 `test_env_status = 'ready'`，`NOTIFY zeokeel_events, '{"type":"app_status","app":"<key>","env":"test","status":"ready"}'`。每一步与 6.19.1 相同，先检查目标是否已存在，可从头续跑。同一应用测试环境的创建、同步、重置、清空与删除互斥：在 migrator-lock 独立连接（第 4.3 节，不来自连接池）上持有会话级 `pg_advisory_lock(hashtextextended('zeokeel:testenv:' || <key>, 0))`，操作结束关闭连接即释放（ADR-034）。

**同步（任务 `testenv.sync`，`unique_key = testenv.sync:<应用 key>`，队列 `default`）。** 触发：

- `<app>.dsl.draft.save` / `draft.revert` 保存成功且 `valid = true` 时，在同一事务中入队，`run_at = now() + 2s`（去抖：连续保存合并为一次同步）；
- `<app>.dsl.publish` 的迁移完成后（测试环境内容已等于发布内容时为空操作）；
- `<app>.testenv.sync`（手动）。

执行：

1. 读取正式版的当前草稿（`status = 'draft'`）；没有草稿时取当前发布版本。记其 `content_hash` 为 H。草稿 `valid = false` 时不同步，结束（测试环境保持原版本，`testenv.get` 显示 "草稿有错误，测试版未更新"）。
2. H 等于测试环境当前版本的 `content_hash` 时结束。
3. `test_env_status = 'syncing'`；把 H 的 `content` / `sources` 作为测试环境的草稿写入 `app_<key>_test_sys.dsl_version`，按本章流程生成计划并以**测试策略**执行（见下）。
4. 成功：测试环境版本号 +1，`test_env_status = 'ready'`；构建新快照并替换（键 `<key>@test`）。计划不可执行（`executable = false`）：`test_env_status = 'blocked'`，任务结果给出原因与建议（"重置测试环境"）；执行出错：`failed`，任务按第 11.1 节重试。
5. 结束前重新读取 H；期间草稿又变化时回到第 1 步（最多连续 3 次，之后重新入队），避免 "同步运行中又保存草稿" 被去重键吞掉。

**测试策略**（迁移引擎的 `Policy`，只用于 `env = test`；与正式版的差异全部列在此）：

| 项 | 正式版 | 测试版 |
|---|---|---|
| 确认 | `<app>.dsl.publish` 按风险人工确认 | 无（同步是后台任务；数据可丢弃） |
| 备份（6.16） | 高风险步骤前备份 | 不备份 |
| 回收站 | 按 `retention.trashDays` | 删除的字段、对象移入 `app_<key>_test_trash` 后立即入队清理（相当于 `trashDays = 0`） |
| 别名保留期 | `retention.aliasDays` | 0：改名后旧名立即失效 |
| contract 阶段 | 等待各实例加载新快照、别名期满 | 各实例加载新快照后立即执行 |
| 发布前回填、预检、锁超时 | 6.6.4、6.8.1、6.11.2 | 相同 |
| 漂移检测 | 发布前检查 | 不检查；测试环境结构异常时以重置恢复 |
| 校验第 5 步 `secretRef` 存在性 | 检查 | 跳过（测试环境不执行 Webhook 与连接器，6.20.4） |
| 迁移风险上限 | 计划风险 ≤ high | 不限 |

**重置（`<app>.testenv.reset`，任务 `testenv.reset`）。** 保存测试环境的 `role_binding`（输入 `keepMembers`，默认 true）→ 按 6.19.2 第 2、4–7 步删除测试环境（附件前缀 `apps/<key>/test/`）→ 按 "创建" 重新创建并同步当前草稿 → 恢复成员 → 输入 `seed: true` 时继续执行示例数据生成（6.20.5）。用于 `blocked` / `failed` 恢复，或想从干净状态重新试用。

**清空（`<app>.testenv.clear`，任务 `testenv.clear`）。** 保留结构与成员，以 `zeokeel_app_<key>_test_owner` 在一个事务中 `TRUNCATE` 全部业务表、中间表与以下系统表：`record_history`、`counter`、`comment`、`files`、`file_link`、`search_doc`、`record_share`、`outbox`、`idempotency`、`flow_instance`、`flow_step`、`approval_instance`、`approval_task`、`intercepted_effect`、`saved_view`、`posting_entry`；取消该应用 `env = 'test'` 的 `queued` 任务；随后删除附件前缀 `apps/<key>/test/` 下的对象。`audit` 不清空（只追加，按保留期删除分区）。

**删除。** 测试环境随应用删除或丢弃一起删除（6.19.2）；不提供单独删除测试环境的能力（P2 视需要增加）。

### 6.20.3 能力与调用

- 测试环境注册的能力 = 由草稿生成的应用能力，**去掉**以下领域：`<app>.dsl.*`、`<app>.migration.*`、`<app>.trash.*`、`<app>.bi.*`、`<app>.sql.*`、`<app>.secret.*`、`<app>.assistant.*`、`<app>.testenv.*`（这些只在正式版中提供：DSL 由正式版草稿管理，测试环境被动同步）。其余（对象能力、流转、Action、`ui.manifest`、`search`、`approval.*`、`file.*`、`job.*`、`catalog.*`、`role.*`、`flow.*`、`comment.*`、`view.*`）照常提供，行为与正式版相同。
- `Principal.Env = test` 调用不在测试注册表中的应用能力：第 ① 步视为不存在（`not_found` / `-32602`）。平台能力不受 `Env` 影响（例外：流程以 `ChannelWorkflow` 从测试环境调用平台能力时只允许 `Kind = query` 与 `platform.notification.send`，6.20.4）。
- 确认（第 10.6 节）：与正式版相同；`pending_confirmation.env` 冻结环境，确认后在该环境中执行。幂等记录在 `app_<key>_test_sys.idempotency` 中。
- MCP 接入阶段：取草稿中的 `Application.spec.mcp.stage`，客户端策略照常生效。
- **以角色视角试用：** 测试环境中，有效角色含 `rol_admin` 的用户可以在请求中带 `ZeoKeel-Act-As: <角色名>`（HTTP，第 10.11 节；MCP 不支持），本次调用的有效角色替换为该角色（`zeokeel.role_ids` 只含该角色 ID），用户 ID 不变（数据范围中的 "本人"、"下属" 仍按真实用户计算）。正式版与非应用管理员带此头返回 `forbidden`。审计 `args` 记录 `actAs`。`contract.Principal` 新增向后兼容字段 `ActAs string`。

### 6.20.4 各子系统在测试环境中的行为

| 子系统 | 测试环境中的行为 |
|---|---|
| 写入管道、查询、权限、RLS | 与正式版完全相同（第 7、8 章），作用于 `app_<key>_test` |
| 审计、调用日志 | 写入 `app_<key>_test_sys.audit`（保留 30 天）；`platform.call_log.env = 'test'`；`platform.audit.query` 以 `{app, env: "test"}` 查询 |
| 附件、检索 | 存储前缀 `apps/<key>/test/`；`files`、`search_doc` 在测试系统表中；与正式版互不可见 |
| 自动化流程、定时触发（`schedule.cron`） | 照常执行（实例在测试系统表中，任务 `env = 'test'`）。流程中的 `run-as: system` 只在测试环境内有效 |
| 审批 | 照常执行。按定义解析出的审批人**不是测试环境成员**（在测试环境中没有任何有效角色）时，该任务改派给发起人（流程以系统身份发起时为记录负责人 `owner_id`，第 19 章），`approval_task.substituted_for` 记录原审批人（第 11.5.1 节），界面显示 "代 XXX 审批（测试版）"；被替代的人不收到通知 |
| Webhook、`Connector` / `call: http`、`call: mcp`（第 11.7、10.14.7 节） | **不发出请求**：在 `intercepted_effect` 记一行（URL 去掉查询串，摘要已脱敏），对流程返回成功的模拟结果 `{"intercepted": true}`（`call: http` 的 `output` 为 `{"status": 200, "body": null, "intercepted": true}`），流程继续执行 |
| 邮件、通知渠道推送 | 不发送；记 `intercepted_effect`（`kind = email` / `channel`，只记收件人数与标题） |
| 站内通知 | 照常写入，`platform.notification.env = 'test'`，标题前加 "【测试版】"，链接指向 `/t/<key>/…` |
| 流程中的 `call: zeokeel` 调用**本应用**能力 | 在测试环境中执行 |
| 流程调用**其他应用**或平台能力 | `Kind = query` 照常执行（读取对方**正式版**，受调用者权限约束）；`platform.notification.send` 按上一行写站内通知；其他 mutation 不执行，记 `intercepted_effect`（`kind = cross_app_call` / `platform_call`）并返回 `{"intercepted": true}`。拦截在 workflow 中完成；registry 第 ② 步对 `Env = test` 的此类调用兜底返回 `forbidden` |
| 跨应用引用字段（`x-zeokeel-ref.app`） | 引用对方**正式版**的记录（只读校验与显示），不跨环境写入 |
| 导出、导入、批量 | 可用；额度与正式版共用同一 `(user, kind, day)` 计数 |
| BI 视图、SQL 工具 | 不提供 |
| 限流 | 与正式版相同 |

### 6.20.5 示例数据

`<app>.testenv.seed`（job，任务 `testenv.seed`）按对象结构生成示例数据，只在测试环境中写入。输入 `{objects?: [对象名], perObject?: 1–200（默认 20）, runAutomations?: false}`。

1. **来源优先级：** 应用来自模板（`origin = template:<名>`）且模板带 `samples/<对象名>.yaml` 时，先写入其中的记录（字段名与当前草稿不匹配的键忽略）；不足 `perObject` 的部分由规则生成器补足。
2. **规则生成器**（`internal/data/sample`，自研，不新增依赖）：按依赖顺序处理对象（被 `ref` 引用的对象在前；有环时先写可空引用为空的记录，再回填）。字段取值：枚举取随机合法值；数字、金额、日期在 `minimum` / `maximum` / `format` 范围内取值（日期集中在最近 90 天与未来 30 天）；字符串按字段名与 `format` 的启发式词表生成（姓名、公司、电话、邮箱、地址、标题、备注等中文词表内置于二进制）；`ref` 随机取已生成的目标记录；人员字段取调用者与测试环境成员；状态字段取 `initial`；计算字段、自动编号、汇总由写入管道生成；附件字段为空。
3. **写入：** 经写入管道（第 7.5 节，校验规则、计算、自动编号生效），以系统上下文写入，`created_by` / `owner_id` 为调用者；`runAutomations: false`（默认）时本批写入不产生 outbox 事件（不触发自动化与审批）。单条记录违反校验规则时换一组值重试，最多 5 次后跳过，跳过数计入任务结果 `{created: {对象: n}, skipped: {对象: n}, errors: [前 20 条]}`（`errors` 每项为 `{object, message}`）。
   - 任务 `testenv.seed`：`unique_key = testenv.seed:<key>`、队列 `default`、`env = prod`（与其他 `testenv.*` 任务相同）；排队或运行中再次调用返回同一任务。测试环境不存在时能力返回 `conflict`。写入出现非校验类错误（连接中断等）时任务失败且**不重试**（已写入的记录不能安全地重复写入），可再次调用补写。
   - 模板示例记录中缺少的必填字段，以及示例不能写的 `department`、`multiuser` 字段，由规则生成器补齐；示例引用的记录被跳过时，该引用字段留空。
   - 生成器在写入前按 create inputSchema 本地检查，并从形如 `self op 常量`、`self.<字段> op 常量`（常量为数字或 `today()`，可用 `&&` 连接，可带 `!has(self.x) ||` 守卫）的规则收紧取值区间；形如 `self.a op self.b`、`daysBetween(self.a, self.b) op N` 的字段间比较（数值、金额，或 date / date-time 混合，按应用时区零点与日历日比较）在生成时按拓扑顺序一次满足：先生成被比较的一方，另一方在与其导出界限求交集的区间内取值，被比较方自身的上界先传给前者（区间不为空）；示例给出的值与将由默认值（`$today` 等）补齐的值同样参与区间计算。没有可识别规则时，"开始" 类日期字段的值不晚于 "结束 / 截止" 类日期字段（按字段名与标题判断）。析取规则（如 `self.type != 'nda' || self.amount == 0.0`）各项都不成立时让其中一项成立，优先调整数值（保留枚举值），其次布尔取 false、换枚举值。这些只为减少重试，校验仍以写入管道为准。
   - 唯一字段（只含一个字段的 `unique` 索引，`model.Object.UniqueKeys`）的文本值不与本批已写入的值（含模板示例）重复：启发式词表用尽时在末尾加序号（"打印机 2"），有 `pattern` 约束的字段不改。
   - 人员字段候选为调用者与测试环境中直接绑定的用户；部门字段候选为这些用户所在的部门（都没有部门时取任意启用的部门）。
4. 配置 AI 时，界面另提供 "让 AI 生成更真实的数据"：由 AI 构建助手按对象结构与业务描述生成记录，以 `Principal.Env = test` 调用测试环境的 `<app>.<obj>.create`（第 14.9 节）。助手不能向正式版写入示例数据。

### 6.20.6 访问控制：谁能访问测试版

- 用户在测试环境中的有效角色 = 测试环境 `role_binding` 的直接 / 用户组 / 部门绑定（第 8.3 节规则）∪ 隐式 `rol_admin`（当且仅当该用户在**正式版**中的有效角色含 `rol_admin`（应用负责人）或 `rol_developer`（应用开发者），ADR-227）。隐式部分不写入测试环境的 `role_binding`；正式版应用管理员变化时经 `roles_changed`（带 `app` 与 `env`）使两个环境的缓存都失效。
- 测试环境中没有任何有效角色的用户：`<app>.ui.manifest` 返回 `forbidden`，测试版站点显示 "你不是该应用测试版的成员"。平台管理员不自动获得测试环境访问权（与第 8.3 节一致）。
- 邀请试用者：应用管理员在构建工作室 "测试版 · 成员" 中以 `Env = test` 调用 `<app>.role.bind`，把同事绑定到草稿中的某个角色（例如 "销售"）。测试环境中 "不能移除最后一个应用管理员" 的规则不适用（隐式管理员始终存在）。
- MCP：测试版端点是独立的 OAuth 资源（受众 `https://<host>/mcp/apps/{app}/test`），scope 取值与正式版相同（`app:<key>:*`，第 8.2 节）；为正式版签发的令牌不能访问测试版，反之亦然。

### 6.20.7 发布到正式版

"发布到正式版" 就是对当前草稿调用 `<app>.dsl.publish`，不另设能力。界面（构建工作室 · 发布，第 12.11.3 节）在调用前展示：

1. **差异：** `<app>.dsl.draft.plan` 的资源级差异（按数据模型 / 权限 / 流程 / 界面 / 设置分组）、迁移计划与风险；可选预演（`rehearse: true`）。
2. **测试状态（提示，不阻止）：** 测试环境是否已同步到当前草稿（`testenv.get` 的 `inSync`）；草稿在测试环境中是否被实际使用过（测试环境中最近 7 天的 mutation 调用数，取自测试审计）。未同步或未试用时显示警告。
3. **上线后会真实执行的外部副作用：** 按 `kind` / `target` 汇总的 `intercepted_effect`（例如 "Webhook erp_sync 将向 erp.example.com 发送事件"、"将发送邮件通知"）；正式版中缺少的 `secretRef` 由发布校验报错（第 5.16 节第 5 步）。
4. 用户确认后调用 `dsl.publish {contentHash}`，走第 6.15 节的人工确认与迁移流程。

规则：

- **只发布结构，不发布数据：** 测试环境的业务数据、附件、审批与流程实例、审计、成员永远不会复制到正式版。界面提供 "从测试版复制成员"：对测试环境 `role_binding` 中的每一行以正式版调用 `<app>.role.bind`（由用户逐行确认，前端实现，不新增能力）。
- 迁移的发布步骤完成后，若 `platform.app.launched_at` 为空，迁移执行器在同一任务中以 `SET LOCAL ROLE zeokeel_platform_owner` 置为 `now()`（幂等）。
- 发布完成后正式版草稿消失，测试环境的内容已等于发布内容（发布触发的同步为空操作）；测试数据保留，供下一轮修改继续使用。
- 发布不要求测试环境存在；没有测试环境的应用（v1 创建、未开启）与 v1 行为相同。

### 6.20.8 构建中应用的丢弃

`platform.app.discard {key}`：只允许 `launched_at IS NULL` 的应用（否则 `conflict`，应改用 `platform.app.delete`）；调用者为应用创建者（`platform.app.created_by`）或 `platform_admin`。执行与 `platform.app.delete` 相同的删除任务（6.19.2，不导出备份），风险 medium、无需人工确认、不要求重新认证（正式版从未上线，没有业务数据与使用者，与 `platform.app.create` 对等，ADR-029）。丢弃后应用 key 与删除一样不可复用。

每个用户同时拥有的构建中应用数上限为平台设置 `app.max_unlaunched_per_user`（默认 5，`platform_admin` 不受限）；超出时 `platform.app.create` 返回 `conflict`（"构建中的应用过多，请先发布或丢弃"）。

### 6.20.9 能力

全部为应用级能力（第 10.4.2 节），只在正式版注册，需要应用管理员（第 8.11 节）与 `app:<key>:admin` scope（第 8.2 节）。

| 能力 | Kind | Risk / 确认 | 输入 | 输出 |
|---|---|---|---|---|
| `<app>.testenv.get` | query | low / none | `{}` | `{status, versionNo?, contentHash?, draftHash?, inSync, lastSyncAt?, lastError?, blockedBy?: [{object?, field?, reason}], members: n, usage: {mutations7d}, records: {<对象名>: 估计行数}, interceptedEffects: n, loadError?, capabilityErrors?: [{capability, reason}]}`（`loadError`、`capabilityErrors` 见下文，ADR-468） |
| `<app>.testenv.sync` | job | low / none | `{}` | `{jobId, status}`（`test_env_status = 'none'` 时先创建） |
| `<app>.testenv.reset` | job | medium / none | `{seed?: false, keepMembers?: true}` | `{jobId, status}` |
| `<app>.testenv.clear` | job | medium / none | `{}` | `{jobId, status}` |
| `<app>.testenv.seed` | job | low / none | 6.20.5 | `{jobId, status}`；任务结果见 6.20.5 第 3 条 |
| `<app>.testenv.effects` | query | low / none | `{kind?, limit?, cursor?}` | `{items: [{id, at, kind, source, target, summary, recordIds?, flowInstanceId?}], hasMore, nextCursor?}`，按 `at` 降序 |

**测试版能力的加载问题（ADR-468）：** 测试环境存在时，`get` 并入本实例最近一次注册测试版能力的结果（第 10.3 节的应用加载问题）：有能力因定义无效被丢弃时，`capabilityErrors` 列出能力 ID、能力标题（`title`）与中文原因（界面只显示标题，第 12.10.6 节；能力 ID 供搭建助手修复，ADR-470）、`loadError` 为一句话简述，`status` 不变；整体注册失败（测试版通常没有可保留的旧能力，全部能力不可用）时另把 `ready` / `syncing` 显示为 `failed`、`inSync = false`，`lastError` 没有其他原因时取 `loadError`——只影响 `get` 的输出，`platform.app.test_env_status` 不变。本实例尚未加载测试环境当前快照（同步刚完成、快照替换事件尚未处理）时 `inSync = false`，`status` 不变（ADR-482）。构建工作室 · 测试版据此显示具体原因，并提供 "让助手修复"（把原因作为消息发给应用搭建助手，第 14.3.1 节）。

测试环境不存在时，除 `get`（返回 `{status: "none", inSync: false, …}`）与 `sync` 外均返回 `conflict`（"测试环境尚未创建"）。测试环境的系统表尚未建立时（创建或重置进行中 `provisioning`，或创建中途失败 `failed`），`get` 不读取测试环境存储，只返回 `status`、`draftHash`、`lastError?` 等平台侧字段（`inSync = false`，`members`、`interceptedEffects` 为 0，`records` 为 `{}`），不报错。

## 6.21 回滚到历史版本（ADR-097）

`<app>.dsl.rollback {toVersion, replaceDraft?, dryRun?}`（应用管理员，`app:<key>:admin` scope；risk medium，无需人工确认——它只保存草稿）：

1. 取版本 `toVersion` 保存时的原文（`dsl_version.sources`），转换为当前存储版本（第 5.2.2 节），保留全部稳定 ID，保存为草稿（第 5.16 节同样的校验）。版本不存在返回 `not_found`；`toVersion` 是当前发布版本时返回 `invalid_input`。
2. 草稿冲突规则与升级导入相同（第 6.19.3 节第 3 条）。
3. 输出与升级导入相同：`{draft, plan?, trashDays}`。计划中，该版本之后新增的字段与对象是删除步骤（"进入回收站"），在 `trashDays`（`retention.trashDays`）天内可以从回收站恢复；记录数据不回退。DSL 中不可逆的变更（类型收窄等）按第 6.6.2 节成为阻止项。
4. 发布即正向迁移（第 6.6 节），仍走 `<app>.dsl.publish` 的人工确认与风险评估。
5. **预览（ADR-104）：** `dryRun: true` 时只读：在一个事务中按第 1 步保存草稿、生成计划后回滚事务，草稿与测试环境同步都不变；已有内容不同的草稿时不返回 `conflict`，输出另带 `replacesDraft: true`（确认后会被覆盖）。`replaceDraft` 被忽略。
6. 界面：构建工作室版本历史（第 12.2 节）每个非当前的已发布版本提供 "恢复到此版本" → 先以 `dryRun` 预览，计划对话框（摘要、回收站提示、会覆盖未发布修改时的提示、技术详情）→ "恢复并发布"（以 `replaceDraft = replacesDraft` 回滚后发布）或 "仅保存为待发布的修改"；取消不做任何修改。

