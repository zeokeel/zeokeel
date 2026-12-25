# 04 存储：数据库、schema、角色与表结构

本章的 SQL 以 PostgreSQL 19 为准（第 2.1.1 节）。角色与 schema 名中的 `<key>` 是应用 key，示例中以 `crm` 代入（第 00 章 "占位符"）。

## 4.1 数据库布局

- 一个部署使用**一个 PostgreSQL 数据库**，默认名为 `zeokeel`。**同一 PG 集群只允许一套部署**：PostgreSQL 角色是集群全局的，两套部署会争用同名角色（`zeokeel_runtime`、`zeokeel_app_crm_rw` 等）。`zeokeel init` 发现 `zeokeel_migrator` 或 `zeokeel_runtime` 已存在时拒绝执行；`zeokeel doctor` 检查 `pg_database` 中属主为 `zeokeel_admin` 的数据库只有配置中的这一个。
- 平台数据放在 schema `platform`。
- 每个应用占用四个 schema：

| schema | 内容 | 创建时机 |
|---|---|---|
| `app_<key>` | DSL 生成的业务表 | 创建应用时 |
| `app_<key>_sys` | 应用的系统表与生成的函数（本章 4.6） | 创建应用时 |
| `app_<key>_trash` | 回收站中的表、迁移前备份 | 创建应用时 |
| `app_<key>_bi` | BI 视图（第 6.18 节） | 首次在 DSL 中开启 BI 时 |

- **测试环境（v2，第 6.20 节）：** 应用的测试环境另占三个 schema，结构与正式版的同名 schema 完全相同（同一迁移引擎、同一系统表 DDL），只是存储键 `<sk>` = `<key>_test`（第 00 章）：

| schema | 内容 | 创建时机 |
|---|---|---|
| `app_<key>_test` | 测试版业务表（运行当前草稿） | 创建测试环境时（第 6.20.2 节） |
| `app_<key>_test_sys` | 测试版系统表（含它自己的 `dsl_version`、`current_state`、`role_binding`、`audit` 等） | 同上 |
| `app_<key>_test_trash` | 测试版回收站 | 同上 |

  测试环境没有 BI schema 与 BI / SQL 登录角色。本章其余各节中写作 `app_<key>*`、`zeokeel_app_<key>_*` 的规则，凡未注明 "仅正式版" 的，对测试环境以 `<sk>` 代入同样适用。

- database 模式（每个应用独立数据库）在 MVP 中**不实现**。代码中通过 "应用存储定位器" 访问应用，定位器根据 `platform.app.storage_mode`（第 4.5.3 节，MVP 只有 `schema`）返回该应用的 schema 名与角色名，为以后留出扩展点。
- 禁止在 `public` schema 中创建任何对象。初始化时执行 `REVOKE ALL ON SCHEMA public FROM PUBLIC`（PG 19 默认已不向 PUBLIC 授予 `CREATE`，此语句同时撤销 `USAGE`）。

## 4.2 角色

全部 PostgreSQL 角色以 `zeokeel_` 开头（第 00 章 "数据库角色"）。`<key>` 最长 24 个字符，最长的角色名 `zeokeel_app_<key>_migrator` 为 44 字节；测试环境的 `zeokeel_app_<key>_test_migrator` 为 49 字节（v2），均不超过 PG 的 63 字节上限。测试环境有三个功能角色 `zeokeel_app_<key>_test_owner`（BYPASSRLS）、`_test_migrator`（BYPASSRLS）、`_test_rw`，属性、成员关系与授权和正式版的同名角色完全相同（以 `<sk>` 代入第 4.2.2、4.2.4 节）；没有 `_test_bi`。

### 4.2.1 登录角色（LOGIN）

| 角色 | 属性 | 成员关系 | 创建者 | 用途 |
|---|---|---|---|---|
| `zeokeel_admin` | LOGIN、CREATEROLE、BYPASSRLS；数据库 `zeokeel` 的属主 | `zeokeel_platform_owner`、`zeokeel_migrator`（均为 `INHERIT FALSE, SET TRUE`；`upgrade` 经由该成员关系链 `SET ROLE` 到各应用的 `zeokeel_app_<key>_owner`，第 15.4 节）；`pg_read_all_stats` 的 ADMIN OPTION（超级用户授予，用于转授 `zeokeel_migrator`） | 超级用户（第 15.3.2 节第 1 步） | 只在 `init` 和 `upgrade` 时使用，由安装人员提供密码，**不写入**运行时配置文件 |
| `zeokeel_migrator` | LOGIN、CREATEROLE、BYPASSRLS；`CREATE ON DATABASE zeokeel` | `pg_read_all_stats`（`INHERIT TRUE`；迁移预检读取其他会话的 `pg_stat_activity`，第 6.6.4 节）；`zeokeel_platform_owner`；每个应用的 `zeokeel_app_<key>_owner`、`zeokeel_app_<key>_migrator`（均为 `INHERIT FALSE, SET TRUE`）；它创建的全部应用角色的 ADMIN OPTION | `zeokeel_admin`（`init`） | 迁移引擎：建 schema、建应用角色、DDL、回填、备份、分区维护、BI 登录角色管理（第 6 章） |
| `zeokeel_runtime` | LOGIN | `zeokeel_platform_rw`；每个应用的 `zeokeel_app_<key>_rw`（均为 `INHERIT FALSE, SET TRUE`） | `zeokeel_admin`（`init`） | 运行时读写 |
| `zeokeel_sql_<key>` | LOGIN | `zeokeel_app_<key>_bi`（`INHERIT TRUE`，与 `zeokeel_bi_<key>` 相同） | `zeokeel_migrator` | 只读 SQL 工具（P2）：只能读取 `app_<key>_bi` 视图，读不到 `app_<key>`、`app_<key>_sys` 中的表；要求应用已开启 BI 视图（第 6.18 节）。SQL 工具的每次查询只做只读事务（`BEGIN READ ONLY`）、语句超时与返回行数上限，不做语法树改写（第 19 章 Q12）。密码不存库：每个实例以平台签名密钥派生（用途 `sql_login`，第 4.4 节），能力 `<app>.sql.query` 在登录失败时经迁移器连接池创建角色或重设密码后重试一次（第 10.4.5 节） |
| `zeokeel_bi_<key>` | LOGIN、`CONNECTION LIMIT 5` | `zeokeel_app_<key>_bi`（`INHERIT TRUE`） | `zeokeel_migrator` | 企业 BI 工具（P1）。创建时无密码；密码由能力 `<app>.bi.credentials.reset` 生成，只显示一次（第 6.18 节） |

- 运行中的平台进程**禁止**持有 `zeokeel_admin` 的凭据。
- `zeokeel_migrator` 必须具有 BYPASSRLS：只有超级用户或自身具有 BYPASSRLS 的角色才能创建带 BYPASSRLS 的角色（`zeokeel_app_<key>_owner`、`zeokeel_app_<key>_migrator`；PG 19，见第 2.1.1 节）。同理 `zeokeel_admin` 必须具有 BYPASSRLS 才能创建 `zeokeel_migrator`，因此 `zeokeel_admin` 只能由超级用户创建。
- CREATEROLE 只能管理自己创建、并持有 ADMIN OPTION 的角色，不能授予 SUPERUSER、REPLICATION 等自身没有的属性（PG 19，见第 2.1.1 节）。因此应用角色一律由 `zeokeel_migrator` 创建，运行时不持有 CREATEROLE。
- 创建应用分两步：运行时把 "创建应用" 请求写入 `platform.app`（状态 `provisioning`）并入队任务 `app.provision`，由迁移器连接池执行建角色、建 schema、授权（第 4.2.4 节、第 6.19.1 节）。
- 创建者自动获得的成员关系只有 ADMIN OPTION（`INHERIT FALSE, SET FALSE`），因此 `zeokeel_migrator` 创建应用角色后必须显式执行 `GRANT … WITH INHERIT FALSE, SET TRUE`，才能 `SET ROLE` 到这些角色。
- 三个长期登录角色（`zeokeel_admin`、`zeokeel_migrator`、`zeokeel_runtime`）及 `zeokeel_bi_<key>`、`zeokeel_sql_<key>` 的密码必须是 SCRAM-SHA-256 校验串：平台在客户端计算校验串（`SCRAM-SHA-256$4096:…`）后作为 `PASSWORD` 发送，明文密码不出现在 SQL 和服务器日志中。`zeokeel_admin` 由安装人员创建，也必须使用 SCRAM-SHA-256。`zeokeel doctor` 检查服务器参数 `password_encryption = scram-sha-256`（读取 `pg_authid` 中的校验串需要超级用户，因此不逐个检查）。
- `zeokeel doctor` 同时检查上表中各角色的属性（LOGIN、CREATEROLE、BYPASSRLS）与成员关系选项，以及第 4.1 节的同集群单部署规则。

### 4.2.2 功能角色（NOLOGIN）

| 角色 | 属性 | 权限 |
|---|---|---|
| `zeokeel_platform_owner` | — | 拥有 `platform` schema 及其全部对象 |
| `zeokeel_platform_rw` | — | `platform` 的 `USAGE`；`platform` 中表的权限按第 4.5 节索引表的 "rw 权限" 列授予（审计类表只有 `INSERT`、`SELECT`） |
| `zeokeel_app_<key>_owner` | BYPASSRLS | 拥有该应用的四个 schema 及其中对象（例外见下）；`platform` 的 `USAGE`（RLS 策略引用平台闭包表，建策略时需要解析表名；不授予平台表的任何表权限） |
| `zeokeel_app_<key>_migrator` | BYPASSRLS | `app_<key>`、`app_<key>_sys`、`app_<key>_trash` 的 `USAGE` 及其中表的 DML；`app_<key>_sys` 上的 `CREATE`（汇总函数）；`round_half_even` 的 `EXECUTE`（汇总过滤，第 6.19.1 节） |
| `zeokeel_app_<key>_rw` | — | `app_<key>`、`app_<key>_sys` 的 `USAGE`；`app_<key>` 中表的 DML（RLS 对其生效）；`app_<key>_sys` 中按表授权（第 4.6 节）；汇总函数与 `round_half_even` 的 `EXECUTE`；`platform` 的 `USAGE`，`platform.user_closure`、`platform.department_closure`、`platform.user_department`、`platform.group_member` 的 `SELECT`（行范围与共享谓词使用，第 8.5、8.10 节）；`platform.department` 列 `id`、`is_company` 的 `SELECT`（公司行范围与公司字段校验，ADR-095）；`platform.job` 的 `INSERT` 与列 `unique_key`、`status` 的 `SELECT`（outbox 分发器在同一事务中生成任务，第 11.2 节；`ON CONFLICT` 推断唯一索引需要这两列的 `SELECT`）；`platform.quota_usage` 的 `SELECT, INSERT, UPDATE`（导出、导入、批量操作在同一事务中预扣额度并入队，第 8.12 节） |
| `zeokeel_app_<key>_bi` | — | `app_<key>_bi` 的 `USAGE` 与其中视图的 `SELECT` |

**属主规则与例外：** 应用中的对象一律由 `zeokeel_app_<key>_owner` 拥有。唯一例外是汇总函数 `app_<key>_sys.rollup_*`（`SECURITY DEFINER`，第 7.7 节）：它需要越过 RLS 读取全部子记录，因此属主为 `zeokeel_app_<key>_migrator`（BYPASSRLS），由该角色凭 `app_<key>_sys` 上的 `CREATE` 权限创建。

BI 视图属主为 `zeokeel_app_<key>_owner`。该角色具有 BYPASSRLS（迁移 DDL 中外键校验以属主身份扫描数据，`FORCE ROW LEVEL SECURITY` 下没有 BYPASSRLS 会报错或漏检），视图因此能读取全部行，行范围由视图定义自身限定（第 6.18 节）。owner 为 NOLOGIN，只能经 `zeokeel_migrator`（本身已有 BYPASSRLS）`SET ROLE` 到达，任何登录角色都不因此获得新能力。

**授权规则：**

- `platform` 与 `app_<key>_sys` 中的表对 rw 角色的权限，必须在建表的同一事务中用 `GRANT` 逐表显式授予；**禁止**在这两个 schema 上用 `ALTER DEFAULT PRIVILEGES … GRANT … ON TABLES` 向 rw 角色授权。原因：两个 schema 中都有分区表，分区由维护任务按需创建，默认权限会使新分区对 rw 角色直接授予 `UPDATE`、`DELETE`，绕过 "审计只能追加"。分区不单独授权，只能经由父表访问。`app_<key>`（没有分区表）可以用默认权限向 rw、migrator 授予 DML，`app_<key>_sys`、`app_<key>_trash` 可以用默认权限向 migrator 授予 DML（第 6.19.1 节）。
- 函数默认对 PUBLIC 授予 `EXECUTE`。每个会创建函数的角色（`zeokeel_platform_owner`、`zeokeel_app_<key>_owner`、`zeokeel_app_<key>_migrator`）在角色创建后，以该角色身份（`SET LOCAL ROLE` 之后）执行一次：
  ```sql
  ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC;
  ```
  必须使用全局形式（不带 `IN SCHEMA`）：按 schema 设置的默认权限只能在全局默认之上追加，不能撤销全局默认授予 PUBLIC 的 `EXECUTE`。此外每个生成的函数在创建后仍显式执行 `REVOKE ALL ON FUNCTION … FROM PUBLIC`，并只 `GRANT EXECUTE` 给需要的角色（第 7.7 节）。

**业务角色不是 PG 角色：** `platform_admin`、`auditor`、`rol_admin` 等是平台的业务角色（第 8.3 节），与本节的 PostgreSQL 角色无关。

### 4.2.3 每个事务的会话设置

所有连接上的角色切换与会话变量都**必须**在事务内用 `SET LOCAL` / `set_config(…, true)` 设置，事务结束自动还原，连接归还连接池时不残留状态。`SET LOCAL ROLE` 不能使用绑定参数：角色名来自快照中的白名单（由应用 key 拼出），用 pgx `pgx.Identifier{name}.Sanitize()` 引用后拼接，禁止拼接任何调用方输入。

`zeokeel_runtime` 自身没有任何对象权限（全部成员关系都是 `INHERIT FALSE`），因此**每个事务必须先 `SET LOCAL ROLE`**，且一个事务只使用一个功能角色：

| 事务访问的数据 | 角色 |
|---|---|
| 某个应用的业务表与系统表（含 RLS 依赖的平台闭包表、outbox 分发写 `platform.job`、`platform.audit.query` 带 `app` 参数时读取 `app_<key>_sys.audit`） | `zeokeel_app_<key>_rw` |
| `<app>.<obj>.export`、`import`、`bulk_*`：额度预扣（`platform.quota_usage`）、任务入队（`platform.job`）、应用幂等行与应用审计 | `zeokeel_app_<key>_rw`（一个事务完成，第 8.12 节） |
| 其余平台表 | `zeokeel_platform_rw` |

除上表第二行外，一次调用需要同时写平台表与应用表时（例如应用能力的确认记录，第 10.6.3 节），在两个事务中分别完成，以幂等键（第 10.7 节）或 `platform.job.unique_key` 保证重放安全。

**运行时：**

```sql
BEGIN;
SET LOCAL ROLE zeokeel_app_crm_rw;
SELECT set_config('zeokeel.user_id',    $1, true),   -- 用户 ID（uuid 文本）
       set_config('zeokeel.role_ids',   $2, true),   -- 有效角色 ID，PG 数组字面量，例如 '{rol_admin,rol_01JF8Z6X3T8ZK4MNT9Q2W7E4R6}'
       set_config('zeokeel.dept_ids',   $3, true),   -- 用户所属部门 ID，PG 数组字面量，例如 '{0193b2c4-…}'；无部门为 '{}'
       set_config('zeokeel.request_id', $4, true);   -- 请求 ID，用于审计与日志关联
-- 业务 SQL
COMMIT;
```

- `$2`、`$3` 必须是 PG 数组字面量（`{a,b}`），不是 JSON。角色 ID 只含 `[a-z0-9_A-Z]`，部门 ID 是 uuid，都不需要在数组字面量中加引号。
- 策略读取这些变量的表达式见第 8.10 节：未设置或为空时得到 NULL / 空数组，策略按拒绝处理，不会报错。
- 以 `zeokeel_platform_rw` 执行的事务不设置 `zeokeel.role_ids`、`zeokeel.dept_ids`（平台表没有 RLS），只设置 `zeokeel.user_id`、`zeokeel.request_id`。
- **系统上下文**（第 8.10 节）：`$1` = `system` 用户 ID `00000000-0000-7000-8000-000000000001`，`$2` = `'{rol_admin}'`，`$3` = `'{}'`。
- **实现（ADR-099、ADR-536）：** 角色切换写成 `set_config('role', …, true)`（与 `SET LOCAL ROLE` 等价），与会话变量、语句超时合并为一条 `SELECT`，再与 `BEGIN`（只读事务为 `BEGIN READ ONLY`）一起作为一条简单协议的多语句请求发送，事务开头只有一次往返。此时不能用绑定参数，值以 `E'…'` 字面量写入（反斜杠与单引号转义）：角色名、用户 ID、角色 ID、部门 ID 先按白名单格式校验，请求 ID 含 NUL 时拒绝。这条请求中 `BEGIN` 之后的语句失败时连接停在失败的事务块中：连接池归还时销毁该连接，单连接由 `store.InTx` 执行 `ROLLBACK`。

**迁移器：**

```sql
BEGIN;
SET LOCAL ROLE zeokeel_app_crm_owner;        -- DDL；回填与备份数据复制用 zeokeel_app_crm_migrator
SET LOCAL row_security = off;               -- 任何查询若会被 RLS 过滤则直接报错，而不是静默少行
SET LOCAL lock_timeout = '200ms';           -- 按第 6.8.1 节
-- DDL 或回填 SQL
COMMIT;
```

- 不能在事务块中执行的语句（`CREATE INDEX CONCURRENTLY`、`REINDEX CONCURRENTLY`、`REPACK (CONCURRENTLY)`）是唯一例外：在从连接池独占取出的连接上使用会话级 `SET ROLE`、`SET row_security = off` 及第 6.8.1 节的超时设置，语句结束后立即执行 `RESET ALL; RESET ROLE;` 再归还连接；重置失败时关闭该连接而不是归还。

### 4.2.4 初始化与应用创建时的授权语句

`zeokeel init`（以 `zeokeel_admin` 连接 `zeokeel` 库，在一个事务中执行；`<SCRAM>` 为客户端计算的校验串）：

```sql
REVOKE ALL ON SCHEMA public FROM PUBLIC;

CREATE ROLE zeokeel_migrator LOGIN CREATEROLE BYPASSRLS PASSWORD '<SCRAM>';
CREATE ROLE zeokeel_runtime  LOGIN PASSWORD '<SCRAM>';
GRANT zeokeel_migrator TO zeokeel_admin WITH INHERIT FALSE, SET TRUE;   -- upgrade 经由它 SET ROLE 到应用 owner（第 15.4 节）
GRANT pg_read_all_stats TO zeokeel_migrator;      -- 需要 zeokeel_admin 持有其 ADMIN OPTION（第 15.3.2 节第 1 步）
GRANT CREATE ON DATABASE zeokeel TO zeokeel_migrator;

CREATE ROLE zeokeel_platform_owner NOLOGIN;
CREATE ROLE zeokeel_platform_rw    NOLOGIN;
GRANT zeokeel_platform_owner TO zeokeel_admin, zeokeel_migrator WITH INHERIT FALSE, SET TRUE;
GRANT zeokeel_platform_rw    TO zeokeel_runtime               WITH INHERIT FALSE, SET TRUE;

CREATE SCHEMA platform AUTHORIZATION zeokeel_platform_owner;

SET LOCAL ROLE zeokeel_platform_owner;           -- 成员关系为 INHERIT FALSE，授权必须以属主身份执行
GRANT USAGE ON SCHEMA platform TO zeokeel_platform_rw;
ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC;
-- 按第 4.5 节顺序建表，每张表建表后立即按索引表的 "rw 权限" 列 GRANT，例如：
--   GRANT SELECT, INSERT, UPDATE, DELETE ON platform.users TO zeokeel_platform_rw;
--   GRANT SELECT, INSERT ON platform.audit TO zeokeel_platform_rw;
-- 写入种子数据（第 4.5.1、4.5.2 节）
```

之后 `zeokeel upgrade` 的平台库迁移同样以 `zeokeel_admin` 执行，建表语句在 `SET LOCAL ROLE zeokeel_platform_owner` 之后执行，使对象属主始终为 `zeokeel_platform_owner`。应用系统表（`app_<key>_sys`）的变更与 DSL 重新发布以 `SET LOCAL ROLE zeokeel_app_<key>_owner`（或 `_migrator`）执行：PG 按成员关系链判定 `SET ROLE` 权限，链 `zeokeel_admin` → `zeokeel_migrator` → 应用角色的每一环都是 `SET TRUE`，因此可以直接切换（第 15.4 节）。

**应用的创建、BI 开启与删除**的完整语句在第 6.19 节（创建、删除）与第 6.18 节（BI），由 `zeokeel_migrator` 执行。这些语句必须产生且只产生下表的授权（删除时逐项撤销）：

| 授予方（`SET LOCAL ROLE`） | 语句 |
|---|---|
| `zeokeel_migrator` 本身 | `GRANT zeokeel_app_<key>_owner, zeokeel_app_<key>_migrator TO zeokeel_migrator WITH INHERIT FALSE, SET TRUE` |
| `zeokeel_migrator` 本身 | `GRANT zeokeel_app_<key>_rw TO zeokeel_runtime WITH INHERIT FALSE, SET TRUE` |
| `zeokeel_migrator` 本身 | `CREATE SCHEMA app_<key>[_sys\|_trash\|_bi] AUTHORIZATION zeokeel_app_<key>_owner` |
| `zeokeel_app_<key>_owner` | `app_<key>`、`app_<key>_sys` 的 `USAGE` 给 rw；三个 schema 的 `USAGE` 给 migrator；`app_<key>_sys` 的 `CREATE` 给 migrator；`app_<key>_bi` 的 `USAGE` 给 bi |
| `zeokeel_app_<key>_owner` | 表权限：`app_<key>` 中表的 DML 给 rw、migrator；`app_<key>_sys`、`app_<key>_trash` 中表的 DML 给 migrator；`app_<key>_sys` 中表按第 4.6 节逐表授予 rw；BI 视图的 `SELECT` 给 bi |
| `zeokeel_app_<key>_owner`、`zeokeel_app_<key>_migrator` | 各自执行 `ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC` |
| `zeokeel_app_<key>_owner` | `round_half_even(numeric, int)` 的 `EXECUTE` 给 rw、migrator（第 6.19.1 节第 4 步）；汇总函数由其属主 migrator 授予 rw `EXECUTE`（第 7.7 节） |
| `zeokeel_platform_owner` | `GRANT USAGE ON SCHEMA platform TO zeokeel_app_<key>_rw, zeokeel_app_<key>_owner`（owner 创建引用闭包表的 RLS 策略时需要解析表名，不授予任何表权限） |
| `zeokeel_platform_owner` | `GRANT SELECT ON platform.user_closure, platform.department_closure, platform.user_department, platform.group_member TO zeokeel_app_<key>_rw`；`GRANT SELECT (id, is_company) ON platform.department TO zeokeel_app_<key>_rw`（ADR-095） |
| `zeokeel_platform_owner` | `GRANT INSERT, SELECT (unique_key, status) ON platform.job TO zeokeel_app_<key>_rw` |
| `zeokeel_platform_owner` | `GRANT SELECT, INSERT, UPDATE ON platform.quota_usage TO zeokeel_app_<key>_rw` |
| `zeokeel_migrator` 本身 | BI 登录角色：`CREATE ROLE zeokeel_bi_<key> LOGIN CONNECTION LIMIT 5 IN ROLE zeokeel_app_<key>_bi`（无密码，重置密码前无法登录）；P2 的 SQL 工具登录角色同理：`CREATE ROLE zeokeel_sql_<key> LOGIN IN ROLE zeokeel_app_<key>_bi`，随后 `ALTER ROLE zeokeel_sql_<key> PASSWORD '<SCRAM>'` 与 `ALTER ROLE zeokeel_sql_<key> SET default_transaction_read_only = on`（纵深防御；每次查询仍显式 `BEGIN READ ONLY`），由 `<app>.sql.query` 在登录失败时按需执行（第 10.4.5 节）；`<app>.bi.credentials.reset` 执行 `ALTER ROLE zeokeel_bi_<key> PASSWORD '<SCRAM>'`（需要 CREATEROLE 与 ADMIN OPTION，运行时不具备） |

删除应用时，撤销 `platform` 上的授权使用 `REVOKE ALL ON ALL TABLES IN SCHEMA platform FROM zeokeel_app_<key>_rw`（同时撤销列级授权）与 `REVOKE ALL ON SCHEMA platform FROM zeokeel_app_<key>_rw, zeokeel_app_<key>_owner`；schema 删除后以 owner、migrator 各自执行 `DROP OWNED BY` 清除默认权限记录，再删除角色。

## 4.3 连接池

| 池 | 登录角色 | 默认大小 | 运行在 | 说明 |
|---|---|---|---|---|
| runtime | `zeokeel_runtime` | `max(8, 4 × CPU 核数)`（配置 `database.pool.runtime_max`） | 全部实例 | 业务请求 |
| worker | `zeokeel_runtime` | 8（`database.pool.worker_max`） | `roles` 含 `worker` 的实例 | 后台任务，与业务请求隔离，避免互相抢占 |
| migrator | `zeokeel_migrator` | 4（`database.pool.migrator_max`）；不含 `worker` 的实例为 1 | 全部实例（`roles` 不含 `worker` 的实例上只供 `<app>.bi.credentials.reset` 与 SQL 工具登录角色的创建、重设密码使用） | 迁移、回填、应用创建删除、分区维护（`worker` 实例）；BI 凭据重置（同步返回密码） |
| listen | `zeokeel_runtime` | 1 条独立连接（非池） | 全部实例 | `LISTEN zeokeel_events, zeokeel_jobs, zeokeel_outbox`（通道与消息类型见下文，本节是唯一定义） |
| migrator-lock | `zeokeel_migrator` | 每个进行中的迁移、每个进行中的测试环境操作（创建、同步、重置、清空、删除）各 1 条独立连接（非池）。每实例同时持有的数量由进程内名额限制：迁移锁 2、测试环境锁 2（分开计，ADR-034），名额用尽时排队等待（可取消）而不失败；连接预算按 `roles` 含 `worker` 的实例 4 条、其他实例 0 条计 | 执行迁移的实例（`worker`） | 持有迁移 advisory lock（第 6.7 节）与测试环境锁（第 6.20 节、ADR-034）。这些锁在整个操作期间持有，而操作本身还要从迁移器连接池取连接：锁若占池连接，并发操作数达到池上限（默认 4，低于 `default` 队列并发 8）时互相等死 |
| sql | `zeokeel_sql_<key>` | 每个实例同时最多 2 条独立连接（非池，每次调用新建、结束即关闭）；超过时返回 `rate_limited`（可重试） | 全部实例 | 只读 SQL 工具（P2，第 10.4.5 节） |

**连接池设置（pgx `pgxpool`）：**

| 设置 | 值 | 说明 |
|---|---|---|
| `MaxConnLifetime` | 30 分钟 | 另设 `MaxConnLifetimeJitter` 5 分钟，避免全部连接同时重建 |
| `MaxConnIdleTime` | 5 分钟 | |
| `MinConns` | 0 | |
| `HealthCheckPeriod` | 1 分钟 | |
| `ConnectTimeout` | 5 秒 | |
| `application_name` | `zeokeel/<实例 ID>/<池名>` | `zeokeel doctor` 与连接预算检查据此统计 `pg_stat_activity` |
| `DefaultQueryExecMode` | runtime、worker 池：`QueryExecModeCacheDescribe` | 只缓存语句的结果描述，不在服务端缓存执行计划，避免 DDL 之后出现 `cached plan must not change result type`。缓存的只有参数类型（结果列每次重新描述），业务表 SQL 的参数一律带字段类型的显式转换（`$n::<类型>`，类型变化即换 SQL 文本）或以 jsonb 整体传入（写入用 `jsonb_populate_record`）；DSL 发布或快照变化后，runtime 与 worker 池仍调用 `pool.Reset()` 丢弃客户端缓存的描述（兜底，ADR-028）。migrator、migrator-lock：`QueryExecModeDescribeExec`（不缓存语句与描述：迁移预检在 DDL 前后执行文本相同、结果类型不同的查询，见 ADR-028）；listen 用默认值 |

- 语句超时不在连接池上设置，由各调用点在事务中 `SET LOCAL statement_timeout`（第 6.8.1、7.3 节）。
- **连接预算：** 所有实例全部连接池上限之和（runtime + worker + migrator + listen + migrator-lock + sql）加上全部 `zeokeel_bi_<key>` 的 `CONNECTION LIMIT`，必须 ≤ PG `max_connections` × 70%。`zeokeel doctor` 用 `platform.instance` 中各实例上报的池配置计算并检查。迁移预检另外要求 "当前连接数 + 迁移所需连接 < `max_connections` × 90%"（第 6.6.4 节）。
- **LISTEN 通道：**

| 通道 | payload | 发送方 |
|---|---|---|
| `zeokeel_events` | JSON `{"type": …, …}`，`type` 见下表 | 发布、迁移、能力 handler |
| `zeokeel_jobs` | 队列名 | 任务入队（第 11.1.2 节） |
| `zeokeel_outbox` | 应用 key | outbox 写入（第 11.2 节） |

`zeokeel_events` 的消息类型（完整清单；新增类型必须修改本表，其他章节只引用本表）：

| `type` | 载荷示例 | 接收方动作 | 发送时机 |
|---|---|---|---|
| `dsl_published` | `{"type":"dsl_published","app":"crm","snapshot":42}` | 重新读取该应用快照与 DSL | DSL 发布提交后（第 6.10 节） |
| `snapshot_changed` | `{"type":"snapshot_changed","app":"crm","snapshot":43}` | 重新加载该应用快照，`pool.Reset()` | 迁移切换、回滚（第 3 章、第 6.10 节） |
| `app_status` | `{"type":"app_status","app":"crm","status":"deleting"}` | 更新应用状态缓存；`deleting` 时卸载该应用并在 `platform.instance.loaded` 写入 `"crm": -1` | 应用停用、删除（第 6.19.2 节） |
| `roles_changed` | `{"type":"roles_changed","app":"crm"}`；不带 `app` 表示全部应用 | 清空该应用（不带 `app` 时全部应用）的有效角色缓存 | 应用角色成员变化（`<app>.role.bind` / `unbind`，带 `app`）；用户组成员、部门成员、用户的部门或直属上级、平台角色绑定变化（影响全部应用，不带 `app`）（第 8.3 节） |
| `settings_changed` | `{"type":"settings_changed","key":"security.password_policy"}` | 清空设置缓存 | 平台设置变化 |
| `auth_revoked` | `{"type":"auth_revoked","user":"<uuid>"}` 或 `{"type":"auth_revoked","client":"<client_id>"}` | 清空该用户（或客户端）的会话、用户状态、客户端状态与权限缓存 | 用户停用、会话吊销、撤销授权、吊销客户端（第 9.3.4 节）；吊销访问令牌时 `client` 为 `pat:<令牌 ID>`（个人与服务密钥相同，接收方删除该令牌的缓存，第 9.9 节） |
| `cache_invalidate` | `{"type":"cache_invalidate","cache":"capability_catalog","key":"…"}` | 清空指定的进程内缓存；`cache: "federation"` 时重新读取外部服务能力并重建平台能力集；`cache: "calendar"` 时工作日历缓存失效（ADR-090） | 其他缓存失效（第 15.11 节）；外部服务能力集变化（第 10.14.3 节） |
| `agent_task_event` | `{"type":"agent_task_event","key":"<任务 uuid>"}` | 唤醒本实例订阅该任务事件流（`platform.agent.task.events` 跟随模式）的 SSE 连接，按 `since` 重新读取 `agent_task_event`；只是唤醒信号，不携带事件内容 | 每写入一条 Agent 任务事件（与事件同事务，提交后送达；第 20.6.4 节，ADR-201） |

- NOTIFY 的 payload 不得超过 1000 字节；超过时只发送 `type` 与 `app`（或 `user`），接收方重新读取数据库。
- listen 连接断开后必须重连并重新 `LISTEN`；重连期间可能丢失通知，因此重连成功后视为全部缓存失效（重新读取各应用快照号、清空角色缓存与设置缓存）。

## 4.4 加密

- 部署配置中必须提供主密钥（KEK），32 字节，Base64 编码，来源可以是配置文件、环境变量或文件路径（第 15 章）。
- 需要加密的数据（IdP 客户端密钥、TOTP 种子、第三方凭据、Webhook 与连接器密钥、OAuth 签名私钥、AI 助手 API Key）使用信封加密：
  - 数据密钥（DEK）用 KEK 以 AES-256-GCM 加密后存入 `platform.data_key`；
  - 数据用 DEK 以 AES-256-GCM 加密，nonce 为 12 字节随机数；
  - `zeokeel init` 生成下表的前两个 DEK，不按数据种类再细分 DEK（ADR-014）；唯一的例外是 P2 的应用 DEK（每个应用至多一个，只用于加密业务字段）。
  - 实例启动时加载 `data_key` 中的全部 DEK；收到 `dsl_published` 通知、或解密时遇到未加载的 `dek_id` 时重新读取 `data_key` 补充加载（应用 DEK 在运行期间生成）。

| `dek_id` | `purpose` | 用途 |
|---|---|---|
| `dek_platform_hmac` | `platform_hmac` | 平台签名密钥（见下文）：只用于 HMAC，不用于加密 |
| `dek_platform_secrets` | `platform_secrets` | 加密平台库与应用系统表中的全部密钥类数据：OAuth 令牌签名私钥（`platform.signing_key.private_key`，PKCS#8 DER，第 9.3.5 节；`init` 生成首个密钥与此后的轮换都用它）、TOTP 种子、IdP 客户端密钥、密钥类平台设置（如 `assistant.api_key`，第 15.1.2 节）、应用密钥（`app_<key>_sys.secret`，第 4.6.2 节） |
| `dek_app_<key>` | `app_fields` | 应用 DEK（P2）：只加密该应用中声明 `x-zeokeel-encrypted: true` 的业务字段（第 5.5.10 节）。不由 `init` 生成：首次发布含加密字段的 DSL 时由迁移引擎生成（`INSERT … ON CONFLICT (id) DO NOTHING`），删除应用时删除（第 6.19.2 节），使该应用残留的密文（备份中）无法解密 |

- 密文是一个文本串：`v1:<dek_id>:<nonce>:<ciphertext>`。
  - `dek_id` 是 `platform.data_key.id`，字符集 `[a-z0-9_]`；
  - `nonce`、`ciphertext` 各自用**标准 Base64**（RFC 4648 第 4 节，带 `=` 填充，无换行）编码；`ciphertext` 包含末尾 16 字节 GCM 认证标签；
  - 以 `:` 分隔恰好四段，第一段不是 `v1` 时拒绝解密。
- 应用 DEK（`dek_app_<key>`）与其他 DEK 一样**不轮换**：轮换 DEK 需要重写全部密文与盲索引，本期不做；KEK 轮换照常进行，只重新包裹 DEK。
- 更换 KEK（P1）只通过 CLI `zeokeel rotate-kek --new-kek-file <路径>`（第 15.2 节），没有对应的运行时能力：它只重新加密 DEK，不需要重新加密数据。
  - 轮换期间配置 `security.kek_files: [{version, file}]` 同时列出新旧 KEK；`security.kek_file` 是只有一个版本时的简写（版本号 1）。
  - 解密 DEK 时按 `platform.data_key.kek_version` 选择对应版本的 KEK；新建 DEK 使用列表中版本号最大的 KEK。
  - 顺序：全部实例滚动更新为包含新旧两个版本的配置 → 执行 `zeokeel rotate-kek`（逐行以新 KEK 重新加密并更新 `kek_version`）→ 确认 `data_key` 中不再有旧版本 → 再滚动更新删除旧版本。
- **平台签名密钥**：`zeokeel init` 生成 32 字节随机密钥，作为用途 `platform_hmac` 的 DEK（`dek_platform_hmac`）存入 `platform.data_key`。用于不存库的签名令牌：签名 = HMAC-SHA256(密钥, `<用途标签>` ‖ `:` ‖ 消息)，一种用途的签名不能用于另一种；校验以常数时间比较，用途标签为空时一律失败。用途标签是封闭集合，新增用途必须修改下表：

| 用途标签 | 令牌 | 内容与有效期 |
|---|---|---|
| `cursor` | 查询游标（第 7.2.2 节） | 排序定义摘要、最后一行的排序键值与 `id`；不过期 |
| `file` | 上传下载令牌（第 13.1.3 节） | `{fileId, userId, kind, exp}`；上传 1 小时、下载 60 秒 |
| `request_state` | MRTR `requestState`（第 10.6.3 节） | `{confirmationId, exp}` |
| `auth_mfa` | 登录第二步的临时 Cookie（密码校验通过、返回 `mfa_required` 后由 `POST /auth/mfa` 读取，第 9.2.1 节） | 用户 ID、用户名与 `exp`；5 分钟 |
| `oidc_state` | 上游 OIDC 登录的临时 Cookie（第 9.2.2 节） | IdP ID、`state`、`nonce`、PKCE `code_verifier`、登录后跳转地址与 `exp`；5 分钟 |
| `totp_enroll` | TOTP 注册令牌（`POST /auth/totp/setup` 返回，`POST /auth/totp/enable` 提交，第 9.2.1 节） | 用户 ID、待确认的 Base32 种子与 `exp`；10 分钟。只签名不加密：种子本来就要显示给本人 |
| `webauthn_state` | WebAuthn 仪式的临时 Cookie `__Host-zeokeel_wa`（`/auth/webauthn/{ceremony}/begin` 写入、`finish` 读取，第 9.2.3 节） | 仪式类型（`register` / `login` / `mfa` / `reauth`）、用户 ID（免密登录为空）、go-webauthn 的 SessionData（含 challenge）与 `exp`；5 分钟 |
| `sensitive_bidx` | 加密字段的盲索引（P2，第 5.5.10 节）；存库，不是令牌 | 消息 = 字段稳定 ID ‖ `:` ‖ 字段值（UTF-8）；不过期 |
| `sql_login` | SQL 工具登录角色 `zeokeel_sql_<key>` 的密码（P2，第 4.2.1 节）；不存库 | 消息 = 应用 key；密码 = 签名的 Base64url（无填充）；不过期（第 10.4.5 节） |

- 密码使用 argon2id 哈希，参数为 `m=64MiB, t=3, p=2`。每个进程同时进行的哈希计算不超过 `max(1, GOMAXPROCS / 2)` 个，其余排队（每次计算占用 64 MiB，登录风暴时无上限的并发会耗尽内存，ADR-099）。

## 4.5 平台库表结构（schema `platform`）

表名避开 PG 保留字（因此用户表为 `users`、用户组表为 `groups`）。所有表都有主键；时间列一律 `timestamptz`；除特别说明外，ID 都是 `uuid`（UUIDv7，由应用生成）。平台库迁移按本节各小节的先后顺序建表。

**平台库表索引（完整清单）：** 平台库中只有下表列出的表；新增表必须修改本表。"rw 权限" 列是 `zeokeel_platform_rw` 的权限（DML = `SELECT, INSERT, UPDATE, DELETE`）。

| 表 | 用途 | DDL | 主要使用者 | rw 权限 |
|---|---|---|---|---|
| `schema_migration` | 平台库结构版本 | 4.5.1 | 第 3.5、15.4 节 | SELECT |
| `instance` | 实例心跳与已加载快照号 | 4.5.1 | 第 3 章、第 15 章 | DML |
| `setting` | 平台设置（含 `deployment_id`）；另以键 `ui.preferences.<用户 ID>` 保存个人界面偏好（见 4.5.1） | 4.5.1 | 第 15.1.2 节、第 10.13 节 | DML |
| `data_key` | 数据密钥 | 4.5.1 | 第 4.4 节 | DML |
| `ui_appearance` | 自定义背景图与全站默认外观（`site` 一行、`user:<用户 ID>` 每人一行；平台迁移 0061，ADR-437、438） | 4.5.1 | 第 10.13 节 | DML |
| `users` | 用户（含 `system` 用户） | 4.5.2 | 第 9 章 | DML |
| `department`、`department_closure` | 部门树及闭包表 | 4.5.2 | 第 8.5 节 | DML |
| `user_department` | 用户所属部门 | 4.5.2 | 第 8.5 节 | DML |
| `user_closure` | 汇报关系闭包表 | 4.5.2 | 第 8.5 节 | DML |
| `groups`、`group_member` | 用户组 | 4.5.2 | 第 8 章 | DML |
| `role_binding` | 平台业务角色绑定 | 4.5.2 | 第 8.3、8.11 节 | DML |
| `position`、`user_position` | 岗位（编码、职级）与用户岗位（平台迁移 0008，ADR-070） | 4.5.2 | 第 9 章 | DML |
| `approval_delegate` | 审批委托（平台迁移 0008，ADR-075） | 4.5.2 | 第 11.5 节 | DML |
| `handover` | 离职交接（平台迁移 0008，ADR-076） | 4.5.2 | 第 9 章 | DML |
| `app` | 应用注册 | 4.5.3 | 第 6.19 节 | DML |
| `idp` | 身份提供方 | 4.5.4 | 第 9.1、9.4 节 | DML |
| `user_identity` | 外部身份映射 | 4.5.4 | 第 9.2.2 节 | DML |
| `oauth_client`、`oauth_consent`、`oauth_grant` | OAuth 客户端、授权、授权码与刷新令牌 | 4.5.4 | 第 9.3 节 | DML |
| `api_token` | 个人访问令牌与服务账号密钥（只存哈希，ADR-080） | 4.5.4 | 第 9.9 节 | SELECT / INSERT / UPDATE（只吊销不删除） |
| `oauth_auth_request` | 进行中的授权请求（同意页） | 4.5.4 | 第 9.3 节 | DML |
| `signing_key` | 令牌签名密钥 | 4.5.4 | 第 9.3.5 节 | DML |
| `web_session` | 浏览器会话 | 4.5.4 | 第 9.2 节 | DML |
| `browser_pairing`、`browser_presence`、`browser_confirmation`、`browser_relay` | 浏览器插件连接码、在线状态、待确认、跨实例动作中继（平台迁移 0031，ADR-294） | 4.5.4 | 第 20.6.5 节 | DML |
| `webauthn_credential` | WebAuthn 凭据（P1） | 4.5.4 | 第 9.2.3 节 | DML |
| `login_failure` | 登录失败计数与锁定 | 4.5.4 | 第 9.2.1 节 | DML |
| `pending_confirmation` | 人工确认 | 4.5.5 | 第 10.6 节 | DML |
| `notification` | 站内通知 | 4.5.5 | 第 11 章 | DML |
| `audit` | 平台能力审计（按月分区） | 4.5.5 | 第 10.8 节 | SELECT, INSERT |
| `call_log` | 全部调用记录（按天分区） | 4.5.5 | 第 10.8 节 | SELECT, INSERT |
| `idempotency` | 平台能力幂等 | 4.5.6 | 第 10.7 节 | DML |
| `quota_usage` | 额度用量 | 4.5.6 | 第 8.12 节 | DML |
| `job` | 任务队列（所有应用共用） | 4.5.7 | 第 11.1 节 | DML |
| `assistant_conversation`、`assistant_message`（P1） | AI 助手的会话与消息（平台迁移 0002） | 4.5.8 | 第 14.5 节 | DML |
| `fed_server`、`fed_tool`、`fed_credential`、`fed_oauth_state`（P2） | 外部服务、工具定义与批准、每用户外部凭据、进行中的外部授权 | 第 10.14.8 节 | 第 10.14 节 | DML |
| `schedule_state` | 定时任务的上次触发时间（`key text PRIMARY KEY`、`last_fire_at timestamptz NOT NULL`） | 第 11.6 节 | 第 11.6 节 | DML |
| `calendar`、`calendar_day` | 工作日历与特殊日期（放假、调休上班；平台迁移 0011，ADR-090） | 4.5.9 | 第 5.15.2 节、第 11.12 节 | DML |
| `user_runtime`、`user_runtime_event` | 用户隔离运行时（**会话级**）与生命周期事件（`0015_agent_platform`） | 4.5.10 | 第 20.2 节 | DML |
| `sandbox_exec_result`、`sandbox_egress` | 沙箱执行结果、出网流量聚合记录（按月分区，保留 180 天；`0015_agent_platform`） | 4.5.10 | 第 20.2.6、20.3.12 节 | DML |
| `model_price`、`billing_account` | 模型价目（区间历史）、计费账户（组织/部门/用户 × 账期）（`0014_billing`） | 4.5.10 | 第 20.5 节 | `model_price`：SELECT / INSERT / UPDATE；`billing_account`：DML |
| `usage_record`、`billing_ledger` | 用量流水（按月分区，迁移 0078，ADR-528；保留 25 个月）、资金流水（只增）（`0014_billing`） | 4.5.10 | 第 20.5 节 | SELECT / INSERT / UPDATE（`usage_record`）；SELECT / INSERT（`billing_ledger`） |
| `billing_daily` | 用户日限额用量（`0014_billing`） | 4.5.10 | 第 20.5.4 节 | DML |
| `agent_task`、`agent_turn_record`、`agent_task_event`、`agent_checkpoint`、`agent_blackboard` | 任务卡、回合记录、任务事件、检查点（按月分区）、黑板（`0015_agent_platform`） | 4.5.10 | 第 20.3 节 | DML |
| `mcp_grant`、`agent_grant_token` | MCP 按人/按应用授权、Agent 下达指令的授权令牌（`0015_agent_platform`；`agent_task.grant_jti` 与令牌签发校验见 `0067_agent_grant_activity`，ADR-476） | 4.5.10 | 第 20.4.1、20.4.5 节 | DML |
| `agent_activity` | 个人助理行为审计（只记元数据，按月分区，保留 `agent.activity_retention_days` 默认 180 天；`0067_agent_grant_activity`，ADR-476） | 4.5.10 | 第 21.17.2 节 | DML |
| `skill`、`skill_grant` | Skill 定义与分发范围（`0015_agent_platform`） | 4.5.10 | 第 20.4.4 节 | DML |

此外每个 `zeokeel_app_<key>_rw` 持有 `platform.user_closure`、`department_closure`、`user_department`、`group_member` 的 `SELECT`，`platform.department` 列 `id`、`is_company` 的 `SELECT`，`platform.job` 的 `INSERT` 与列 `unique_key`、`status` 的 `SELECT`，以及 `platform.quota_usage` 的 `SELECT, INSERT, UPDATE`（第 4.2.2 节）。

### 4.5.1 系统

```sql
CREATE TABLE platform.schema_migration (
  version      int PRIMARY KEY,           -- 平台库结构版本，单调递增
  name         text NOT NULL,
  applied_at   timestamptz NOT NULL DEFAULT now(),
  checksum     text NOT NULL
);

CREATE TABLE platform.instance (
  id           uuid PRIMARY KEY,
  hostname     text NOT NULL,
  version      text NOT NULL,             -- zeokeel 版本
  roles        text[] NOT NULL,           -- 配置 server.roles，例如 {api,worker}
  pools        jsonb NOT NULL DEFAULT '{}', -- 各连接池上限，例如 {"runtime":32,"worker":8,"migrator":4}，用于连接预算检查
  started_at   timestamptz NOT NULL,
  last_seen    timestamptz NOT NULL,      -- 每 10 秒更新
  loaded       jsonb NOT NULL DEFAULT '{}' -- {"crm": 42, "oa": 7}：已加载的各应用快照号（不是 DSL 版本号）
);

CREATE TABLE platform.setting (
  key          text PRIMARY KEY,          -- 例如 "site.name"、"security.password_policy"、"deployment_id"
  value        jsonb NOT NULL,
  updated_by   uuid,
  updated_at   timestamptz NOT NULL
);

CREATE TABLE platform.data_key (
  id           text PRIMARY KEY,          -- 例如 "dek_idp_2026"，字符集 [a-z0-9_]
  purpose      text NOT NULL,
  ciphertext   bytea NOT NULL,            -- KEK 加密的 DEK：12 字节 nonce ‖ 密文 ‖ 16 字节认证标签
  kek_version  int NOT NULL,
  created_at   timestamptz NOT NULL
);
```

**个人界面偏好：** `platform.ui.preferences.get` / `set`（第 10.13 节）把每个用户的偏好保存为 `setting` 中键为 `ui.preferences.<用户 ID>` 的一行（值为 `{偏好键: 值}` 的 JSON 对象，合计 ≤ 64 KB，`updated_by` 为该用户）。前缀 `ui.preferences.` 为保留前缀：`platform.settings.get` 不返回这些行，`platform.settings.update` 拒绝写入（`validation_failed`）；写入偏好不发送 `settings_changed`。

**背景图与全站默认外观（ADR-437、438）：** 表 `ui_appearance`（平台迁移 0061）：

```sql
CREATE TABLE platform.ui_appearance (
  scope         text PRIMARY KEY CHECK (scope = 'site' OR scope ~ '^user:[0-9a-f-]{36}$'),
  appearance    jsonb,          -- 仅 site：全站默认外观 {background, blur, dim}；NULL = 没有全站默认
  image         bytea,          -- 服务端重编码的 JPEG（长边 ≤ 1920）
  image_type    text,           -- image/jpeg
  image_version text,           -- 图片字节 sha256 的前 16 个十六进制字符
  image_width   int,
  image_height  int,
  image_stats   jsonb,          -- 相对亮度 {min, max, mean}
  updated_by    uuid,
  updated_at    timestamptz NOT NULL
);
```

个人的外观选择（背景、模糊、暗化）仍是界面偏好；本表只保存图片与全站默认。删除个人图片删除该行；删除全站图片只清空图片列，若全站默认选的是 `custom` 则改为 `plain`。

`zeokeel init` 写入部署 ID（第 00 章术语）：

```sql
INSERT INTO platform.setting (key, value, updated_at)
VALUES ('deployment_id', to_jsonb('<init 生成的 26 位 ULID>'::text), now());
```

### 4.5.2 用户与组织

```sql
CREATE TABLE platform.users (
  id             uuid PRIMARY KEY,
  username       text NOT NULL,           -- 登录名，小写
  display_name   text NOT NULL,
  email          text,
  phone          text,
  status         text NOT NULL,           -- active | disabled | pending
  password_hash  text,                    -- 仅本地账号
  totp_secret    text,                    -- 加密（第 4.4 节格式）
  totp_last_step bigint,                  -- 最近一次使用的 TOTP 时间步（Unix 秒 / 30；防重放，第 9.2 节，0074）
  locale         text NOT NULL DEFAULT 'zh-CN',
  timezone       text NOT NULL DEFAULT 'Asia/Shanghai',
  manager_id     uuid REFERENCES platform.users(id),   -- 直属上级
  is_service     boolean NOT NULL DEFAULT false,      -- 服务账号与 system 用户
  created_at     timestamptz NOT NULL,
  updated_at     timestamptz NOT NULL,
  last_login_at  timestamptz,
  level          int NOT NULL DEFAULT 0,  -- 职级：主岗位 level 的冗余（ADR-070，迁移 0008），由 user.set_positions / position.update 同事务维护
  left_at        timestamptz              -- 停用（离职）时间（ADR-076，迁移 0008）；重新启用时清空
);
CREATE UNIQUE INDEX ux_user_username ON platform.users (username);
CREATE UNIQUE INDEX ux_user_email ON platform.users (lower(email)) WHERE email IS NOT NULL;

CREATE TABLE platform.department (
  id          uuid PRIMARY KEY,
  parent_id   uuid REFERENCES platform.department(id),
  name        text NOT NULL,
  code        text,                        -- 外部系统编码
  leader_id   uuid REFERENCES platform.users(id),
  sort        int NOT NULL DEFAULT 0,
  status      text NOT NULL,               -- active | archived
  supervisor_id uuid REFERENCES platform.users(id),  -- 分管领导（ADR-070，迁移 0008）
  is_company  boolean NOT NULL DEFAULT false,         -- 是否为公司（ADR-095，迁移 0013）
  company_info jsonb                                  -- 公司信息 {legalName, shortName, taxId, address}（0013）
);

CREATE TABLE platform.department_closure (  -- 部门树闭包表
  ancestor_id   uuid NOT NULL,
  descendant_id uuid NOT NULL,
  depth         int NOT NULL,              -- 自身为 0
  PRIMARY KEY (ancestor_id, descendant_id)
);
CREATE INDEX ix_dept_closure_desc ON platform.department_closure (descendant_id);

CREATE TABLE platform.user_department (
  user_id     uuid NOT NULL REFERENCES platform.users(id),
  dept_id     uuid NOT NULL REFERENCES platform.department(id),
  is_primary  boolean NOT NULL,
  title       text,
  PRIMARY KEY (user_id, dept_id)
);
CREATE UNIQUE INDEX ux_user_primary_dept ON platform.user_department (user_id) WHERE is_primary;
CREATE INDEX ix_user_department_dept ON platform.user_department (dept_id);

CREATE TABLE platform.user_closure (       -- 汇报关系闭包表，由 manager_id 维护
  ancestor_id   uuid NOT NULL,             -- 上级
  descendant_id uuid NOT NULL,             -- 下级（直接和间接）
  depth         int NOT NULL,
  PRIMARY KEY (ancestor_id, descendant_id)
);
CREATE INDEX ix_user_closure_desc ON platform.user_closure (descendant_id);

CREATE TABLE platform.groups (
  id          uuid PRIMARY KEY,
  name        text NOT NULL,
  description text,
  owner_dept_id uuid                       -- 归属部门（ADR-096，迁移 0013）；分级管理员只管理归属在其范围内的组
);
CREATE TABLE platform.group_member (
  group_id uuid NOT NULL REFERENCES platform.groups(id),
  user_id  uuid NOT NULL REFERENCES platform.users(id),
  PRIMARY KEY (group_id, user_id)
);
CREATE INDEX ix_group_member_user ON platform.group_member (user_id);

CREATE TABLE platform.role_binding (       -- 平台业务角色（不是 PG 角色）
  role         text NOT NULL,              -- platform_admin | auditor | app_creator（v2，应用构建者，第 8.3 节）| org_admin（分级管理员，ADR-096）
  subject_type text NOT NULL,              -- user | group
  subject_id   uuid NOT NULL,
  scope_dept_id uuid REFERENCES platform.department(id),   -- 管理范围（0013）：org_admin 必须有，其他角色必须为空
  CONSTRAINT ck_role_binding_scope CHECK ((role = 'org_admin') = (scope_dept_id IS NOT NULL))
);
CREATE UNIQUE INDEX ux_platform_role_binding ON platform.role_binding   -- 0013 起取代原主键 (role, subject_type, subject_id)
  (role, subject_type, subject_id, coalesce(scope_dept_id, '00000000-0000-0000-0000-000000000000'::uuid));

-- 平台迁移 0008（M3，ADR-070、075、076）
CREATE TABLE platform.position (           -- 岗位
  id uuid PRIMARY KEY, code text NOT NULL UNIQUE, name text NOT NULL,
  level int NOT NULL DEFAULT 0,             -- 职级，数值越大越高
  status text NOT NULL DEFAULT 'active',    -- active | archived
  created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL
);
CREATE TABLE platform.user_position (      -- 用户岗位（可多岗；department_id 为任职部门，可空）
  user_id uuid NOT NULL REFERENCES platform.users(id),
  position_id uuid NOT NULL REFERENCES platform.position(id),
  department_id uuid REFERENCES platform.department(id),
  is_primary boolean NOT NULL DEFAULT false
);
CREATE UNIQUE INDEX ux_user_position ON platform.user_position
  (user_id, position_id, coalesce(department_id, '00000000-0000-0000-0000-000000000000'::uuid));
CREATE UNIQUE INDEX ux_user_position_primary ON platform.user_position (user_id) WHERE is_primary;
CREATE TABLE platform.approval_delegate (  -- 审批委托（ADR-075）；apps 为 NULL 表示全部应用
  id uuid PRIMARY KEY, user_id uuid NOT NULL REFERENCES platform.users(id), delegate_id uuid NOT NULL REFERENCES platform.users(id),
  starts_at timestamptz NOT NULL, ends_at timestamptz NOT NULL, apps text[], reason text,
  created_by uuid NOT NULL, created_at timestamptz NOT NULL,
  CHECK (ends_at > starts_at), CHECK (user_id <> delegate_id)
);
CREATE TABLE platform.handover (           -- 离职交接（ADR-076）
  id uuid PRIMARY KEY, from_user uuid NOT NULL REFERENCES platform.users(id), to_user uuid NOT NULL REFERENCES platform.users(id),
  scope jsonb NOT NULL, status text NOT NULL, job_id uuid, report jsonb,
  created_by uuid NOT NULL, created_at timestamptz NOT NULL, finished_at timestamptz
);
```

- 四张新表只授予 `zeokeel_platform_rw`；应用 rw 角色不读它们（审批人解析经平台 SQL，第 11.5 节）。职级 `level` 不进入会话变量，因此 CEL `user.level` 不可翻译为 SQL（第 8.6 节）。
- 修改 `manager_id` 或部门父子关系时，在同一事务内重算对应的闭包表。必须检测并拒绝环。
- 闭包表用于 "我的下属"、"本部门及下级部门" 这类数据范围（第 8 章）。
- 外部身份映射表 `user_identity` 依赖 `idp`，定义在第 4.5.4 节。

**`system` 用户：** `zeokeel init` 写入以下种子行。它不能登录（没有密码与外部身份；`/auth/login`、`/auth/reauth` 拒绝所有 `is_service = true` 的用户；令牌端点只为 `kind = service` 客户端绑定的服务用户签发 `client_credentials` 令牌，第 9.5 节），在每个应用中隐式拥有 `rol_admin`（不写入 `role_binding`），不受调用频率限制，只在系统上下文中使用（第 4.2.3 节、第 8.10 节）。用户名 `system` 为保留名（第 00 章），用户管理能力禁止修改或停用该行。

```sql
INSERT INTO platform.users (id, username, display_name, status, is_service, created_at, updated_at)
VALUES ('00000000-0000-7000-8000-000000000001', 'system', '系统', 'active', true, now(), now());
```

### 4.5.3 应用注册

```sql
CREATE TABLE platform.app (
  id            uuid PRIMARY KEY,
  key           text NOT NULL UNIQUE,      -- 应用 key，不得为保留名（第 00 章）
  name          text NOT NULL,
  status        text NOT NULL,             -- provisioning | active | disabled | deleting | deleted
  storage_mode  text NOT NULL DEFAULT 'schema',   -- 应用存储定位器的依据（第 4.1 节）；MVP 只有 schema
  created_by    uuid NOT NULL,
  created_at    timestamptz NOT NULL,
  deleted_at    timestamptz,
  -- v2（平台库迁移 0007_app_building）
  description      text,                 -- 新建时用户描述的需求（≤ 2000 字符），工作台卡片与 AI 构建的初始上下文
  origin           text NOT NULL DEFAULT 'blank',   -- blank | template:<模板名> | ai | import
  launched_at      timestamptz,          -- 首次发布到正式版的时间；NULL = "构建中"（第 6.20.7 节）。stage = published 创建时等于创建完成时间
  test_env_status  text NOT NULL DEFAULT 'none',    -- none | provisioning | ready | syncing | blocked | failed | deleting（第 6.20.2 节）
  company_id       uuid                  -- 归属公司（ADR-095，迁移 0013）：新建时取创建者的主公司；platform.app.set_company 修改
);
```

- 平台库迁移 `0016_pending_confirmation_agent_result` 为 `platform.pending_confirmation` 增加 `agent_result jsonb`（Agent 确认回灌完整结果/错误，供失败补偿；非 Agent 为 NULL）。
- 平台库迁移 `0018_billing_metering`（ADR-196 / ADR-197）：`platform.usage_record` 增加 `estimated boolean NOT NULL DEFAULT false`（提供方未返回 usage、按字节估算时为 true）；`platform.quota_usage` 增加 `reserved bigint NOT NULL DEFAULT 0`（每日 token 配额的在途预占，与已结算的 `used` 分开记）。计费预扣行的 `price_snapshot` 另含 `enforced`、`accounts`、`day`、`priceMissing`（jsonb 键，无需迁移）。
- 平台库迁移 `0017_agent_session_executing`（ADR-201）：删除 `ux_task_session_active`，新建 `ux_task_session_executing (session_id) WHERE state='running' AND lease_until IS NOT NULL`——同一会话同一时刻至多一个任务在执行回合，排队/等待/阻塞任务不再阻塞同会话的新任务。
- 平台库迁移 `0018_billing_metering`（ADR-196/197）：计费"只计量不拦截"所需的列（`usage_record.estimated` 等，见 4.5.10 与第 20.5 节）。
- 平台库迁移 `0019_browser_device`：浏览器插件设备配对（第 20.6.5 节，浏览器批次）。
- 平台库迁移 `0020_agent_source_taint`（ADR-200）：`agent_task.source` 取值增加 `sandbox_output`（沙箱命令输出/出网内容）与 `external_tool`（外部 MCP 工具结果），任务读到外部内容后据此标记并降为 `autonomous`。
- 平台库迁移 `0021_conversation_command_rule`（ADR-242）：`platform.assistant_conversation` 增加 `command_rule jsonb`（NULL = 无规则；`{"allowCommands":true,"grantedAt":…,"grantedBy":…}`），员工在命令审批卡选择"本次对话内都允许"时写入，`platform.assistant.command_rule.revoke` 清空。
- 平台库迁移 `0023_agent_persona_memory`（ADR-256～259）：新建 `platform.agent_profile`（每位员工一行：助理名字、头像、员工守则、是否写过守则、记忆开关）与 `platform.agent_memory`（员工记忆：事实 / 偏好 / 每日工作日志、来源 user / conversation / external、`tsvector` 关键词索引；同一员工同一天只有一条工作日志），见第 21.5、21.14 节。
- 平台库迁移 `0024_agent_auto_rule`（ADR-264）：新建 `platform.agent_auto_rule`（员工的 "总是允许" 规则：范围 `object` / `capability`、应用、对象、能力、业务标签、覆盖操作快照、有效期、撤销时间、命中次数；同一员工同一范围只有一条未撤销规则）与 `platform.agent_auto_rule_hit`（命中记录，规则删除时级联删除），见第 21.5、21.8.5 节。
- 平台库迁移 `0033_agent_file_cleanup`（ADR-302）：新建 `platform.agent_file_cleanup`（工作区待删除文件：`id`、`user_id`、`path`、`attempts`、`last_error`、`created_at`、`next_at`；同一员工同一路径唯一），删除在事务提交后执行，失败由运行时维护任务重试，见第 21.11.5 节。
- 平台库迁移 `0045_agent_file_version`（ADR-349）：新建 `platform.agent_file_version`（工作区报告类文件的历史版本索引；内容复制在员工工作区隐藏目录 `.zeokeel-versions/<id>`，每个文件最多 20 个版本），见第 21.11.8 节。
- 平台库迁移 `0048_agent_file_origin`（ADR-362）：新建 `platform.agent_file_origin`（助理工作区文件的来源与角色：`user_id`、`path`、`role: deliverable | edited | process`、`task_id`、`conversation_id`、`presented`、`legacy`、`mod_nano`、`bytes`、`updated_at`，主键 `(user_id, path)`）与 `platform.agent_workspace_state`（每位员工的工作区整理迁移时间），见第 21.11.9 节。
- `TestUpgradeFromM4ToM5` 校验从 M4（0010）升级时 0011 起的全部迁移依次执行且幂等。

- 平台库迁移 `0007_app_building`（v2）同时为 `platform.job`、`platform.pending_confirmation`、`platform.call_log`、`platform.notification` 增加 `env text NOT NULL DEFAULT 'prod'` 列（DDL 见各表），并把已有应用的 `launched_at` 回填为 `created_at`（已有应用视为已上线）。
- `launched_at IS NULL` 的应用称为 "构建中" 应用：终端用户访问其正式版站点时看到 "应用尚未发布"（第 12.12 节）；可由创建者以 `platform.app.discard` 丢弃（第 6.20.8 节）。

### 4.5.4 身份提供方与 OAuth

```sql
CREATE TABLE platform.idp (
  id          uuid PRIMARY KEY,
  kind        text NOT NULL,               -- oidc | ldap
  name        text NOT NULL,
  config      jsonb NOT NULL,              -- 非敏感配置
  secret      text,                        -- 加密（第 4.4 节格式）
  enabled     boolean NOT NULL,
  sync        jsonb                        -- 组织同步配置
);

CREATE TABLE platform.user_identity (     -- 外部身份
  idp_id      uuid NOT NULL REFERENCES platform.idp(id),
  subject     text NOT NULL,
  user_id     uuid NOT NULL REFERENCES platform.users(id),
  im_user_id  text,                        -- 迁移 0010：企业微信 / 钉钉 userid、飞书 user_id（工作通知收件人，第 9.1.2 节，ADR-084）；其他类型为 NULL
  PRIMARY KEY (idp_id, subject)
);
CREATE INDEX ix_user_identity_user ON platform.user_identity (user_id);
CREATE INDEX ix_user_identity_im ON platform.user_identity (idp_id, im_user_id) WHERE im_user_id IS NOT NULL;

CREATE TABLE platform.oauth_client (
  id            text PRIMARY KEY,          -- client_id；CIMD 客户端为其元数据 URL
  kind          text NOT NULL,             -- first_party | registered | cimd | service
  name          text NOT NULL,
  redirect_uris text[] NOT NULL DEFAULT '{}',
  secret_hash   text,                      -- 机密客户端
  service_user_id uuid REFERENCES platform.users(id),  -- kind=service 时
  metadata      jsonb NOT NULL DEFAULT '{}',
  status        text NOT NULL,             -- active | revoked
  created_by    uuid,
  created_at    timestamptz NOT NULL
);

CREATE TABLE platform.oauth_consent (      -- 用户对客户端的授权
  user_id     uuid NOT NULL,
  client_id   text NOT NULL,
  resource    text NOT NULL,               -- 端点 URL（归一化后，第 9.3.4 节）
  scopes      text[] NOT NULL,
  granted_at  timestamptz NOT NULL,
  revoked_at  timestamptz,
  PRIMARY KEY (user_id, client_id, resource)
);

CREATE TABLE platform.oauth_grant (        -- 授权码与刷新令牌
  id          text PRIMARY KEY,            -- 令牌的 SHA-256
  kind        text NOT NULL,               -- code | refresh
  user_id     uuid NOT NULL,
  client_id   text NOT NULL,
  resource    text NOT NULL,
  scopes      text[] NOT NULL,
  pkce_challenge text,                     -- code
  redirect_uri text,                       -- code：兑换时必须与请求中的 redirect_uri 完全一致（OAuth 2.1）
  nonce       text,                        -- code：写入 ID Token
  auth_time   timestamptz,                 -- 用户最近一次认证时间；刷新时沿用，写入 access token 的 auth_time
  family_id   uuid NOT NULL,               -- 刷新令牌轮换族，检测重用
  expires_at  timestamptz NOT NULL,
  used_at     timestamptz,
  revoked_at  timestamptz
);
CREATE INDEX ix_oauth_grant_family ON platform.oauth_grant (family_id);
CREATE INDEX ix_oauth_grant_user ON platform.oauth_grant (user_id, client_id);

CREATE TABLE platform.api_token (          -- 开放 API 长期令牌（迁移 0009，第 9.9 节，ADR-080）
  id             uuid PRIMARY KEY,         -- 令牌中编码的 ID
  kind           text NOT NULL CHECK (kind IN ('personal', 'service')),
  user_id        uuid NOT NULL REFERENCES platform.users(id),   -- 个人：本人；服务：服务客户端的服务用户
  client_id      text REFERENCES platform.oauth_client(id),     -- 只有服务密钥有
  name           text NOT NULL,
  token_hash     text NOT NULL,            -- sha256(完整令牌) 十六进制；明文不保存
  display_prefix text NOT NULL,            -- 令牌前 12 个字符
  scopes         text[] NOT NULL,
  expires_at     timestamptz NOT NULL,
  last_used_at   timestamptz,              -- 每个令牌最多 5 分钟更新一次
  last_used_ip   text,
  revoked_at     timestamptz,
  revoked_by     uuid,
  created_by     uuid NOT NULL,
  created_at     timestamptz NOT NULL,
  CHECK ((kind = 'service') = (client_id IS NOT NULL))
);
CREATE INDEX ix_api_token_user ON platform.api_token (user_id, created_at DESC);
CREATE INDEX ix_api_token_client ON platform.api_token (client_id) WHERE client_id IS NOT NULL;

CREATE TABLE platform.oauth_auth_request ( -- 进行中的授权请求：/authorize 写入，/consent/{id} 与 platform.consent.get / decide 读取
  id             uuid PRIMARY KEY,         -- /consent/{id} 中的 id
  client_id      text NOT NULL,
  redirect_uri   text NOT NULL,
  scopes         text[] NOT NULL,
  resource       text NOT NULL,
  state          text,
  code_challenge text NOT NULL,            -- PKCE S256
  nonce          text,
  user_id        uuid,                     -- 登录后填入
  expires_at     timestamptz NOT NULL,     -- created_at + 10 分钟；过期行由清理任务删除
  created_at     timestamptz NOT NULL
);

CREATE TABLE platform.signing_key (
  kid         text PRIMARY KEY,
  alg         text NOT NULL,               -- ES256
  private_key text NOT NULL,               -- 加密（第 4.4 节格式）
  public_jwk  jsonb NOT NULL,
  status      text NOT NULL,               -- active | retiring | retired
  created_at  timestamptz NOT NULL
);

CREATE TABLE platform.web_session (        -- BFF 会话
  id_hash     text PRIMARY KEY,            -- 会话 ID 的 SHA-256
  user_id     uuid NOT NULL,
  auth_time   timestamptz NOT NULL,        -- 最近一次认证
  auth_methods text[] NOT NULL,            -- pwd | totp | webauthn | oidc
  created_at  timestamptz NOT NULL,
  last_seen   timestamptz NOT NULL,
  expires_at  timestamptz NOT NULL,
  ip          inet,
  user_agent  text
);
CREATE INDEX ix_web_session_user ON platform.web_session (user_id);

CREATE TABLE platform.webauthn_credential (
  id          bytea PRIMARY KEY,
  user_id     uuid NOT NULL,
  public_key  bytea NOT NULL,
  sign_count  bigint NOT NULL,
  name        text,
  created_at  timestamptz NOT NULL,
  last_used_at timestamptz,
  flags       smallint,                    -- 认证器数据标志字节（UP 0x01、UV 0x04、BE 0x08、BS 0x10），每次断言后更新；迁移 0005 补列
  aaguid      bytea,                       -- 认证器型号标识（16 字节）；迁移 0005 补列
  transports  text[] NOT NULL DEFAULT '{}' -- usb | nfc | ble | internal | hybrid；迁移 0005 补列
);
CREATE INDEX ix_webauthn_credential_user ON platform.webauthn_credential (user_id);

CREATE TABLE platform.login_failure (      -- 本地登录失败计数（第 9.2.1 节）
  key           text PRIMARY KEY,          -- "user:<小写用户名>"（只按用户名计数）
  count         int NOT NULL,
  window_start  timestamptz NOT NULL,      -- 计数窗口开始时间
  locked_until  timestamptz                -- 非空且晚于当前时间时拒绝登录
);
```

- 撤销授权、停用用户、刷新令牌重用检测时，按 `family_id` / `user_id` 批量吊销 `oauth_grant` 中的刷新令牌；已签发的 access token 不单独吊销，最多 10 分钟内自然失效（第 9.3.4 节）。
- `login_failure` 的计数阈值、窗口与锁定时长见第 9.2.1 节；登录成功时删除对应的行。`window_start` 早于 24 小时且未锁定的行由清理任务删除。
- `webauthn_credential.flags` 为 NULL 表示迁移 0005 之前注册、标志未知的凭据：首次断言以断言中的标志补写；此后 go-webauthn 校验 BE（备份资格）与注册时一致，不一致时拒绝（第 9.2.3 节）。
- `users.totp_secret` 解密后是 JSON `{"v":1,"secret":"<Base32 种子>","recovery":["<恢复码 SHA-256>",…]}`：恢复码与种子存在一起，不另建表；使用一个恢复码即从数组中删除并重新加密写回（在 `SELECT … FOR UPDATE` 锁定的行上）。早期只含 Base32 种子的明文仍兼容（视为没有恢复码）。

### 4.5.5 确认、通知、审计

```sql
CREATE TABLE platform.pending_confirmation (
  id              uuid PRIMARY KEY,
  user_id         uuid NOT NULL,             -- 冻结的 Principal
  client_id       text NOT NULL,
  scopes          text[] NOT NULL,
  channel         text NOT NULL,             -- mcp | http | ui | assistant
  env             text NOT NULL DEFAULT 'prod',  -- v2：冻结的环境；确认执行时在该环境中执行（第 6.20.3 节）
  capability_id   text NOT NULL,
  args            jsonb NOT NULL,            -- 冻结的参数
  args_hash       text NOT NULL,
  snapshot_no     bigint,                    -- 冻结时的应用快照号（不是 DSL 版本号）；平台能力为空
  preview         jsonb,                     -- dry-run 预览
  risk            text NOT NULL,             -- low | medium | high | critical
  status          text NOT NULL,             -- pending | approved | executed | failed | rejected | expired
  requires_reauth boolean NOT NULL,
  created_at      timestamptz NOT NULL,
  expires_at      timestamptz NOT NULL,      -- 默认 created_at + 10 分钟
  decided_at      timestamptz,
  result          jsonb                      -- 执行结果（只含标识性字段）或失败原因
);
CREATE INDEX ix_pending_confirmation_user ON platform.pending_confirmation (user_id, created_at DESC);
CREATE INDEX ix_pending_confirmation_cleanup ON platform.pending_confirmation (status, expires_at);
```

状态转换（第 10.6.3 节）：

| 从 | 到 | 条件 |
|---|---|---|
| `pending` | `approved` | 用户在确认页确认；`UPDATE … WHERE status = 'pending' AND expires_at > now()` 影响 1 行 |
| `pending` | `rejected` | 用户拒绝 |
| `pending` | `expired` | 超过 `expires_at` 未决定（清理任务或读取时判定） |
| `approved` | `executed` / `failed` | 执行结束 |
| `approved` | `failed` | 超过 5 分钟仍未结束（进程崩溃），由清理任务置为失败 |

`executed`、`failed`、`rejected`、`expired` 的记录在 `decided_at`（`expired` 为 `expires_at`）之后保留 24 小时再删除。

```sql
CREATE TABLE platform.notification (
  id          uuid PRIMARY KEY,
  user_id     uuid NOT NULL,
  app_key     text,
  kind        text NOT NULL,               -- approval | mention | automation | system | sla（时限预警与超时，ADR-091）| agent_task（任务终态/阻塞，0015）| agent_waiting（助理在等你：追问、命令审批、待确认、等待超时，0025，ADR-244）
  title       text NOT NULL,
  body        text,
  link        jsonb,                       -- 应用链接 {"app":"crm","object":"opportunity","id":"...","env":"test"}（env 缺省为正式版，v2）；或平台页面链接 {"page":"assistant","conversation":…,"task":…} 等（ADR-245，取值见第 12.11.1 节）
  env         text NOT NULL DEFAULT 'prod',  -- v2：prod | test。test 的通知标题带 "【测试版】" 前缀，不发邮件、不推送渠道（第 6.20.4 节）
  read_at     timestamptz,
  created_at  timestamptz NOT NULL
);
CREATE INDEX ix_notification_user ON platform.notification (user_id, created_at DESC);
CREATE INDEX ix_notification_unread ON platform.notification (user_id, kind) WHERE read_at IS NULL;  -- 未读计数（0012）

-- 通知偏好（0012，ADR-093）：每类通知除站内通知外还经哪些外部渠道送达。站内通知总是写入，不可关闭。
-- 没有记录时取默认值：approval / mention / sla 为 {im}，automation / system 为 {}；邮件在没有记录时按发送方要求（第 11.3 节）。
CREATE TABLE platform.notify_pref (
  user_id  uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  kind     text NOT NULL CHECK (kind IN ('approval', 'mention', 'automation', 'system', 'sla', 'agent_task', 'agent_waiting')), -- agent_task 由 0015、agent_waiting 由 0025 放宽
  channels text[] NOT NULL CHECK (channels <@ ARRAY['email', 'im']::text[]),
  PRIMARY KEY (user_id, kind)
);

-- 统一待办（0012，ADR-092；第 11.13 节）：审批待办、抄送待阅由 todo.sync 从各应用的 approval_task 同步（ref_id 为任务 ID），
-- 外部待办由 platform.todo.push 推入（system 为外部系统标识，ref_id 为外部 ID）。测试环境的审批待办 env = test。
CREATE TABLE platform.todo (
  id             uuid PRIMARY KEY,
  user_id        uuid NOT NULL,
  source         text NOT NULL CHECK (source IN ('approval', 'cc', 'external')),
  app_key        text,
  env            text NOT NULL DEFAULT 'prod' CHECK (env IN ('prod', 'test')),
  system         text,
  ref_id         text NOT NULL,
  title          text NOT NULL,
  summary        text,
  link           jsonb,                    -- 审批与抄送：同 notification.link（{"app","object":"approval","id":实例 ID,"env"?}）
  url            text,                     -- 外部待办：http(s) 地址，新窗口打开
  delegated_from uuid,                     -- 委托：原审批人
  status         text NOT NULL CHECK (status IN ('open', 'done', 'canceled')),
  due_at         timestamptz,
  created_at     timestamptz NOT NULL,
  updated_at     timestamptz NOT NULL,
  done_at        timestamptz,
  CHECK ((source = 'external') = (system IS NOT NULL AND app_key IS NULL))
);
CREATE UNIQUE INDEX ux_todo_ref ON platform.todo (source, coalesce(app_key, system), env, ref_id, user_id);
CREATE INDEX ix_todo_user_open ON platform.todo (user_id, created_at DESC, id DESC) WHERE status = 'open';
CREATE INDEX ix_todo_user ON platform.todo (user_id, status, created_at DESC, id DESC);
CREATE INDEX ix_todo_app_open ON platform.todo (app_key, env) WHERE status = 'open' AND app_key IS NOT NULL;

CREATE TABLE platform.audit (
  id             uuid NOT NULL,
  at             timestamptz NOT NULL,
  user_id        uuid,
  client_id      text,
  channel        text,
  capability_id  text NOT NULL,
  outcome        text NOT NULL,            -- ok（只记录成功的调用；失败、被拒绝、需确认的调用只记入 call_log，第 10.8 节）
  args           jsonb,                    -- 已脱敏
  result_summary jsonb,
  trace_id       text,
  duration_ms    int,
  PRIMARY KEY (id, at)
) PARTITION BY RANGE (at);                 -- 按月分区
CREATE INDEX ix_audit_user ON platform.audit (user_id, at);
CREATE INDEX ix_audit_client ON platform.audit (client_id, at);

CREATE TABLE platform.call_log (           -- 全部调用（含被拒绝、失败、确认中），异步批量写入
  id             uuid NOT NULL,
  at             timestamptz NOT NULL,
  user_id        uuid,
  client_id      text,
  channel        text NOT NULL,            -- mcp | http | ui | workflow | assistant
  app_key        text,                     -- 平台能力为空
  env            text NOT NULL DEFAULT 'prod',  -- v2：prod | test（第 6.20 节）；平台能力为 prod
  capability_id  text NOT NULL,
  outcome        text NOT NULL,            -- ok | error
  error_code     text,                     -- 第 10.5.1 节的错误码
  duration_ms    int NOT NULL,
  ip             inet,
  trace_id       text,                     -- 请求 ID（= 响应头 X-Request-Id 与错误的 traceId，ADR-467）
  error_message  text CHECK (error_message IS NULL OR char_length(error_message) <= 2000),
                                           -- 迁移 0064：internal 为脱敏的内部原因摘要，其他为对外 message
  error_reason   text,                     -- 迁移 0064：错误 details.reason（如 capability_not_found）
  PRIMARY KEY (id, at)
) PARTITION BY RANGE (at);                 -- 按天分区，保留 call_log.retention_days（默认 180 天，ADR-525）
CREATE INDEX ix_call_log_user ON platform.call_log (user_id, at);
CREATE INDEX ix_call_log_client ON platform.call_log (client_id, at);
```

**分区维护：** 由定时任务（第 11.6 节）通过 migrator 池执行，以 `SET LOCAL ROLE zeokeel_platform_owner`（平台表）或 `zeokeel_app_<key>_owner`（应用表）创建与删除分区。分区边界一律用 UTC，命名为 `<表名>_<yyyymm>`（按月）或 `<表名>_<yyyymmdd>`（按天）：

```sql
CREATE TABLE IF NOT EXISTS platform.audit_202612 PARTITION OF platform.audit
  FOR VALUES FROM ('2026-12-01 00:00:00+00') TO ('2027-01-01 00:00:00+00');
CREATE TABLE IF NOT EXISTS platform.call_log_20261210 PARTITION OF platform.call_log
  FOR VALUES FROM ('2026-12-10 00:00:00+00') TO ('2026-12-11 00:00:00+00');
-- 兜底分区（ADR-525）：每张分区表都有，维护任务长期未运行时写入不报错
CREATE TABLE IF NOT EXISTS platform.call_log_default PARTITION OF platform.call_log DEFAULT;
-- 过期分区：先分离再删除（第 15.10 节；有兜底分区时不能用 CONCURRENTLY）
ALTER TABLE platform.call_log DETACH PARTITION platform.call_log_20260409;
DROP TABLE platform.call_log_20260409;
```

分区不继承父表的 RLS 策略与授权；分区一律只经父表访问，RLS 与授权在父表上生效。

| 分区表 | 粒度 | 预建 | 保留 |
|---|---|---|---|
| `platform.audit`、`app_<key>_sys.audit` | 月 | 未来 3 个月 | `audit.retention_days`（默认 365 天），按整月删除 |
| `platform.call_log` | 天 | 未来 7 天 | `call_log.retention_days`（默认 180 天） |
| `platform.sandbox_egress`、`platform.agent_activity` | 月 | 未来 3 个月 | 默认 180 天（第 4.5.10 节） |
| `app_<key>_sys.record_history` | 月 | 未来 3 个月 | 不自动删除 |

审计、调用日志、出网记录、助理行为记录属于网络日志，保留天数为 0（永久）或不少于 180 天（ADR-525，第 15.10 节）。

### 4.5.6 幂等与额度

```sql
CREATE TABLE platform.idempotency (        -- 平台能力的幂等，结构与语义同第 10.7 节的 app_<key>_sys.idempotency
  principal_id    uuid NOT NULL,
  client_id       text NOT NULL,
  capability_id   text NOT NULL,
  key             text NOT NULL,
  args_hash       text NOT NULL,
  status          text NOT NULL,           -- confirming | pending | done
  confirmation_id uuid,
  result          jsonb,                   -- 只保存标识性字段
  created_at      timestamptz NOT NULL,
  PRIMARY KEY (principal_id, client_id, capability_id, key)
);
CREATE INDEX ix_idempotency_created ON platform.idempotency (created_at);   -- 每小时清理 24 小时前的行
```

- **private_key_jwt 断言的 `jti` 防重放**（第 9.3.2 节）借用本表，不另建表：`principal_id = '00000000-0000-0000-0000-000000000000'`、`client_id` = 客户端、`capability_id = 'oauth.client_assertion'`、`key` = `jti`、`args_hash = ''`、`status = 'done'`；`INSERT … ON CONFLICT DO NOTHING` 未插入行即为重放。断言的 `exp` 不晚于当前时间 + 5 分钟，24 小时的清理周期足以覆盖。

```sql
CREATE TABLE platform.quota_usage (
  user_id   uuid NOT NULL,
  kind      text NOT NULL,                 -- export_rows | assistant_tokens
  day       date NOT NULL,                 -- 按发起导出的应用的时区（Application.spec.timezone）计算的自然日（第 8.12 节）
  used      bigint NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, kind, day)
);
```

- 额度预扣（第 8.12 节，`$4` 为本次预扣量，`$5` 为额度上限）：

  ```sql
  INSERT INTO platform.quota_usage (user_id, kind, day, used)
  SELECT $1::uuid, $2::text, $3::date, $4::bigint
   WHERE $4::bigint <= $5::bigint
  ON CONFLICT (user_id, kind, day) DO UPDATE
     SET used = platform.quota_usage.used + EXCLUDED.used
   WHERE platform.quota_usage.used + EXCLUDED.used <= $5::bigint
  RETURNING used;
  ```

  没有返回行表示超额。任务失败时按实际未导出的行数退回（`UPDATE … SET used = used - $n`）。
- AI 助手的全平台每日 token 用量（`assistant.max_tokens_per_day`，第 14.2 节）复用本表：`user_id` 为 system 用户、`kind = 'assistant_tokens'`、`day` 按 `server.timezone` 计算；每次模型调用后 `INSERT … ON CONFLICT (user_id, kind, day) DO UPDATE SET used = used + EXCLUDED.used` 累加（不预扣：达到上限后拒绝新的轮次，当前轮次不中断）。
- `quota_usage` 保留 30 天。

### 4.5.7 任务队列

`platform.job` 是所有应用共用的任务队列，处理逻辑见第 11.1 节。

```sql
CREATE TABLE platform.job (
  id            uuid PRIMARY KEY,
  queue         text NOT NULL,          -- default | outbox | workflow | webhook | backfill | import | maintenance
  kind          text NOT NULL,          -- 处理器名，如 "workflow.step"、"outbox.deliver"、"app.provision"、"migration.run"
  app_key       text,
  env           text NOT NULL DEFAULT 'prod',  -- v2：prod | test；应用任务在哪个环境中执行（第 3.9 节）。平台任务为 prod
  payload       jsonb NOT NULL,
  priority      smallint NOT NULL DEFAULT 0,   -- 越大越先
  run_at        timestamptz NOT NULL,
  attempts      int NOT NULL DEFAULT 0,
  max_attempts  int NOT NULL DEFAULT 10,
  releases      int NOT NULL DEFAULT 0,  -- 优雅退出归还次数（迁移 0066，第 11.1.2 节，ADR-474）；续推进时清零
  status        text NOT NULL,          -- queued | running | succeeded | failed | cancelled
  locked_by     uuid,                   -- 实例 ID
  locked_until  timestamptz,            -- 租约到期时间
  last_error    text,
  unique_key    text,                   -- 去重键
  created_by    uuid,                   -- 提交任务的用户；系统任务为 system 用户或空
  progress      jsonb,                  -- 例如 {"done": 1200, "total": 5000}
  result        jsonb,                  -- 例如成功数、失败明细、导出文件 ID
  created_at    timestamptz NOT NULL,
  finished_at   timestamptz
);
CREATE INDEX ix_job_ready ON platform.job (queue, priority DESC, run_at) WHERE status = 'queued';
CREATE UNIQUE INDEX ux_job_unique ON platform.job (unique_key) WHERE unique_key IS NOT NULL AND status IN ('queued','running');
CREATE INDEX ix_job_lease ON platform.job (locked_until) WHERE status = 'running';
CREATE INDEX ix_job_creator ON platform.job (created_by, created_at DESC);
CREATE INDEX ix_job_app ON platform.job (app_key, created_at DESC) WHERE app_key IS NOT NULL;
```

- 入队去重：`INSERT … ON CONFLICT (unique_key) WHERE unique_key IS NOT NULL AND status IN ('queued','running') DO NOTHING`（第 11.1 节）。测试环境任务的 `unique_key` 必须带环境前缀 `test:`（例如 `test:workflow.step:<实例 ID>:<seq>`），避免与正式版同名任务去重冲突（v2）。
- 完成、失败、续约的 `UPDATE` 必须带 `WHERE id = $1 AND locked_by = $instance AND status = 'running'`，影响 0 行表示租约已被他人接管，丢弃本次结果。
- `<app>.job.get` / `cancel`、`platform.job.get` / `cancel` 只允许 `created_by` = 当前用户、应用 `admin`（应用任务）或 `platform_admin`（第 8.11 节）。

### 4.5.8 AI 助手（P1）

AI 构建助手（第 14 章）的会话与消息，由平台库迁移 `0002_assistant` 创建。只由 `internal/assistant` 的 `PGStore`（`zeokeel_platform_rw`）读写；会话只对本人可见（第 14.5 节）。

```sql
CREATE TABLE platform.assistant_conversation (
  id              uuid PRIMARY KEY,
  app             text,                          -- 应用 key；kind = 'personal' 时为 NULL（跨应用主会话）
  kind            text NOT NULL DEFAULT 'app'    -- ADR-157：个人助理是跨应用会话（平台迁移 0015 加列）
                  CHECK (kind IN ('app','personal')),
  user_id         uuid NOT NULL REFERENCES platform.users(id),
  title           text NOT NULL,                 -- 首条消息的前 50 个字符
  clarify_rounds  int NOT NULL DEFAULT 0,        -- 连续未产生草稿变更的轮次数（澄清最多 3 轮，第 14.3 节）
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL,
  -- 应用会话必须有 app；个人助理会话必须没有（ADR-157）
  CONSTRAINT ck_assistant_conversation_kind
    CHECK ((kind = 'app') = (app IS NOT NULL))
);
CREATE INDEX ix_assistant_conversation_user ON platform.assistant_conversation (user_id, app, updated_at DESC);

CREATE TABLE platform.assistant_message (
  conversation_id  uuid NOT NULL REFERENCES platform.assistant_conversation(id) ON DELETE CASCADE,
  seq              int NOT NULL,                 -- 会话内序号，从 1 起连续
  role             text NOT NULL,                -- user | assistant（工具结果是 role = user 的 tool_result 块）
  content          jsonb NOT NULL,               -- 与提供方无关的内容块数组（text / tool_use / tool_result / opaque）
  idempotency_key  text,                         -- chat 调用的幂等键，只在成功轮次的最后一条消息上
  result           jsonb,                        -- 本轮结果（chat 的输出；失败轮次另带 error），只在每轮最后一条消息上
  created_at       timestamptz NOT NULL,
  PRIMARY KEY (conversation_id, seq)
);
CREATE UNIQUE INDEX ux_assistant_message_idem ON platform.assistant_message (conversation_id, idempotency_key)
  WHERE idempotency_key IS NOT NULL;
```

- 保存一个轮次在一个事务中完成：继续已有会话时先 `SELECT … FROM platform.assistant_conversation WHERE id = $1 FOR UPDATE` 锁定会话行，`max(seq)` 不等于本轮开始时读到的消息数时说明有并发轮次，回滚并返回 `conflict`（可重试）；随后插入本轮消息（序号连续）并更新 `clarify_rounds`、`updated_at`。新会话在同一事务中 `INSERT` 会话行与首轮消息（只有至少完成一次模型调用的轮次才保存）。
- 幂等键按（用户、应用）唯一：带幂等键保存时先取事务级 advisory lock（`pg_advisory_xact_lock(hashtextextended('zeokeel.assistant:<app>:<user_id>:<key>', 0))`，新会话还没有会话行可锁），再检查该用户在该应用的会话中是否已有该键；已有时不写入，返回已保存的 `result`（重放）。
- 删除会话（`<app>.assistant.conversation.delete`）级联删除消息。会话不自动清理（P2 增加保留期设置）。
- **破坏性变更（ADR-157）**：后续 Agent 迁移（待实施）给本表加 `kind` 列并把 `app` 改为可空（`ALTER COLUMN app DROP NOT NULL`），用于新增的「个人助理」跨应用主会话。这是向后兼容的 expand 操作：`kind` 有默认值 `'app'` 且 `CHECK` 与新语义一致，既有行无需回填；旧二进制不认识 `kind` 与 `personal` 行时，其 `app IS NOT NULL` 的查询自然只看到应用会话，不会读到个人会话。**`kind = 'personal'` 的会话在该迁移之前不存在，因此没有回填风险。**

### 4.5.9 工作日历（M5，平台迁移 0011，ADR-090）

```sql
CREATE TABLE platform.calendar (
  id         uuid PRIMARY KEY,
  name       text NOT NULL UNIQUE CHECK (name ~ '^[a-z][a-z0-9_]{0,39}$'),  -- DSL 中按名称引用
  title      text NOT NULL,
  timezone   text NOT NULL DEFAULT '',          -- IANA 时区；空串表示 server.timezone
  weekdays   smallint[] NOT NULL DEFAULT '{1,2,3,4,5}',  -- 1 = 周一 … 7 = 周日
  hours      jsonb NOT NULL,                    -- 每日工作时段 [["09:00","12:00"],["13:00","18:00"]]，升序不重叠，可到 24:00
  builtin    boolean NOT NULL DEFAULT false,
  updated_by uuid,
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE platform.calendar_day (
  calendar_id uuid NOT NULL REFERENCES platform.calendar(id) ON DELETE CASCADE,
  day         date NOT NULL,
  kind        text NOT NULL CHECK (kind IN ('holiday', 'workday')),  -- 放假 | 调休上班
  hours       jsonb,                            -- 调休上班日的时段；为空时用日历的 hours
  note        text,
  PRIMARY KEY (calendar_id, day)
);
```

- 迁移内置两个日历（`builtin = true`）：`default`（默认工作日历，周一到周五 09:00–18:00，时区跟随 `server.timezone`）与 `always`（全天候 7×24，00:00–24:00）。内置日历不能删除，`always` 不能修改。不内置法定节假日：管理员每年用 `platform.calendar.import` 导入（CSV：`日期,类型,时段,说明`，类型为 `holiday` / `放假` 或 `workday` / `上班` / `调休`，单次最多 1000 行）。
- 每次修改发出 `cache_invalidate`（`cache = "calendar"`，`key` 为日历名，第 4.3 节）；各实例的日历缓存（`expr.Calendars` 与 `dsl.CalendarLookup` 的实现）失效后重新读取全部日历。

### 4.5.10 用户隔离运行时与 Agent 平台（MV3，平台迁移 0014_billing、0015_agent_platform，ADR-148、第 20 章）

> 表定义与第 20 章保持一致，此处只补第 4 章的通行约定（`GRANT`、分区、扩展依赖）。

**扩展依赖（2026-12-14 实施决定）**：原计划用 `btree_gist` 的 `EXCLUDE` 约束做 uid 独占与价目区间不重叠，但迁移以 `zeokeel_platform_owner` 执行，该角色没有 `CREATE EXTENSION` 权限。计费改用「未关闭区间部分唯一索引 + 事务内 advisory lock + handler 校验」，`user_runtime` 改用活跃行 `host_uid` 部分唯一索引；两者都不依赖扩展。历史行共享 `host_uid` 的记录仍可保留（只有活动行互斥；重启重置前必须先把旧行改为非活动状态）。

**迁移拆分（首批实现后）**：

| 迁移 | 建表 | 状态 |
|---|---|---|
| `0014_billing` | `model_price`、`usage_record`、`billing_account`、`billing_ledger`、`billing_daily` | 已实施 |
| `0015_agent_platform` | `assistant_conversation` 加 `kind`/放开 `app`、放宽 `notify_pref.kind`；`user_runtime`、`user_runtime_event`、`sandbox_egress`（默认分区）、`sandbox_exec_result`、`agent_task`、`agent_turn_record`、`agent_task_event`、`agent_checkpoint`、`agent_blackboard`、`mcp_grant`、`agent_grant_token`、`skill`、`skill_grant` | 已实施（与迁移文件同步；两组表有相互外键，因此合并为一个迁移） |
| `0025_agent_waiting_notify` | 放宽 `notify_pref.kind` 加 `agent_waiting`（ADR-244）；不建表 | 已实施 |
| `0034_agent_wechat` | `agent_wechat_binding`、`agent_wechat_inbound`、`agent_wechat_outbox`（微信 ClawBot 绑定、入站去重、出站队列，ADR-305，DDL 见第 21.12.5 节） | 已实施 |
| `0036_reserved_ftools_noop` | 占位（助理文件工具与大输出落盘不改表结构，ADR-311～314） | 已实施 |
| `0038_sched_reliability` | `agent_task.run_errors`、`retry_after`（执行出错计数与退避，ADR-319）；`agent_wechat_binding.inbound_fail_key`、`inbound_fail_count`（入站失败计数，ADR-321）；`agent_file_cleanup.file_ino`、`file_size`、`file_mtime`（清理指纹，ADR-320）；均 `ADD COLUMN IF NOT EXISTS`，不建表 | 已实施 |
| `0044_agent_memory_auto` | `agent_profile.memory_auto`（自动记忆开关，默认开；ADR-345） | 已实施 |
| `0045_agent_file_version` | `agent_file_version`（工作区报告类文件的历史版本索引：`id`、`user_id`、`path`、`sha256`、`bytes`、`source`、`task_id`、`created_at`；内容在工作区 `.zeokeel-versions/`，ADR-349，第 21.11.8 节） | 已实施 |
| `0048_agent_file_origin` | `agent_file_origin`（助理工作区文件的角色与来源，"我的文件" 默认隐藏过程文件的依据）、`agent_workspace_state`（已有数据迁移标记；ADR-359～362，第 21.11.9 节） | 已实施 |
| `0052_batch_confirm_wechat` | `pending_confirmation.kind`（`single` / `batch`）、`decided_via`（`ui` / `wechat` / `rule`）、`item_results`、`progress_at`（批量确认与决定来源，ADR-387、389）；`assistant_conversation.batch_rules`（会话内免确认，ADR-388）；新表 `agent_wechat_pending`（微信待确认编号，ADR-390）；DDL 见第 23.5.4.1 节与第 21.12.5 节 | 已实施 |
| `0056_reserved_r7gate` | 占位（对外发送闸门 `connector_send` 复用批量确认的表与 `assistant_conversation.batch_rules`，不改表结构，ADR-405～408） | 已实施 |
| `0059_agent_conversation_presence` | 新表 `agent_conversation_presence`（UNLOGGED；`stream_id` 主键、`user_id`、`conversation_id`、`seen_at`；对话页任务事件流的在场记录，ADR-427）；`agent_wechat_binding.notify` 列注释改为新含义（待确认与定时任务结果，ADR-429），数据不变 | 已实施 |
| `0060_ai_model_vision` | `ai_model.supports_vision boolean`（可空 = 按协议与型号推断；模型 "支持读图" 开关，ADR-430） | 已实施 |
| `0061_ui_appearance` | 新表 `ui_appearance`（`scope` 主键 `site` / `user:<用户 ID>`、`appearance`、`image` 及其类型 / 版本 / 尺寸 / 亮度统计、`updated_by`、`updated_at`；自定义背景图与全站默认外观，ADR-437、438，DDL 见第 4.5.1 节） | 已实施 |
| `0067_agent_grant_activity` | `agent_task.grant_jti`（员工指令任务的 GrantToken，引用 `agent_grant_token`，删除置空）与 `ix_grant_token_user`；新表 `agent_activity`（按月 `RANGE (at)`，default 分区 + 序列 `agent_activity_id_seq`，DDL 见第 21.5 节；ADR-476） | 已实施 |
| `0068_blackboard_creator_set_null` | `agent_blackboard.created_by_task_id` 外键改为 `ON DELETE SET NULL`：子任务把结论写进主任务黑板后，删除子任务不再被外键挡住（ADR-479） | 已实施 |
| `0069_agent_spawn_key` | `agent_task.spawn_key`（`spawn_task` 幂等键）与唯一索引 `ux_task_spawn_key (spawned_by_task_id, spawn_key) WHERE spawn_key IS NOT NULL`：崩溃恢复后重新生成的同一派出不重复派出（ADR-481） | 已实施 |
| `0075_partition_defaults` | `platform.audit`、`platform.call_log` 的兜底分区（ADR-525） | 已实施 |
| `0076_growth_indexes` | 随运营时间增长的表补索引：`agent_task`（等待对象、未结束任务、会话或运行时是否忙、更新时间）、`job` 结束时间、过期清理用的时间列、外键列、`users` 显示名与离职时间等（ADR-526） | 已实施 |
| `0077_run_records_retention` | 运行记录按保留天数删除用到的时间列索引：`notification.created_at`、已结束 `todo.done_at`、`connector_call.created_at`、`sandbox_exec_result.started_at`、`user_runtime_event.at`、`agent_auto_rule_hit.at`（ADR-527） | 已实施 |
| `0078_partition_billing` | `usage_record`、`billing_ledger` 改为按月分区：原表改名为 `<表>_legacy` 作为历史分区挂上（不复制数据），主键改为 `(id, at)`；新装时直接建空分区表（ADR-528） | 已实施 |
| `0081_partition_entities` | `assistant_conversation`、`agent_task`、`bot_conversation`（`id`）与 `bot_message`（`conversation_id`）改为 32 个哈希分区，复制数据，引用它们的外键先删后建；不含分区键的唯一约束移到辅助表：`agent_task_session_executing`、`agent_task_spawn_key`（触发器 `agent_task_unique_sync` 维护，约束名不变）、`bot_conversation_key`、`bot_message_external`（写入语句维护，随会话、消息级联删除）（ADR-534） | 已实施 |
| `0080_partition_hash_owner` | `assistant_message`（`conversation_id`）、`agent_task_event`、`agent_turn_record`、`agent_checkpoint`、`agent_shell_job`（`task_id`）、`todo`（`user_id`）、`kb_page_version`（`page_id`）改为 32 个哈希分区：复制数据到新的分区表后删掉原表；主键不含分区键的补上分区键；约束、索引、外键、权限按原表复制（ADR-531） | 已实施 |
| `0079_partition_run_records` | `notification`、`connector_call`（`created_at`）、`sandbox_exec_result`（`started_at`）、`user_runtime_event`、`agent_auto_rule_hit`（`at`）改为按月分区，做法同 0078，主键改为 `(id, <分区列>)`，权限按原表复制；用 `DO` 块，不需要 TEMP 权限（ADR-530） | 已实施 |
| `0029_ai_model_usage_daily` | `ai_model`、`usage_daily`；`usage_record.cache_write_tokens`、`model_price.cache_write_per_mtok`；`usage_record` 授予 `DELETE`（ADR-279、ADR-281、ADR-282） | 已实施 |

全部 DDL 见第 20 章 20.2.4、20.2.6、20.3.5、20.3.12、20.4.1、20.4.4、20.4.5、20.5.2，此处不重复。**每张表建表后必须立即 `GRANT` 给 `zeokeel_platform_rw`**，权限如下：

| 表 | rw 权限 | 说明 |
|---|---|---|
| `user_runtime`、`user_runtime_event` | DML | 运行时的生命周期由平台管理 |
| `sandbox_exec_result`、`sandbox_egress` | DML | 执行与流量记录 |
| `agent_task`、`agent_turn_record`、`agent_task_event`、`agent_checkpoint`、`agent_blackboard` | DML | 任务、回合、事件、检查点、黑板 |
| `mcp_grant`、`agent_grant_token` | DML | 授权 |
| `agent_activity` | DML | 助理行为审计（只记元数据，迁移 0067，ADR-476） |
| `skill`、`skill_grant` | DML | Skill 定义与分发 |
| `model_price` | SELECT, INSERT, UPDATE | 价目不给 `DELETE`：改价用 `effective_to` 关闭旧区间，保留历史价目 |
| `usage_record` | SELECT, INSERT, UPDATE, DELETE | 结算回写 `cost` / `settled`；`DELETE` 只用于按 `billing.usage_retention_days` 清理已汇入日账本的过期明细（迁移 0029，ADR-282） |
| `usage_daily` | SELECT, INSERT, DELETE | 永久日账本：维护任务按日删除后重算（迁移 0029，ADR-282） |
| `ai_model` | DML | 非默认的 AI 模型（迁移 0029，ADR-279） |
| `billing_account` | SELECT, INSERT, UPDATE | `used` 由预扣与结算更新 |
| `billing_daily` | SELECT, INSERT, UPDATE | 日限额用量，由预扣与结算更新 |
| `billing_ledger` | SELECT, INSERT | 流水只增不改 |

**分区要求**（第 15.10 节的分区维护一并覆盖）：

| 表 | 分区 | 保留 |
|---|---|---|
| `sandbox_egress` | 按月 `RANGE (first_at)` | 配置 `runtime.egress.retention_days`（默认 180 天，不少于 180 天）；有兜底分区；初始化、升级、启动与每日分区维护预建未来 3 个月并删除过期分区（ADR-525） |
| `agent_activity` | 按月 `RANGE (at)` | `agent.activity_retention_days`（默认 180 天）；bootstrap 与每日分区维护预建未来 3 个月并删除过期分区（迁移 0067，ADR-476） |
| `agent_task_event`、`agent_turn_record`、`agent_checkpoint`、`agent_shell_job` | `HASH (task_id)`，32 个分区 `<表>_p00`…`<表>_p31` | 随任务级联删除，不按时间过期；迁移 0080 复制数据改为哈希分区，主键不含 `task_id` 的改为 `(id, task_id)`（ADR-531） |
| `assistant_message` | `HASH (conversation_id)`，32 个分区 | 随对话删除；迁移 0080（ADR-531） |
| `agent_task`、`assistant_conversation`、`bot_conversation` | `HASH (id)`，32 个分区，主键 `(id)` 不变 | 被外键引用的实体表；迁移 0081（ADR-534），不含 `id` 的唯一约束在辅助表上 |
| `bot_message` | `HASH (conversation_id)`，32 个分区，主键 `(id, conversation_id)` | 随会话删除；迁移 0081（ADR-534） |
| `todo` | `HASH (user_id)`，32 个分区，主键 `(id, user_id)` | 已结束的按 `retention.records_days` 按行删除（第 15.10.1 节）；迁移 0080（ADR-531） |
| `kb_page_version` | `HASH (page_id)`，32 个分区 | 随页面删除；迁移 0080（ADR-531） |
| `usage_record` | 按月 `RANGE (at)`，主键 `(id, at)` | 迁移 0078 改为分区表（ADR-528）：原表作为历史分区 `usage_record_legacy` 挂上；明细按 `billing.usage_retention_days`（默认 760 天）逐行清理，不按分区删除 |
| `billing_ledger` | 按月 `RANGE (at)`，主键 `(id, at)` | 永久（金额审计）；迁移 0078 改为分区表，原表作为历史分区 `billing_ledger_legacy`（ADR-528） |
| `notification`、`connector_call` | 按月 `RANGE (created_at)`，主键 `(id, created_at)` | `retention.records_days`（默认 180 天）：整月过期的分区删除，其余到期行按行删除；迁移 0079，原表作为历史分区 `<表>_legacy`（ADR-530） |
| `sandbox_exec_result` | 按月 `RANGE (started_at)`，主键 `(id, started_at)` | 同上 |
| `user_runtime_event`、`agent_auto_rule_hit` | 按月 `RANGE (at)`，主键 `(id, at)` | 同上 |

**体量估算**（500 用户，见第 20 章 20.5、20.2.6）：`usage_record` 约 **550 万行/年**（含 `price_snapshot` jsonb）；`sandbox_egress` 约 **200 万行/年**；`agent_turn_record` 若保存完整 request/response 约 **1800 万行/年** —— 因此 `agent_turn_record.request` / `response` 只保存**摘要 + 引用**（完整内容在 `sandbox_exec_result` 或附件），不存整个上下文。

**跨应用注意**：`sandbox_exec_result.stdout_file` 指向**应用系统表** `app_<key>_sys.files`，不是平台表（第 13.1.2 节）；因此该行同时记 `app_key` 以定位是哪张表（第 20 章 20.3.12）。

## 4.6 应用系统表（schema `app_<key>_sys`）

**应用系统表索引（完整清单）：** `app_<key>_sys` 中只有下表列出的表；新增表必须修改本表。"rw 权限" 列是 `zeokeel_app_<key>_rw` 的权限（DML = `SELECT, INSERT, UPDATE, DELETE`）；`zeokeel_app_<key>_migrator` 对全部表有 DML。

| 表 | rw 权限 | 用途 | 定义位置 |
|---|---|---|---|
| `dsl_version` | SELECT, INSERT, UPDATE | DSL 版本（规范化 JSON 与原始 YAML）；`<app>.dsl.draft.save` 写草稿 | 第 6.17 节 |
| `dsl_resource` | SELECT, INSERT, UPDATE, DELETE | 版本的逐资源原始 YAML，与 `dsl_version.sources` 双写；`dsl_version.resources_hash` 与当前 `sources` 一致时读取优先用它（ADR-511） | 第 5.17 节 |
| `schema_snapshot` | SELECT | 物理结构快照 | 第 6.17 节 |
| `current_state` | SELECT | 当前快照号、发布版本号、迁移权 | 第 6.17 节 |
| `migration` | SELECT, INSERT, UPDATE | 迁移（`publish` 写计划，`migration.resume` / `abort` 改状态，第 6.6.1 节第 7 步） | 第 6.17 节 |
| `migration_step` | SELECT | 迁移步骤（只由迁移器写入） | 第 6.17 节 |
| `trash` | SELECT | 回收站登记 | 第 6.17 节 |
| `role_binding` | DML | 应用角色的成员 | 第 8.3 节 |
| `record_share` | DML | 手动共享 | 第 8.9 节 |
| `files`、`file_link` | DML | 附件元数据（含目标 `object_id`、`field_id`，P1 的 `extracted_text`）与记录关联 | 第 13.1.2 节 |
| `search_doc` | DML | 全文与语义检索（P1）：按（记录，来源）分行，含 `field_id`、原文 `content`、`row_version` | 第 13.2.2 节 |
| `record_history` | SELECT, INSERT | 字段级变更历史（按月分区，`PRIMARY KEY (id, at)`） | 第 7.9 节 |
| `counter` | DML | 自动编号 | 第 7.10 节 |
| `comment` | DML | 评论（P1） | 第 7.13 节 |
| `idempotency` | DML | 应用能力幂等 | 第 10.7 节 |
| `outbox` | DML | 事务外副作用 | 第 11.2 节 |
| `flow_instance`、`flow_step` | DML | 流程实例（`flow_step` 按 `instance_id` 哈希分为 32 个分区，ADR-533；`flow_instance.trigger_key` 唯一，触发去重；`flow_instance.state` 为执行器内部状态，DDL 见第 11.3 节） | 第 11.4.1 节 |
| `approval_instance`、`approval_task` | DML | 审批实例与任务（`approval_task` 按 `instance_id` 哈希分为 32 个分区，主键 `(id, instance_id)`，ADR-533） | 第 11.5.1 节 |
| `saved_view` | DML | 用户保存的列表视图（P1） | 第 12.9 节 |
| `webhook_state` | DML | Webhook 连续失败计数与停用状态 | 第 11.7 节 |
| `audit` | SELECT, INSERT | 应用审计（按月分区）；`platform.audit.query` 带 `app` 参数时也以 rw 读取 | 第 4.6.1 节 |
| `intercepted_effect` | SELECT, INSERT | v2：测试环境中被拦截、未真正执行的外部副作用（Webhook、连接器、`call: http` / `call: mcp`、邮件与渠道推送、跨应用写入）。正式版中也创建（保持两环境系统表一致），但只有测试环境写入 | 第 6.20.4 节 |
| `secret` | DML | Webhook、连接器、入站接口等的加密密钥 | 第 4.6.2 节 |
| `posting_entry` | SELECT, INSERT, UPDATE | M2：过账与转换回写的台账（每个源行对每个目标一条；冲销时标记 `reversed_at`；部分唯一索引防重复过账；按 `source_id` 哈希分为 32 个分区，主键 `(id, source_id)`，ADR-533） | 第 7.14 节 |
| `inbound_log` | SELECT, INSERT, DELETE | M4：入站接口与公开表单的投递日志（保留 30 天，每日 04:15 清理） | 第 4.6.3 节 |
| `sla_clock` | DML | M5：服务时限计时（每条记录、每个 SLA 一行；ADR-091） | 第 4.6.4 节 |

测试环境的 `app_<key>_test_sys` 包含本表列出的全部表，DDL 与授权相同（rw 角色为 `zeokeel_app_<key>_test_rw`）；其 `dsl_version` 记录的是同步到测试环境的版本（测试环境自己的版本号，第 6.20.2 节），`role_binding` 是测试环境的成员（试用者）。

除 `zeokeel_app_<key>_rw` 与 `zeokeel_app_<key>_migrator` 外，**禁止**向任何角色授予本 schema 中表的权限（`zeokeel_app_<key>_bi` 及其成员 `zeokeel_bi_<key>`、`zeokeel_sql_<key>` 只能读取 `app_<key>_bi` 视图，第 4.2 节）；`platform.audit.query` 带 `app` 参数时以 `zeokeel_app_<key>_rw` 读取 `audit`（第 8.11 节）。

`app_<key>_sys` 中还有迁移引擎生成的函数：汇总函数 `rollup_*`（属主 `zeokeel_app_<key>_migrator`，第 4.2.2 节、第 7.7 节）、`round_half_even`（属主 `zeokeel_app_<key>_owner`，第 8.6 节）、过渡触发器函数（第 6.4 节）。rw 只对前两类有 `EXECUTE`；migrator 另有 `round_half_even` 的 `EXECUTE`（第 6.19.1 节第 4 步）。

### 4.6.1 应用审计

结构与 `platform.audit` 相同，另加记录维度的列：

```sql
CREATE TABLE app_<key>_sys.audit (
  id             uuid NOT NULL,
  at             timestamptz NOT NULL,
  user_id        uuid,
  client_id      text,
  channel        text,
  capability_id  text NOT NULL,
  outcome        text NOT NULL,            -- ok（只记录成功的调用；失败、被拒绝、需确认的调用只记入 call_log，第 10.8 节）
  args           jsonb,                    -- 已脱敏
  result_summary jsonb,
  trace_id       text,
  duration_ms    int,
  object_id      text,                     -- 对象稳定 ID；应用级能力为空
  record_ids     uuid[],                   -- 涉及的记录
  field_reads    text[],                   -- 读取过的敏感字段（字段稳定 ID）
  PRIMARY KEY (id, at)
) PARTITION BY RANGE (at);                 -- 按月分区（第 4.5.5 节）
CREATE INDEX ix_audit_user ON app_<key>_sys.audit (user_id, at);
CREATE INDEX ix_audit_client ON app_<key>_sys.audit (client_id, at);
CREATE INDEX ix_audit_object ON app_<key>_sys.audit (object_id, at);
CREATE INDEX ix_audit_records ON app_<key>_sys.audit USING gin (record_ids);
```

**`intercepted_effect`（v2）：**

```sql
CREATE TABLE app_<key>_sys.intercepted_effect (
  id           uuid PRIMARY KEY,              -- UUIDv7
  at           timestamptz NOT NULL,
  kind         text NOT NULL,                 -- webhook | http | mcp | email | channel | cross_app_call | platform_call
  source       text NOT NULL,                 -- 产生者：流程稳定 ID、Webhook 名、连接器名或 "notification"
  target       text NOT NULL,                 -- URL（去掉查询串）、外部工具名、能力 ID 或收件人数
  summary      jsonb NOT NULL,                -- 已脱敏的请求摘要（方法、事件 type、参数键名），≤ 8 KB；不含密钥与请求体全文
  record_ids   uuid[],
  flow_instance_id uuid
);
CREATE INDEX ix_intercepted_effect_at ON app_<key>_sys.intercepted_effect (at DESC);
```

测试环境清空（`<app>.testenv.clear`）与重置时一并清除；另由每日维护任务删除 30 天前的行。

### 4.6.2 密钥

DSL 中的 `webhooks[].secretRef`（第 5.4 节）、`Connector.spec.auth.secretRef`（第 5.14 节）与 `Inbound.spec.auth.secretRef`（第 5.20 节）以 `name` 引用本表的行；DSL 中只出现引用名，不出现密钥。

```sql
CREATE TABLE app_<key>_sys.secret (
  name        text PRIMARY KEY,            -- secretRef 的值，api_name 规则
  purpose     text NOT NULL,               -- webhook | connector | inbound
  ciphertext  text NOT NULL,               -- 第 4.4 节格式
  created_by  uuid NOT NULL,
  created_at  timestamptz NOT NULL,
  updated_at  timestamptz NOT NULL
);
```

- 读取：运行时解密后用于 Webhook 签名、连接器认证或入站请求的验签（测试版的入站接口没有同名密钥时读取正式版的密钥，ADR-081）。写入：只允许应用 `admin` 通过能力（`<app>.secret.set` / `delete`，仅界面，输入输出见第 10.4.2 节；值以 `dek_platform_secrets` 加密）设置或删除密钥，能力的输入中密钥值只出现一次，响应与审计中替换为 `"***"`。
- 发布 DSL 时，`secretRef` 引用的 `name` 在本表中不存在则校验失败；反之，删除仍被当前发布版本引用（`webhooks[].secretRef`、`Connector.spec.auth.secretRef`、`Inbound.spec.auth.secretRef`）的密钥返回 `conflict`，`message` 与 `details.references` 列出引用位置。
- 密钥值禁止出现在审计、日志、DSL 导出与 `dsl_version` 中。

### 4.6.3 入站日志（M4，ADR-081、086）

```sql
CREATE TABLE app_<key>_sys.inbound_log (
  id          uuid NOT NULL,               -- UUIDv7
  kind        text NOT NULL,               -- inbound | public_form
  inbound_id  text NOT NULL,               -- 资源稳定 ID
  name        text NOT NULL,               -- 资源名
  at          timestamptz NOT NULL,
  status      int NOT NULL,                -- 返回的 HTTP 状态
  outcome     text NOT NULL,               -- accepted | ignored | duplicate | rejected | failed
  remote_ip   text,
  dedupe_key  text,
  event_id    uuid,                        -- emit 模式产生的事件
  record_id   uuid,                        -- 公开表单创建的记录
  error       text,                        -- 失败原因（不含请求体与密钥）
  duration_ms int NOT NULL DEFAULT 0,
  PRIMARY KEY (id, at)
) PARTITION BY RANGE (at);                 -- 按月分区（ADR-532）
CREATE INDEX ix_inbound_log_at ON app_<key>_sys.inbound_log (at DESC);
CREATE INDEX ix_inbound_log_name ON app_<key>_sys.inbound_log (kind, name, at DESC);
```

- 每次投递写一行；被拒绝的请求（鉴权失败、防刷未通过）按接口每秒最多记 1 条。不保存请求体。
- 公开表单的 "每天总数" 限制按本表当天（应用时区）`outcome = accepted` 的行数计算。
- 系统任务 `inbound_log_cleanup`（每天 04:15）删除 30 天前的行（正式版与测试版）。
- 按月分区（ADR-532）：兜底分区与未来 3 个月的分区由 `store.AppPartitions` 在建表、升级、启动与每日分区维护时补建；整月早于 30 天的分区由分区维护（03:30）删除，剩下不足整月的到期行由 `inbound_log_cleanup` 删除。旧应用的普通表在 `zeokeel upgrade` 时改名为 `inbound_log_legacy` 挂成历史分区（不复制数据）。

### 4.6.4 服务时限计时（M5，ADR-091）

```sql
CREATE TABLE app_<key>_sys.sla_clock (
  object_id    text NOT NULL,           -- 对象稳定 ID
  record_id    uuid NOT NULL,
  sla          text NOT NULL,           -- 对象 sla[].name
  calendar     text NOT NULL,           -- 开始计时时使用的日历名
  status       text NOT NULL,           -- running | paused | met | breached | canceled
  title        text,                    -- 记录显示名（事件与通知）
  started_at   timestamptz NOT NULL,
  segment_from timestamptz,             -- 当前运行段的起点；暂停或停止时为空
  elapsed_s    bigint NOT NULL DEFAULT 0,   -- 已累计的工作秒数（不含当前运行段）
  paused_s     bigint NOT NULL DEFAULT 0,   -- 累计暂停的自然秒数
  paused_at    timestamptz,
  target_s     bigint NOT NULL,         -- 最近一次求值的目标（工作秒）
  due_at       timestamptz,             -- 截止时刻（运行中才有）
  warn_at      timestamptz,             -- 预警时刻（warnBefore）
  warned       boolean NOT NULL DEFAULT false,
  breached_at  timestamptz,
  stopped_at   timestamptz,
  row_version  bigint NOT NULL,         -- 已处理的记录版本（丢弃更旧的事件）
  notify_to    jsonb,                   -- 通知字段的取值快照（字段名 → 用户 ID），扫描时通知用
  updated_at   timestamptz NOT NULL,
  PRIMARY KEY (object_id, record_id, sla)
);
CREATE INDEX ix_sla_due ON app_<key>_sys.sla_clock (due_at) WHERE status = 'running';
CREATE INDEX ix_sla_warn ON app_<key>_sys.sla_clock (warn_at) WHERE status = 'running' AND NOT warned;
```

计时规则见第 11.12 节。已有应用的系统表在升级时补建（`UpgradeSystemTables`）。

## 4.7 业务表

业务表由迁移引擎根据 DSL 生成，结构规则见第 6 章。每张业务表包含以下系统列：

| 列 | 类型 | 约束 | 说明 |
|---|---|---|---|
| `id` | uuid | PK | UUIDv7，由应用生成 |
| `created_at` | timestamptz | NOT NULL | |
| `created_by` | uuid | NOT NULL | |
| `updated_at` | timestamptz | NOT NULL | 写入管道设为 `now()`（即 `transaction_timestamp()`，第 8.10 节） |
| `updated_by` | uuid | NOT NULL | |
| `owner_id` | uuid | | 负责人，默认为创建人；NULL 表示无负责人（例如公海中的线索）。只能通过 `<app>.<obj>.assign` 修改（第 10.4.1 节） |
| `row_version` | bigint | NOT NULL DEFAULT 1 | 每次更新 +1 |
| `deleted_at` | timestamptz | | 软删除 |
| `deleted_by` | uuid | | |
| `_calc_rev` | int | NOT NULL DEFAULT 0 | 计算字段版本（第 7 章） |

每张业务表默认带以下索引（命名规则见第 6.4 节）：

| 索引 | 定义 |
|---|---|
| `pk_<对象短码>` | `PRIMARY KEY (id)` |
| `ix_<对象短码>_sys_owner` | `(owner_id, id)` |
| `ix_<对象短码>_sys_upd` | `(updated_at DESC, id DESC)` |
| `ix_<对象短码>_sys_crt` | `(created_at DESC, id DESC)` |

非唯一、无条件的 btree 索引（系统默认索引、外键索引、DSL 声明的普通索引）在末尾追加 `id`，方向与最后一列相同；已含 `id` 的不再追加。分页排序总以 `id` 收尾（第 7.3.1 节），这样 `ORDER BY …, id` + `LIMIT` 可以直接沿索引读出前 N 行，不用排序（ADR-535）。唯一索引、部分索引与 gin 索引不追加。

每张业务表都启用并强制 RLS，策略见第 8.10 节：

```sql
ALTER TABLE app_crm.opportunity ENABLE ROW LEVEL SECURITY;
ALTER TABLE app_crm.opportunity FORCE ROW LEVEL SECURITY;
```

表权限由 `app_<key>` 上的默认权限授予 rw 与 migrator（第 4.2.2 节 "授权规则"）。
