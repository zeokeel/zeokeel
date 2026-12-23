-- ADR-530：运行记录表改为按月分区（RANGE），保留期满按分区删除：
--   notification (created_at)、connector_call (created_at)、sandbox_exec_result (started_at)、
--   user_runtime_event (at)、agent_auto_rule_hit (at)。
-- 做法同 0078（ADR-528）：不复制数据，原表改名为 <表>_legacy，作为历史分区 FOR VALUES FROM (MINVALUE) TO (<上界>) 挂上，
-- 上界为升级当月的下月初（UTC；有更晚的行时取其所在月的下月初）；表为空（新装）时直接删掉原表。
-- 主键改为 (id, <分区列>)。权限按原表逐条复制到新的分区表。用 DO 块而不是临时函数，不需要 TEMP 权限。
-- 升级在停机窗口内执行（挂历史分区时在原表上建一次主键索引并校验范围）。

DO $do$
DECLARE
  spec    text[];
  tbl     text;
  key     text;
  legacy  text;
  defs    text[];
  d       text;
  r       record;
  upper   timestamp;   -- UTC
  has_row boolean;
BEGIN
  FOREACH spec SLICE 1 IN ARRAY ARRAY[
    ['notification', 'created_at'],
    ['connector_call', 'created_at'],
    ['sandbox_exec_result', 'started_at'],
    ['user_runtime_event', 'at'],
    ['agent_auto_rule_hit', 'at']] LOOP
    tbl := spec[1];
    key := spec[2];
    legacy := tbl || '_legacy';

    -- 1. 记下原表的普通索引定义（主键之外），新的分区表按原名重建
    SELECT coalesce(array_agg(pg_get_indexdef(i.indexrelid) ORDER BY c.relname), '{}') INTO defs
      FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
     WHERE i.indrelid = format('platform.%I', tbl)::regclass AND NOT i.indisprimary;

    -- 2. 原表改名为历史表，其索引加 _legacy 后缀让出原名
    EXECUTE format('ALTER TABLE platform.%I RENAME TO %I', tbl, legacy);
    FOR r IN SELECT c.relname FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
              WHERE i.indrelid = format('platform.%I', legacy)::regclass LOOP
      EXECUTE format('ALTER INDEX platform.%I RENAME TO %I', r.relname, left(r.relname, 55) || '_legacy');
    END LOOP;

    -- 3. 新的分区表：列、默认值、NOT NULL 与 CHECK 约束同原表；外键、索引、权限逐条复制
    EXECUTE format('CREATE TABLE platform.%I (LIKE platform.%I INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING STORAGE) PARTITION BY RANGE (%I)', tbl, legacy, key);
    EXECUTE format('ALTER TABLE platform.%I ADD PRIMARY KEY (id, %I)', tbl, key);
    FOR r IN SELECT conname, pg_get_constraintdef(oid) AS def FROM pg_constraint
              WHERE conrelid = format('platform.%I', legacy)::regclass AND contype = 'f' ORDER BY conname LOOP
      EXECUTE format('ALTER TABLE platform.%I ADD CONSTRAINT %I %s', tbl, r.conname, r.def);
    END LOOP;
    FOREACH d IN ARRAY defs LOOP
      EXECUTE d; -- 定义里的表名就是 platform.<tbl>，现在指向新的分区表
    END LOOP;
    IF to_regclass(format('platform.%I', tbl || '_id_seq')) IS NOT NULL THEN
      EXECUTE format('ALTER SEQUENCE platform.%I OWNED BY platform.%I.id', tbl || '_id_seq', tbl);
    END IF;
    FOR r IN SELECT grantee, privilege_type FROM information_schema.role_table_grants
              WHERE table_schema = 'platform' AND table_name = legacy AND grantee <> current_user LOOP
      EXECUTE format('GRANT %s ON platform.%I TO %I', r.privilege_type, tbl, r.grantee);
    END LOOP;

    -- 4. 表为空（新装）：删掉原表
    EXECUTE format('SELECT EXISTS (SELECT 1 FROM platform.%I)', legacy) INTO has_row;
    IF NOT has_row THEN
      EXECUTE format('DROP TABLE platform.%I', legacy);
      CONTINUE;
    END IF;

    -- 5. 历史分区：去掉原表自己的主键（由分区表的主键代替；CHECK 约束保留），再挂上
    FOR r IN SELECT conname FROM pg_constraint
              WHERE conrelid = format('platform.%I', legacy)::regclass AND contype = 'p' LOOP
      EXECUTE format('ALTER TABLE platform.%I DROP CONSTRAINT %I', legacy, r.conname);
    END LOOP;
    EXECUTE format($q$SELECT greatest(date_trunc('month', now() AT TIME ZONE 'UTC'),
                                 coalesce(date_trunc('month', max(%I) AT TIME ZONE 'UTC'), '-infinity'))
                       + interval '1 month' FROM platform.%I$q$, key, legacy) INTO upper;
    EXECUTE format('ALTER TABLE platform.%I ATTACH PARTITION platform.%I FOR VALUES FROM (MINVALUE) TO (%L)', tbl, legacy, upper::text || '+00');
  END LOOP;
END
$do$;
