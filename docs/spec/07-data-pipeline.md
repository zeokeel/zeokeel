# 07 数据管道：查询编译器与写入管道

所有业务数据的读写都经过本章定义的两个组件。**禁止**任何代码绕过它们直接对业务表执行 SQL，例外只有：迁移引擎的回填与备份（第 6 章）、汇总函数（7.7）、软删除记录的清理任务（7.8）。

本章 SQL 示例以应用 key `crm` 为例；通用形式中的角色与 schema 名见第 4.1、4.2 节。

## 7.1 代码位置

| 包 | 内容 |
|---|---|
| `internal/data/query` | 过滤语法解析、查询编译、权限谓词注入、分页 |
| `internal/data/write` | 写入管道 |
| `internal/data/calc` | 公式、汇总计算 |
| `internal/data/history` | 变更历史 |
| `internal/expr` | CEL 环境、编译缓存、CEL → SQL 翻译 |

## 7.2 查询请求结构

`<object>.query` 能力的输入（JSON）：

```json
{
  "filter": {
    "and": [
      {"field": "stage", "op": "in", "value": ["quoting", "negotiating"]},
      {"field": "total", "op": "gte", "value": "100000"},
      {"or": [
        {"field": "owner_id", "op": "eq", "value": "$me"},
        {"field": "owner_id", "op": "subordinate_of", "value": "$me"}
      ]},
      {"field": "customer.level", "op": "eq", "value": "A"}
    ]
  },
  "search": "华东",
  "sort": [{"field": "updated_at", "dir": "desc"}],
  "fields": ["name", "total", "stage", "owner_id", "customer"],
  "expand": ["customer"],
  "limit": 50,
  "cursor": null,
  "includeDeleted": false
}
```

### 7.2.1 过滤语法

- 节点类型：条件 `{field, op, value}`；组合 `{and: [...]}`、`{or: [...]}`、`{not: {...}}`。
- 嵌套深度不超过 5，条件总数不超过 50。
- `field` 可以是：本对象字段名；系统列名；`<ref 字段>.<目标对象字段>`（只允许一层）。
- **字段规则**（第 8.8 节读规则第 4、5 条）：
  - 本对象字段必须在当前用户**所有**授予 `read` 的条目中都未被 deny，否则返回 `forbidden`；
  - `<ref 字段>.<目标字段>`：ref 字段本身满足上一条；当前用户对目标对象有授予 `read` 的条目；目标字段对目标对象满足上一条；目标记录套用目标对象的行级谓词，不可见的目标记录视为不匹配。编译为 `EXISTS (SELECT 1 FROM app_crm.customer c WHERE c.id = t.customer AND c.deleted_at IS NULL AND (<customer 的行级谓词>) AND c.level = $n)`；
  - 处于 `backfilling` 状态的字段（第 6.11.1 节）返回 `unavailable`（503）。

| op | 适用类型 | value |
|---|---|---|
| `eq` `ne` | 全部标量 | 标量 |
| `gt` `gte` `lt` `lte` | 数值、日期、时间 | 标量 |
| `between` | 数值、日期 | `[低, 高]`，闭区间 |
| `in` `nin` | 标量 | 数组，最多 500 项 |
| `contains` | text、longtext | 字符串（大小写不敏感，`ILIKE '%…%'`，转义 `%` `_`） |
| `starts_with` | text | 字符串 |
| `is_null` | 全部 | `true` / `false` |
| `has_any` `has_all` | multienum、multiuser | 数组 |
| `subordinate_of` | user | 用户 ID 或 `$me`：直接和间接下属 |
| `in_department` | user、department | 部门 ID 或 `$my_department`：含下级部门 |
| `relative_date` | date、datetime | `today` `yesterday` `this_week` `last_week` `this_month` `last_month` `this_quarter` `this_year` `last_n_days:<n>` `next_n_days:<n>` |

- 特殊值：`$me`（当前用户 ID）、`$my_department`（主部门 ID）、`$today`、`$this_year`（整数字段，应用时区的当前年份，ADR-088）。
- decimal / money 的 value 必须是字符串。

### 7.2.2 其他参数

| 参数 | 规则 |
|---|---|
| `search` | 全文检索关键词，作用于 `spec.search.fields`（第 13 章）；P1 |
| `sort` | 最多 3 项；字段规则同 7.2.1（第 8.8 节读规则第 4 条）。以该字段为首列的索引存在时可以排序；未建索引的字段只能在对象估算行数（`pg_class.reltuples`，随快照加载读取，每 10 分钟刷新）≤ 10000 时排序，否则返回 `invalid_input`。最后总是追加 `id` 作为稳定排序。可空列一律 `NULLS LAST`（7.3.1） |
| `fields` | 省略时返回全部可读字段。系统列 `id`、`row_version` 总是返回。可含 `<同应用 ref 字段>.<目标字段>` 一级显示投影（ADR-062）：每个 ref 字段 `LEFT JOIN` 目标表一次（目标对象的读谓词、`deleted_at IS NULL`），目标字段按目标对象的字段读规则投影，结果键为 `"customer.level"`；目标记录不可见时省略该键；不能投影敏感 / 加密字段、不能多层 |
| `expand` | ref 字段：在结果中附带目标记录的 `{id, title}`；组成关系名（ADR-060）：以第二条查询（`WHERE <fk> = ANY($1)`，套用明细读谓词，按 `orderBy`，缺省 `created_at, id`）读取明细，结果中该键为明细数组（无明细为 `[]`，对明细无读权限时省略）；合计最多 5 个 |
| `limit` | 默认 50，最大 200 |
| `cursor` | 不透明字符串：最后一行各排序列的值（含 NULL）+ `id`，以及排序定义的摘要；Base64 编码，用平台签名密钥（第 4.4 节）HMAC 签名防篡改。排序定义与请求不一致时返回 `invalid_input` |
| `includeDeleted` | 需要 `delete` 权限 |

### 7.2.3 输出

```json
{
  "items": [{"id": "...", "row_version": 3, "name": "...", "customer": {"id": "...", "title": "某客户"}}],
  "nextCursor": "…",
  "hasMore": true
}
```

- 不提供总数（大表 count 代价高）。需要计数时使用 `aggregate`。
- 无权读的字段直接省略（不返回 null）。
- 长文本（longtext、richtext）在列表中截断为 500 字符，并附 `"_truncated": ["field"]`；`get` 返回全文。

## 7.3 查询编译

1. 解析并校验请求：字段存在、op 与类型匹配、value 类型正确、深度和数量限制。
2. 权限：
   - 检查对象的 `read` 功能权限；
   - 计算行级谓词（第 8 章）：当前用户所有角色中适用于该对象、授予 `read` 的条目的行谓词，编译成 SQL，用 `OR` 组合，再 `OR` 共享子查询；没有任何条目时结果为空集；
   - `filter`、`sort`、游标涉及的字段按 7.2.1 的字段规则校验，不满足时返回错误而不是静默忽略（避免通过过滤条件探测不可读字段的值）；
   - `fields`：对任何条目都不可读的字段返回 `forbidden`；只被部分条目 deny 的字段按第 8.8 节读规则第 3 条用 `CASE` 投影。
3. 生成 SQL：

```sql
SELECT t.id, t.row_version, t.name, t.total, t.stage, t.owner_id, t.customer,
       c.name AS "customer.__title"
  FROM app_crm.opportunity t
  LEFT JOIN app_crm.customer c ON c.id = t.customer AND <customer 的行级谓词>
 WHERE t.deleted_at IS NULL
   AND (<行级谓词>)
   AND (<用户过滤>)
   AND (<游标条件>)
 ORDER BY t.updated_at DESC, t.id DESC
 LIMIT 51;
```

   - 所有值都是参数（`$1`…），标识符都来自物理模型并加引号。
   - `expand` 的关联同样套用目标对象的行级谓词；无权读的目标记录返回 `{id, title: null, "_forbidden": true}`。
   - 多取一行判断 `hasMore`。
4. 执行：在事务中设置角色与会话变量（第 4.2.3 节），然后 `SET LOCAL statement_timeout = '10s'`：

```sql
BEGIN;
SET LOCAL ROLE zeokeel_app_crm_rw;
SELECT set_config('zeokeel.user_id',    $1, true),   -- 当前用户 ID
       set_config('zeokeel.role_ids',   $2, true),   -- 有效角色 ID，PG 数组字面量，如 '{rol_admin,rol_01JF...}'
       set_config('zeokeel.dept_ids',   $3, true),   -- 所在部门 ID，PG 数组字面量
       set_config('zeokeel.request_id', $4, true);
SET LOCAL statement_timeout = '10s';
-- 查询
COMMIT;
```

   `SET LOCAL ROLE` 的角色名不能使用绑定参数，由快照中的应用 key 经 pgx `Identifier.Sanitize()` 拼接。
5. 结果转换：按第 5.5.4 节把 PG 值转为 JSON 表示。每列以 `to_jsonb` 取得，标量（不含转义的字符串、数字、布尔、`null`）直接从字节得到，其余走通用 JSON 解码，两者结果相同（ADR-540）。
6. 审计：读取了敏感字段时记录字段级访问（异步批量写入，第 10.8 节）。

**系统上下文**（审批通过后的执行、`onDelete: setNull`、汇总）：会话变量设为 `zeokeel.user_id = system 用户 ID`（`00000000-0000-7000-8000-000000000001`）、`zeokeel.role_ids = '{rol_admin}'`、`zeokeel.dept_ids = '{}'`（第 4.2.3 节）。在同一事务内临时切换为系统上下文时，完成后必须以 `set_config(…, true)` 恢复为当前用户的值。

### 7.3.1 keyset 分页

排序键为 `k1 … kn`（请求中的排序项），最后追加 `id`（非空、唯一）。`id` 的方向与最后一个排序项相同（没有排序项时为升序）。所有排序项一律 `NULLS LAST`：

```sql
ORDER BY t.close_date ASC NULLS LAST, t.id ASC
```

游标中最后一行的值为 `v1 … vn` 与 `vid`。游标条件是 "排在这一行之后" 的展开 OR 谓词，每个分支对应一个排序位置 i：

- 分支 i = (k1 … k(i−1) 与游标值 "相等") AND (ki "在 vi 之后")；最后一个分支为所有 kj "相等" AND `t.id > vid`（降序为 `<`）。
- "相等"：vj 非 NULL 时 `t.kj = $vj`；vj 为 NULL 时 `t.kj IS NULL`。
- "在 vi 之后"：vi 非 NULL 时，升序 `(t.ki > $vi OR t.ki IS NULL)`，降序 `(t.ki < $vi OR t.ki IS NULL)`；vi 为 NULL 时该分支恒假，省略。
- 游标值是否为 NULL 在编译时已知，因此生成的 SQL 中没有 `$v IS NULL` 之类的运行时分支。含可空列时**禁止**使用行值比较 `(k1, id) > ($1, $2)`（遇到 NULL 结果为 NULL）。
- 例外（ADR-535）：所有排序项的列都是 `NOT NULL`、方向都相同且游标值都非 NULL 时，生成行值比较 `(t.k1, …, t.kn, t.id) > ($v1, …, $vn, $vid)`（降序为 `<`）。它与展开的 OR 谓词等价，PostgreSQL 可以把它直接作为 `(k1, …, kn, id)` 索引的扫描起点（第 4.7 节默认索引追加 `id`）。例：`[{updated_at desc}]` 生成 `(t.updated_at, t.id) < ($1, $2)`。

模板：排序 `[{close_date asc}, {total desc}]`，两列都可空：

```sql
-- 游标值 v1、v2 都非 NULL
SELECT t.id, t.close_date, t.total
  FROM app_crm.opportunity t
 WHERE t.deleted_at IS NULL
   AND (<行级谓词>) AND (<用户过滤>)
   AND (   (t.close_date > $1 OR t.close_date IS NULL)
        OR (t.close_date = $1 AND (t.total < $2 OR t.total IS NULL))
        OR (t.close_date = $1 AND t.total = $2 AND t.id < $3))
 ORDER BY t.close_date ASC NULLS LAST, t.total DESC NULLS LAST, t.id DESC
 LIMIT 51;

-- 游标值 v1 为 NULL、v2 非 NULL
   AND (   (t.close_date IS NULL AND (t.total < $2 OR t.total IS NULL))
        OR (t.close_date IS NULL AND t.total = $2 AND t.id < $3))

-- 游标值 v1、v2 都为 NULL
   AND (t.close_date IS NULL AND t.total IS NULL AND t.id < $3)
```

- 非空列（如 `updated_at`）省略 `IS NULL` 部分。
- B-tree 索引的反向扫描产生 `DESC NULLS FIRST` 顺序，因此可空列的降序排序在大表上不能直接利用升序索引；这类排序的性能由 7.2.2 的估算行数限制兜底。

## 7.4 聚合

`<object>.aggregate` 输入：

```json
{
  "filter": {},
  "groupBy": ["stage"],
  "metrics": [
    {"fn": "count", "as": "n"},
    {"fn": "sum", "field": "total", "as": "amount"}
  ],
  "having": {"field": "n", "op": "gt", "value": 0},
  "sort": [{"field": "amount", "dir": "desc"}],
  "limit": 100
}
```

- `fn`：`count`、`count_distinct`、`sum`、`avg`、`min`、`max`。
- `groupBy` 最多 3 个字段，可以是：enum、user、department、ref、boolean，以及日期字段的截断 `{"field": "created_at", "trunc": "month"}`（`day` `week` `month` `quarter` `year`，按应用时区）。ref 按目标 ID 分组，结果附目标记录 `title`（套用目标对象行级谓词，同 `expand`）。
- 行级谓词与查询相同。
- **字段规则**（第 8.8 节读规则第 4、5 条）：`metrics.field`（全部 `fn`，含 `min`、`max`、`count_distinct`）、`groupBy`、`filter` 引用的字段，都必须在当前用户所有授予 `read` 的条目中未被 deny；跨对象过滤按 7.2.1；否则返回 `forbidden`。处于 `backfilling` 状态的字段返回 `unavailable`（503）。
- `having`：语法同 7.2.1 的过滤，`field` 只能是 `metrics` 中的 `as` 别名或 `groupBy` 字段；op 只允许 `eq` `ne` `gt` `gte` `lt` `lte` `between`。
- `sort`：只能是 `metrics` 中的 `as` 别名或 `groupBy` 字段。
- `limit`：省略时 100，范围 1–1000（超出返回 `invalid_input`）。
- 结果中 decimal 用字符串。

**输出**：`{"items": [ … ]}`，每个分组一项（没有 `groupBy` 时为一项，`having` 不满足时为空数组），没有分页游标：

```json
{
  "items": [
    {"stage": "won", "customer": {"id": "…", "title": "某客户"}, "close_date": "2026-12-01", "n": 12, "amount": "560000.00"},
    {"stage": "lost", "customer": {"id": "…", "title": null, "_forbidden": true}, "close_date": "2026-11-01", "n": 3, "amount": null}
  ]
}
```

- 键：分组字段用字段名（日期截断的分组也用字段名，例如 `{"field": "close_date", "trunc": "month"}` 的键为 `close_date`，同一字段不能重复分组）；指标用 `as` 别名。
- 分组值按第 5.5.4 节的 JSON 表示（enum、user、department 为字符串，boolean 为布尔，值为 NULL 的分组为 `null`）；日期截断的分组值为该周期第一天的 `date`（`YYYY-MM-DD`，按应用时区截断）。
- ref 分组的值为 `{"id", "title"}`；目标记录对当前用户不可读时为 `{"id", "title": null, "_forbidden": true}`（同 `expand`，7.3）。
- 指标：`count`、`count_distinct` 为整数；`sum`、`min`、`max` 与字段同类型（decimal / money 为字符串）；`avg` 一律为 decimal 字符串；没有匹配行时 `sum`、`avg`、`min`、`max` 为 `null`，`count` 为 0。

## 7.5 写入管道

`create`、`update`、`delete`、`restore`、`assign`、流转、自定义动作、批量操作都走同一条管道。每次调用是一个数据库事务。

```
 1. 加载快照；开事务；SET LOCAL ROLE zeokeel_app_<key>_rw；设置会话变量（第 7.3 节第 4 步）；检查 snapshot_no（第 6.10 节）
1b. 幂等占位（第 10.7 节；第 1 步之后的第一条业务语句）：请求带 idempotency_key 时插入占位行；已 done → 返回保存的 result，结束；
    args_hash 不同 → invalid_input；confirming → 按第 10.7 节（确认执行且 confirmation_id 一致时继续）
 2. 加载现有记录（create 以外）：按读行谓词 SELECT … FOR UPDATE，同时为每个授予本动作的条目投影一个布尔列 rows(e)；
    记录不存在或不可读 → 404
 3. 功能权限与行范围：存在授予该动作（create/update/delete/restore/assign/流转名/动作名）的条目 e，使记录满足 rows(e)
    （取第 2 步投影的布尔列）、且 e.when 为真；或存在 edit 级共享（仅 update）。否则：记录可读时 403，不可读时 404。
    create：存在授予 create 的条目 e 且 e.when 为真。流转另需满足 transitions[].roles（第 8.7 节）
 4. 乐观锁：请求的 row_version ≠ 当前值 → 409
 5. 字段权限：请求中包含不可写字段 → 403（列出字段）
 6. 审批锁：记录存在 status IN ('running','suspended')，或 status = 'approved' AND executed_at IS NULL 的审批实例，
    且该 Approval.lockRecord = true → 422 record_locked（第 11.5.1 节）
 7. 合并：新值 = 现有记录 + 请求中的字段；新建时应用 default、owner_id = 当前用户、状态字段 = initial；assign 只修改 owner_id；
    对象声明 spec.company 且 default: primary 时，新建记录未给出公司字段则取当前用户的主公司（没有时不填，ADR-095）
 8. 状态机（仅流转）：当前状态 ∈ from；guard 为 true；requiredFields 有值；校验 input
 8a. 引用可读（ADR-523）：请求中新填或改动的同应用 ref 字段（新建时提供的、修改时值改变的；组成明细指向父记录的外键除外），
    目标记录必须对调用者可读（目标对象读条目的行谓词与共享，同第 8.8 节）；否则 422 validation_failed（field 为该字段，
    文案 "引用的<对象>不存在或无权访问"，与目标不存在相同）。流程与系统身份的写入不检查。第 9a、10a 步以系统上下文读取目标记录，
    这一步保证调用者不能把 ref 指向不可读的记录，再借带值字段或约束读出、推断其内容
9. 计算：同行公式（按依赖顺序）；_calc_rev = 当前 CalcRev
9a. 带值（x-zeokeel-lookup，ADR-064）：新建时，或修改且来源 ref 改变时，请求未提供的带值字段从目标记录（或组成父记录）拷贝；
    位于第 7 步默认值之后、第 9 步公式之前（实现上先于公式执行）
10. 校验：公司字段（spec.company，新建或值改变时）必须是公司部门，否则 422（ADR-095）；JSON Schema 约束；必填；枚举；
    x-zeokeel-validations（CEL）；收集全部错误 → 422
10a. 跨对象预取（ADR-062）：表达式用到 ref.<f>.<g>、parent、children 时，以系统上下文、不加锁、按目标对象批量读取
    （一个目标对象一条 SELECT … WHERE id = ANY($1) AND deleted_at IS NULL）；结果缓存在本事务内，写入目标记录时失效
10b. 约束（spec.constraints，ADR-063）：在最终记录上求值，变量 self、oldSelf（新建时同 self）、now、ref、parent、children；
    求值出错（含访问空值字段）视为违反；失败 → 422 rule_violated（业务文案）
11. 写入：INSERT … RETURNING *；UPDATE … RETURNING old.*, new.*（row_version + 1，updated_at、updated_by）；
    软删除设置 deleted_at、deleted_by
12. 关联：multiref 中间表、file / multifile 的 file_link 的差异更新（第 13.1.2 节）
13. 汇总：重算受影响的父记录，并重算父记录上依赖汇总的公式（第 7.7 节）；组成写时对正在写的父记录延迟并合并（7.5.1）
13a. 过账（Posting，ADR-065）与 13b. 转换回写（Conversion，ADR-066）：见本章 "过账与转换" 小节
14. 删除语义：处理引用本记录的子记录（第 7.8 节）
15. 历史：写入 record_history
16. 事件与副作用：写 outbox（CloudEvents，第 5.7.2 节）；需要审批的流转创建审批实例而不是直接改状态（第 11 章）
17. 审计：写入应用审计表
18. 幂等：把第 1b 步的幂等行置为 done 并写入 result（只含标识性字段，第 10.7 节）
19. 提交
```

- 第 3 步先于第 4 步：对无权操作的记录不暴露 row_version 是否匹配。
- 第 11 步的 INSERT 与 UPDATE（含软删除、assign、流转）**必须**总是设置 `updated_by` 与 `updated_at = now()`（即 `transaction_timestamp()`）：RLS 策略的 "本事务中由当前用户写入的行" 子句依赖这两列，使 `RETURNING` 能返回转移负责人后或新建的、不在本人读范围内的行（第 8.10 节）。
- 第 11 步的 UPDATE 用 `RETURNING old.*, new.*`（PG 19，见第 2.1.1 节）一次取得新旧值，供第 15 步历史和第 16 步事件使用，不再单独查询：

```sql
UPDATE app_crm.opportunity AS t
   SET stage = $2, total = $3, _calc_rev = $4,
       row_version = t.row_version + 1, updated_at = now(), updated_by = $5
 WHERE t.id = $1
RETURNING old.*, new.*;
```

- 第 10 步失败时返回全部错误，格式：`{code: "validation_failed", fieldErrors: [{field, reason, message}]}`（第 10.5.1 节）。
- **错误码**（第 10.5.1 节）：

| 情形 | code | HTTP |
|---|---|---|
| 记录不存在或不可读（第 2、3 步） | `not_found` | 404 |
| 无权执行该动作、字段不可写（第 3、5 步） | `forbidden` | 403 |
| row_version 不符（第 4 步） | `conflict` | 409 |
| 校验失败、规则不满足、状态机不允许（第 8、10 步） | `validation_failed` / `rule_violated` | 422 |
| 审批锁定（第 6 步） | `record_locked` | 422 |
| 引用了回填中的字段（第 6.11.1 节）、应用迁移中或停用 | `unavailable` | 503 |

### 7.5.1 组成写（主从单据，ADR-060、061）

父对象 `spec.relations.<名>.composition: true` 时，父的 create / update 请求可带明细数组 `<关系名>: [...]`，在同一事务中完成：

```
 1. 父记录第 2–8 步（判权、乐观锁、字段权限、审批锁、合并）；请求包含某关系的明细时对父记录求值 editableWhen，为假 → 422 rule_violated
 2. 父记录第 9 步公式（有组成关系时第 10、10b 步推迟到第 5 步）、第 11、12 步写父记录
 3. 明细按关系依次处理：先删除，再修改，最后新增；每行走完整的第 5–16 步（组成模式）：
    - 判权：父记录的 create / update 已判定；明细只应用字段级 deny / readOnly（取明细的 update 条目，没有时取 read 条目）
    - 新增：外键由系统填为父 ID，请求带了其他值 → 403；修改 / 删除：明细必须属于该父记录，否则 404（防止越权指向其他单据的明细）
    - 跨对象预取：一个关系的全部新增与修改行一次批量读取 ref 目标
    - 明细对父记录的汇总不立即重算，记入延迟集合；对其他对象的汇总照常执行
    - 明细历史逐行写入（action create / update / delete），事件 data 带 via: {object, id}
 4. 刷新延迟的汇总：只重算本次涉及的父记录，"静默" 执行（调用汇总函数、重算依赖的公式，不写 recalc 历史、不递增 row_version），结果并入父的最终记录
 5. 在最终记录上：检查 minItems / maxItems（不满足 → 422 validation_failed，field 为关系名），再执行父的第 10、10a、10b 步
 6. 父记录写一条历史与一个事件（新建为 create，修改为 update），事件 data 附 compositions: {<关系名>: {created, updated, deleted}}
```

- **请求格式**：create 的明细项只含字段值（不能带 `id`、`row_version`、`_delete`），超过 maxItems → 422；update 为补丁语义：新增行不带 `id`；修改行带 `id`（可带 `row_version`，不符 → 409）且只传变化的字段；删除行为 `{id, _delete: true}`；未列出的行不变。一次请求全部关系合计最多 500 行（更多行请分批 update）。
- **错误路径**：明细第 i 行（数组下标，从 0 起）的字段错误为 `<关系名>[i].<字段>`，非字段错误为 `<关系名>[i]`；`message` 前缀 "<关系标题>第 i+1 行："。任何一步失败整体回滚。
- **独立写明细**（`<app>.<child>.create / update / delete / restore`）：先按父读谓词锁定父记录并要求父的 `update` 权限（含 when），检查父的审批锁与 editableWhen；明细的外键不能修改；写完后父记录 `row_version + 1`、更新 `updated_at / updated_by`（并发编辑同一单据会收到版本冲突），新增时检查 maxItems、删除时检查 minItems；对父的汇总照常重算（之后运行父的约束，见 7.7）。
- 加锁顺序：父记录先于明细（独立写明细先不加锁读出父 ID，锁父，再锁明细）。
- 流转请求不携带明细数组（流转参数只含 `requiredFields`、`input` 与 `comment`，ADR-067）：需要同时改明细时先 update 再流转。流转 `guard` 与 `approval.when` 可用跨对象变量 `ref` / `parent` / `children`（ADR-062），在第 8 步按合并后的记录预取；`children` 的成本上界取组成关系的 `maxItems`。

**需要审批的流转：**

- 首次调用：第 8 步通过后，**不**执行第 11–15 步（不修改业务数据），在第 16 步创建审批实例（使记录处于审批锁定），第 17、18 步照常执行，返回 `{status: "pending_approval", approvalInstanceId}`。
- 审批通过后的执行（第 11.5.2 节第 4 条）：在**系统上下文**（7.3）中执行第 1、2 步（不执行第 1b 步；同一实例只执行一次由审批实例的 `executed_at` 保证）；**跳过**第 3 步（功能权限与行范围）、第 4 步（row_version）、第 5 步（字段权限）、第 6 步（审批锁）；执行第 7–19 步，其中第 7 步使用实例中冻结的流转 input，第 8 步**重新求值** guard、`requiredFields` 与输入校验，第 16 步**不再**创建审批。`updated_by` 与历史的 `actor_id` 记为发起人，审计中同时记录 `system` 与审批实例 ID。
- 执行失败：实例状态置为 `approved_failed`，释放审批锁，通知发起人；发起人可以重新发起流转。

## 7.6 公式

- 公式的依赖：CEL 编译后提取引用的 `self.<字段>`，构建依赖图，拓扑排序；有环则校验失败（第 5.16 节第 7 步）。
- 公式可以引用其他公式字段和汇总字段。依赖汇总字段的公式在汇总变化时由第 7.7 节重算。
- 求值错误（例如除以 0）时：字段写 NULL，并在响应中返回警告 `{code: "formula_error", field, message}`，不阻止写入。

## 7.7 汇总

- 子记录的 create、update（涉及被汇总字段、关系字段、`deleted_at`）、delete、restore 都会触发父记录重算。
- 重算必须与业务写入在同一事务中完成，因此不使用独立连接，而是调用 `app_<key>_sys` 中的 `SECURITY DEFINER` 函数 `rollup_<对象短码>_<字段短码>(p uuid)`。函数由迁移引擎生成：

```sql
-- 以 zeokeel_app_crm_migrator 创建（SET LOCAL ROLE zeokeel_app_crm_migrator）
CREATE FUNCTION app_crm_sys.rollup_t9q2w7e4r5_a1b2c3d4e5(p uuid) RETURNS void
LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  UPDATE app_crm.opportunity
     SET lines_total = (SELECT coalesce(sum(subtotal), 0)
                          FROM app_crm.opportunity_line
                         WHERE opportunity = p AND deleted_at IS NULL)
   WHERE id = p;
$$;
REVOKE ALL ON FUNCTION app_crm_sys.rollup_t9q2w7e4r5_a1b2c3d4e5(uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_crm_sys.rollup_t9q2w7e4r5_a1b2c3d4e5(uuid) TO zeokeel_app_crm_rw;
```

  - `search_path` 固定为 `pg_catalog, pg_temp`，函数体中的表一律带 schema 限定。
  - 函数属主为 `zeokeel_app_<key>_migrator`（BYPASSRLS），因此能读取当前用户不可见的子记录、更新不可见的父记录。这是 "`zeokeel_app_<key>_owner` 拥有应用全部对象" 规则（第 4.2.2 节）的**唯一例外**；为此 `zeokeel_app_<key>_migrator` 在 `app_<key>_sys` 上有 CREATE 权限（第 6.19.1 节）。
  - 只有 `zeokeel_app_<key>_rw` 有 EXECUTE；应用 schema 中函数的默认 PUBLIC EXECUTE 已撤销（第 6.19.1 节），其他角色不能调用。
  - 汇总定义变化时，switch 阶段 `CREATE OR REPLACE FUNCTION`，`CalcRev + 1` 并回填（第 6.11.1 节）。
- `count`、`sum` 汇总列的 DB 默认值为 `0`（第 6.3 节），函数中用 `coalesce(…, 0)`，因此新建父记录和没有子记录的父记录都为 0；`min`、`max`、`avg` 无子记录时为 NULL。
- 父记录涉及多条时（例如子记录换了父记录），按父记录 ID 升序调用，避免死锁。
- **重算依赖汇总的公式：** 汇总函数返回后，写入管道在同一事务中、在系统上下文（7.3）中重新加载父记录，按依赖顺序重算依赖该汇总字段的公式，有变化时一并 `UPDATE`（不递增 `row_version`、不更新 `updated_at`），然后恢复当前用户的会话变量。
- 父记录的汇总字段变化后，如果它又被祖父对象汇总，继续向上重算（最多 3 层），每层同样重算依赖的公式。
- 汇总改变父记录后，在同一事务中对父记录运行 `spec.constraints`（ADR-063，第 7.5 节第 10b 步）；失败返回 422 `rule_violated` 并整体回滚（例如明细写入使父单超出额度）。
- 组成写（7.5.1）时，明细对正在写的父记录的汇总延迟到明细全部写完后一次刷新，不写 recalc 历史；父记录被删除时，级联删除明细对它的汇总直接丢弃。
- 汇总引起的父记录变化**写**父记录的变更历史（`action = 'recalc'`，`actor_id` 为触发写入的当前用户，`changes` 只含汇总字段与重算的公式字段），并产生 `com.zeokeel.record.updated` 事件（`changes` 同上）；不递增 `row_version`。

## 7.8 软删除与引用

删除记录 R（软删除）时，对每个引用 R 的 ref 字段，按 DSL 中的 `onDelete`：

| onDelete | 行为 |
|---|---|
| `restrict` | 存在未删除的子记录时拒绝，返回子对象和数量 |
| `setNull` | 子记录的该字段置为 NULL（在系统上下文中执行，见 7.3；产生 updated 事件） |
| `cascade` | 子记录一并软删除（递归，最多 1000 条，超过则拒绝并提示使用批量删除） |

- **组成明细**（ADR-060，明细外键必须是 `cascade`）随父记录软删除，`deleted_at` 与父相同（同一事务时间）；不计入 1000 条上限（行数受 maxItems 约束），也不列入响应的 `cascaded`。

恢复（`restore`）R 时：只恢复 R 本身；预检唯一索引冲突；R 的父记录已删除时拒绝。级联删除的子记录不会自动恢复（响应中列出它们，可以单独恢复）。例外：R 有组成关系时，一并恢复 `deleted_at` 等于 R 原删除时间的明细（`UPDATE … WHERE <fk> = $1 AND deleted_at = $2`，逐行写历史与 restored 事件），并静默刷新 R 的汇总。

物理 FK 一律 `ON DELETE RESTRICT`，只在物理删除时起作用。

**软删除记录的清理：** 软删除记录保留 `Application.spec.retention.trashDays` 天后，由每天执行的清理任务（与回收站清理同一时间，第 11.6 节）物理删除：

- 以 `zeokeel_app_<key>_migrator` 执行，每批 500 条一个事务：先删除该批记录的中间表行、`record_share`、`search_doc`、`file_link`（不再被引用的文件按第 13 章转为 `orphan`）、评论（7.13），再 `DELETE FROM app_<key>.<表> WHERE id = ANY($1) AND deleted_at < $2`（`$2` = 当前时间 − trashDays）。
- 记录仍被引用（物理 FK `ON DELETE RESTRICT` 报 SQLSTATE `23001`；`NO ACTION` 的 FK 报 `23503`，两者同样处理）时，用 SAVEPOINT 跳过该记录，下次再试。中间表行两个方向都删除（该记录作为 `source_id` 与作为 `target_id` 的行）；存在语义向量表 `search_vec` 时同 `search_doc` 一并删除。
- 物理删除不产生事件；审计按分区保留期清理；`record_history` 不自动删除（第 4.5.5 节）。

## 7.9 变更历史

```sql
CREATE TABLE app_<key>_sys.record_history (
  id          uuid NOT NULL,
  object_id   text NOT NULL,           -- 对象稳定 ID
  record_id   uuid NOT NULL,
  at          timestamptz NOT NULL,
  actor_id    uuid NOT NULL,           -- 操作人；审批通过后执行的流转为发起人；onDelete setNull 等其他系统上下文操作为 system 用户 ID
  client_id   text,
  action      text NOT NULL,           -- create | update | delete | restore | assign | transition | action | recalc
  transition  text,                    -- 流转名或动作名
  changes     jsonb NOT NULL,          -- {"<字段稳定 ID>": [旧值, 新值]}
  trace_id    text,
  PRIMARY KEY (id, at)
) PARTITION BY RANGE (at);
CREATE INDEX ix_record_history_record ON app_<key>_sys.record_history (object_id, record_id, at DESC);
```

- 按月分区；分区由分区维护任务创建与删除（第 11.6 节）。
- `changes` 以字段稳定 ID 为键，改名后历史仍然正确。新旧值来自第 7.5 节第 11 步的 `RETURNING old.*, new.*`。
- 读取历史（`<object>.history`）时按当前用户的字段权限过滤：不可读字段的变更不返回。
- 敏感字段的历史值在 `changes` 中保存为 `"***"`（配置项 `history.mask_sensitive`，默认 true）。

## 7.10 自动编号

```sql
CREATE TABLE app_<key>_sys.counter (
  field_id   text NOT NULL,
  scope_key  text NOT NULL,           -- reset=never 时为 ""；yearly 时为 "2026"；monthly 时为 "2026-12"（按应用时区）
  next_value bigint NOT NULL,         -- 最后一个已发出的号（名称沿用，语义为 "已发出的最大值"）
  PRIMARY KEY (field_id, scope_key)
);
```

取号在写入事务内执行：

```sql
INSERT INTO app_crm_sys.counter AS c (field_id, scope_key, next_value)
VALUES ($1, $2, 1)
ON CONFLICT (field_id, scope_key) DO UPDATE SET next_value = c.next_value + 1
RETURNING next_value;
```

- 第一次取号插入 1 并返回 1；之后每次加 1 并返回新值。
- 事务回滚会让号码被回收（不会出现空号）；代价是同一计数器的写入串行化。
- 格式占位符：`{yyyy}` `{yy}` `{mm}` `{dd}` `{seq:N}`（补零到 N 位）。
- DSL 校验（第 5.16 节第 5 步）：`reset: yearly` 时 `format` 必须含 `{yyyy}` 或 `{yy}`；`reset: monthly` 时还必须含 `{mm}`。否则重置后的号码会与自动编号唯一索引（第 6.4 节）冲突。

## 7.11 批量操作（P1）

- `bulk_update`、`bulk_transition`、`bulk_delete`：输入为 `ids`（最多 1000）或 `filter`（最多影响 10000 条）。
- 每 100 条一个事务；事务内每条记录使用 SAVEPOINT，逐条走写入管道第 2–17 步；单条失败时回滚到该 SAVEPOINT，记录失败原因，继续处理下一条。第 1 步（含 snapshot_no 检查）每个事务执行一次。
- 作为后台任务执行（第 11 章），返回任务句柄；任务的 `platform.job.progress` 记录进度，`result` 给出成功数和失败明细。
- 风险等级为高，默认需要人工确认，确认页展示受影响的记录数和前 20 条样例。

## 7.12 导入导出（P1）

| 项目 | 导入 | 导出 |
|---|---|---|
| 格式 | CSV（UTF-8，带 BOM 可选）、XLSX | CSV、XLSX |
| 上限 | 10 万行 / 文件 50 MB | 受导出额度限制（第 8 章），默认每人每天 10 万行 |
| 流程 | 上传 → 解析表头 → 字段映射（可由 AI 建议）→ 预检（逐行走校验，不写入）→ 确认 → 后台执行 | 按 query 条件后台生成文件，完成后通知下载 |
| 写入方式 | 逐行走写入管道（触发校验、公式、汇总、事件；可选择不触发自动化：参数 `trigger_automation: false`，事件照常写入 outbox 但带扩展属性 `zeokeelnoautomation: true`，第 5.7.2 节）；分批与失败隔离同 7.11 | 读取走查询编译器（行级和字段级权限） |
| 匹配已有记录 | 可指定唯一字段做 upsert | — |
| 人员、部门、关联列 | 可填 ID 或可读名称，按 7.12.1 解析 | 默认导出可读名称（7.12.2），导出的文件可原样导入 |
| 界面 | 应用站点列表页 "导入" / "导出"（12.3.6） | 同左 |

- 导入能力的 `mode`：`precheck`（默认，逐行校验不写入）、`execute`（写入）、`template`（ADR-054：不需要 `file_id`，生成只有表头的 XLSX 模板——表头为可导入字段的标题，按 DSL 顺序，不含系统字段与计算字段——结果 `{fileId, name}`，与导出文件一样只有本人可下载）。`template` 与 `precheck` 不写入业务数据。
- 导入文件经 `<app>.file.upload` 以 `purpose: "import"` 上传（第 13.1.3 节）：不需要 `field`，要求对对象有授予 `create` 的条目；只接受 CSV、XLSX，≤ 50 MB；文件不关联记录，只有上传者可读，24 小时后按孤儿清理。
- 导入与导出能力的 `Confirm` 为 `none`、`Risk` 仍为 `high`（ADR-054）：界面上导入自带 "预检 → 确认导入" 两步，导出只读，因此不再弹出确认对话框；MCP 通道按第 10.6.2 节第 3 条（`Risk ≥ high`）仍需人工确认。批量修改、批量流转、批量删除仍为 `Confirm = human`（7.11）。

### 7.12.1 导入时解析人员、部门与关联（ADR-053）

单元格中的值按字段类型解析为 ID；多值字段（`multiuser`、`multiref`）以 `;`、`,`（含全角）分隔，逐个解析。空单元格不写入。

| 字段类型 | 可填写 | 匹配范围 |
|---|---|---|
| `user` / `multiuser` | 用户 ID、用户名、邮箱（不区分大小写）、显示名，或 "显示名（用户名）"（全角或半角括号，导出重名用户时使用的格式） | `platform.users` 中非服务账号的用户（含已停用，迁移历史数据时需要）；多个匹配中只有一个 `active` 时取它 |
| `department` | 部门 ID、部门编码（`code`）、部门名称，或路径 "上级/…/名称"（`/` 或全角 `／` 分隔，可从任一级开始写，例如 "销售部/华东"） | 全部部门；多个匹配中只有一个 `active` 时取它 |
| `ref` / `multiref`（同应用） | 记录 ID、目标对象的唯一业务字段（自动编号字段，或只含该字段的 `unique` 索引字段）的值、目标对象 `titleField` 的值 | 当前用户可读的未删除目标记录（行级权限）；先按唯一业务字段匹配，再按标题匹配 |
| 跨应用 `ref` | 只接受记录 ID（不解析） | — |

- 先按 ID（合法 UUID）原样传入写入管道，由第 7.1 节的引用检查判定是否存在；否则按上表匹配。
- 解析在预检与执行中都进行；一个文件中相同的值只解析一次。导入任务开始前统一解析，同一文件中新建的记录不能被后续行按名称引用（需分两次导入）。
- 找不到或匹配到多个时，该行失败（不影响其他行），失败明细 `code = validation_failed`，`fieldErrors[]` 的 `reason` 为 `FieldValueNotFound` 或 `FieldValueAmbiguous`，`message` 用业务语言，例如：
  - "找不到人员 “张三”，请填写系统中的用户名、姓名或邮箱"；"有 2 位人员都叫 “张三”，请改填用户名或邮箱"；
  - "找不到部门 “华东”，请填写部门名称、编码或带上级的路径（如 “销售部/华东”）"；"有 2 个部门都叫 “华东”，请填写带上级的路径（如 “销售部/华东”）"；
  - "找不到客户 “某某公司”，请填写客户的名称或编号"；"有 2 条客户的名称都是 “某某公司”，请改填编号"（目标对象没有唯一业务字段时为 "请先修改重名的客户，或导入后在页面上选择"）。
- 平台没有注入组织目录（`data.Deps.Directory`）时人员、部门只接受 ID。

### 7.12.2 导出可读名称（ADR-053）

导出时人员、部门、关联列默认输出可读名称（多值以 `;` 连接），保证 "导出 → 原样导入" 能还原同样的引用：

- 人员：显示名；同名用户不止一位时为 "显示名（用户名）"。
- 部门：名称；重名时为能区分的最短路径 "上级/名称"（仍不能区分时为部门编码，最后为 ID）。
- 关联（同应用）：目标记录 `titleField` 的值；该值在当前用户可读的记录中不唯一时，改为唯一业务字段的值（没有时为记录 ID）。目标记录不可读或不存在时为 ID。跨应用引用为 ID。
- 导出参数 `raw_ids: true` 时上述各列一律输出 ID（供系统间对接）。

## 7.13 评论（P1）

```sql
CREATE TABLE app_<key>_sys.comment (
  id          uuid PRIMARY KEY,
  object_id   text NOT NULL,           -- 对象稳定 ID
  record_id   uuid NOT NULL,
  parent_id   uuid REFERENCES app_<key>_sys.comment (id),   -- 回复的评论；只允许一层回复
  author_id   uuid NOT NULL,
  body        text NOT NULL,           -- 纯文本 + @ 提及标记，≤ 10000 字符
  mentions    uuid[] NOT NULL DEFAULT '{}',                 -- 被 @ 的用户 ID
  created_at  timestamptz NOT NULL,
  edited_at   timestamptz,
  deleted_at  timestamptz,
  deleted_by  uuid,
  CHECK (char_length(body) <= 10000)
);
CREATE INDEX ix_comment_record ON app_<key>_sys.comment (object_id, record_id, created_at);
```

- 能力：`<app>.comment.list`、`<app>.comment.create`、`<app>.comment.delete`（第 10.4.2 节）。
- 读取与发表：要求当前用户对该记录可读（经查询编译器按行级谓词判定，第 8.4 节 `read` 是评论读取的前提）；记录不可读时返回 `not_found`。
- 删除：作者本人或应用 `admin`；软删除，列表中显示 "评论已删除"。
- @ 提及：只通知对该记录可读的被提及用户；对不可读的用户不发通知，也不在响应中透露其不可读。通知通过 outbox 事件 `com.zeokeel.comment.created` 发送（第 11 章）。
- 评论随记录的物理删除一并删除（7.8）。

## 7.14 过账与转换（ADR-065、066）

代码位置：`internal/data/posting.go`（过账、台账、冲销、延迟汇总）、`internal/data/conversion.go`（转换能力、回写与冲回）。两者都在一次写调用的同一事务内执行，任何一步失败整体回滚；不经过异步流程。

**台账 `posting_entry`：**

```sql
-- 按 source_id 哈希分为 32 个分区 posting_entry_p00…p31，主键 (id, source_id)（ADR-533）
CREATE TABLE app_<key>_sys.posting_entry (
  id             uuid PRIMARY KEY,
  posting_id     text NOT NULL,          -- Posting 或 Conversion 的稳定 ID（pst_… / cnv_…）
  kind           text NOT NULL,          -- posting | conversion
  source_object  text NOT NULL,          -- 源对象稳定 ID
  source_id      uuid NOT NULL,          -- 源表头记录
  source_line_id uuid,                   -- 源明细（for / 转换明细）；表头级过账为空
  target_object  text NOT NULL,          -- 目标对象稳定 ID（转换为目标单据对象）
  target_id      uuid NOT NULL,          -- 目标记录（转换为目标单据）
  deltas         jsonb NOT NULL,         -- {"qty":"12.500"}：按目标列小数位舍入后的十进制字符串
  generation     int  NOT NULL DEFAULT 1,-- 同一（过账, 源单, 源行, 目标）第几次过账（冲销后再过账递增）
  at             timestamptz NOT NULL,
  actor          uuid NOT NULL,          -- 写入管道的 actor（审批通过后的执行为发起人）
  reversed_at    timestamptz,
  reversed_by    uuid
);
CREATE UNIQUE INDEX ux_posting_entry_active ON app_<key>_sys.posting_entry
  (posting_id, source_id, coalesce(source_line_id, source_id), target_id) WHERE reversed_at IS NULL;
CREATE INDEX ix_posting_entry_source ON app_<key>_sys.posting_entry (source_object, source_id);
CREATE INDEX ix_posting_entry_target ON app_<key>_sys.posting_entry (target_object, target_id);
```

已有应用由 `zeokeel upgrade` 的应用系统表升级补建（`CREATE … IF NOT EXISTS`，第 15.4 节）。

### 7.14.1 过账（第 13a 步）

在 `opTransition` 写入新状态与关联之后、汇总 / 历史 / 事件（第 13–16 步）之前执行；审批通过后的执行（`RunApprovedTransition`，第 11.5.2 节第 4 条）走同一路径，因此同样过账。需要审批的流转在首次调用时不过账（不修改业务数据）。对本次流转 `t`：

1. **冲销：** 源对象上 `reverseOn` 含 `t` 的每个 Posting，按台账冲销本源单据未冲销的条目（7.14.3）。以本对象为目标、`reverseOn` 含 `t` 的 Conversion 冲回已转数量（7.14.4）。
2. **求值：** 源对象上 `on` 含 `t` 的每个 Posting：`for` 为组成关系时，以系统上下文读取该源单据未删除的明细（按 ID 升序，同一调用内按关系缓存），逐行求值；省略 `for` 时只对源记录求值一次。变量 `self`（源记录）、`line`（当前明细）、`user`、`now`。`where` 为假的行跳过；`key` 与 `set` 的结果按目标字段类型转换（日期 / 时间按应用时区格式化，可空 key 用 `line.?batch_no` 得到 NULL）；`increment` 的结果按目标列小数位银行家舍入为十进制字符串，整数字段不接受小数，结果为空视为不变。表达式出错 → 422 `rule_violated`（"「过账标题」的表达式无法计算：…"）。
3. **合并：** 全部 op 按（目标对象名, key 的规范 JSON）排序，同一目标合并：增量十进制精确相加，`set` 后者覆盖，每个源行的增量单独保留（每行一条台账）。
4. **解析目标（按第 3 步顺序）：** 以系统上下文按 key 查找未删除的目标（NULL 用 `IS NOT DISTINCT FROM`）。找不到时：
   - `create: true`：新建，初值 = 字段默认值 + key + `set`，增量字段从 0 起算，`owner_id` 为空，执行公式与自动编号；`INSERT … ON CONFLICT DO NOTHING`——被并发事务抢先新建时等待其提交后改用已有记录。新建写历史（action `posting`）与 `record.created` 事件。
   - 否则 422 `rule_violated`，`details.reason = "posting_target_missing"`，消息为业务文案，如 "未找到对应的预算：研发部 2026 差旅，无法预算占用"（key 值按目标字段顺序列出）。
5. **加减（按（目标对象稳定 ID, 记录 ID）顺序）：** `SELECT … FOR UPDATE` 锁定目标；先写台账（每个源行一条，`generation` = 已有同键条目最大值 + 1；`INSERT … ON CONFLICT DO NOTHING` 未插入说明同一源行已过账且未冲销 → 409 `conflict`，`details.reason = "already_posted"`）；再以系统上下文 `systemPatch`：SQL 中 `col = coalesce(col, 0) + round($Δ::numeric, scale)`、`set` 赋值，随后公式 → constraints（在已持有行锁的目标行上求值，失败 → 422 `rule_violated`，如 "库存不足"）→ 历史（action `posting`）与 `record.updated` 事件。
6. **延迟汇总：** 第 4、5 步中目标记录引起的汇总（第 7.7 节）不立即重算，全部目标写完后按（对象定义顺序, 父记录 ID）一次刷新（写 `recalc` 历史，父记录的 constraints 照常运行）。

**并发正确性（不使用表锁、advisory lock 或 SERIALIZABLE）：**
- 源单据在第 2 步已被 `FOR UPDATE` 锁定，同一单据的并发流转串行化；
- 余额类约束（如 `self.qty >= 0.0`）总在持有目标行锁时求值，两个事务并发扣减同一余额只有一个成功；
- 目标行锁的顺序是（目标对象 ID, 记录 ID），冲销与转换回写使用同一顺序；汇总父记录总在全部目标行锁之后按 ID 顺序加锁。两张单据各含 A、B 两行但顺序相反、或不同仓库物料顺序相反时不会互相等待成环；
- 台账部分唯一索引防止重复过账（例如绕过流转把单据改回草稿再确认）。

### 7.14.2 十进制精度

CEL 中 decimal / money 是 double。过账只在求值阶段使用 double：增量按目标列小数位舍入（基于 double 的最短十进制表示，与公式写回一致）后，以十进制字符串在 SQL 中做 numeric 加法；同一目标的多行在 Go 中用有理数精确相加。台账记录的是舍入后的值，冲销用同一值取反，不累积误差。

### 7.14.3 冲销

`SELECT … FROM posting_entry WHERE posting_id = $1 AND source_id = $2 AND reversed_at IS NULL ORDER BY target_object, target_id, id FOR UPDATE`；按目标记录合并反向增量，按（目标对象 ID, 记录 ID）顺序锁定目标并 `systemPatch`（history action `posting_reverse`，同样运行 constraints，例如冲销入库导致库存为负时失败），最后标记 `reversed_at = 事务时间`、`reversed_by = actor`。没有未冲销条目时什么也不做。目标记录已删除时 → 422 `rule_violated`（"相关的…已被删除，无法更新"）。

### 7.14.4 转换

能力 `<app>.<from>.<name>`（Verb `action`，mutation，Tier 同 update，第 10.4 节），入参：

```json
{"id": "<源单据 ID>", "lines": [{"source": "<源明细 ID>", "qty": 2.5}], "values": {"<目标表头字段>": "覆盖值"}, "idempotency_key": "…"}
```

输出 `{object: <目标对象名>, id, row_version}`。执行顺序（同一事务）：

1. 锁定源单据：读行谓词 + 源对象上 `<name>` 动作授权（第 8 章，Conversion 名作为源对象的动作登记），`FOR UPDATE`；不可读 → 404，无动作权限 → 403。
2. `when` 为假 → 422 `rule_violated`（"当前单据不满足「标题」的条件"）。
3. 表头映射 `map`（变量 `self` = 源表头、`user`、`now`），再以 `values` 覆盖。
4. 以系统上下文读取源明细并 `FOR UPDATE`（按 ID 升序）。传 `lines` 时只处理列出的明细（不属于该单据或已删除 → 404）；`lines.where` 为假的行跳过（明确列出的行 → 422）。有 `quantity` 时每行数量 = 请求的 `qty`（必须 > 0 且不超过剩余 `source − converted`，超过 → 422 `rule_violated`，`details.remaining`）或缺省为剩余数量；剩余为 0 的行跳过（明确列出的行 → 422）。明细映射 `lines.map`（变量 `line`、`self`），目标数量字段 = 转换数量，指向源明细的 ref 字段 = 源明细 ID。没有可转换的明细 → 422（"没有可以…的明细"）。
5. 以**调用者身份**组成创建目标单据（第 7.5.1 节：目标对象 `create` 权限、默认值、带值、公式、校验、约束、汇总、历史与事件）；无目标 `create` 权限 → 403。
6. 以系统上下文逐行回写：先写台账（`kind = conversion`，`target_id` = 新目标单据），再 `systemPatch` 源明细 `converted += 数量`（history action `conversion`），由源明细上的约束（如 `self.converted_qty <= self.qty`，"转换数量超过剩余数量"）保证并发下不超转。汇总延迟同 7.14.1 第 6 步。
7. 在源单据上发 `record.converted` 事件（`data.conversion`、`data.target {object, id}`、`data.record`）。

**冲回：** 目标单据被删除（`opDelete`），或执行了 Conversion 的 `reverseOn` 流转时，按台账 `WHERE posting_id = <转换 ID> AND target_id = <目标单据> AND reversed_at IS NULL` 冲回源明细的已转数量（history action `conversion_reverse`），顺序与 7.14.3 相同。**恢复**已删除的目标单据时，按删除时冲销的条目（`reversed_at` = 删除的事务时间）重新回写并写新台账（`generation` 递增）；期间源明细已被再次转换、剩余不足时源明细约束失败，恢复整体回滚。

**限制：** 目标单据创建后再修改明细数量不会同步回写（回写值以创建时为准）；不支持多张源单合并为一张目标单；源单据删除不影响已生成的目标单据与台账。
