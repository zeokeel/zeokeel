-- ADR-528：计费明细 usage_record 与资金流水 billing_ledger 改为按月分区（RANGE (at)）。
-- 不复制数据：原表改名为 <表>_legacy，作为历史分区 FOR VALUES FROM (MINVALUE) TO (<上界>) 挂到新的分区表上，
-- 上界为升级当月的下月初（UTC；有更晚的行时取其所在月的下月初）。之后的月份由分区维护预建（store.PlatformPartitions）。
-- 新装时表为空，直接删掉原表，不留历史分区。
-- 代价：主键改为 (id, at)（分区表的唯一约束必须包含分区键），挂历史分区时在原表上重建一次 (id, at) 唯一索引并校验范围；
-- 升级在停机窗口内执行。

CREATE FUNCTION pg_temp.zk_partition_legacy(tbl text) RETURNS void LANGUAGE plpgsql AS $fn$
DECLARE
  legacy  text := tbl || '_legacy';
  defs    text[];
  d       text;
  r       record;
  upper   timestamp;   -- UTC
  has_row boolean;
BEGIN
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

  -- 3. 新的分区表：列、默认值（含主键序列）、NOT NULL 与 CHECK 约束同原表
  EXECUTE format('CREATE TABLE platform.%I (LIKE platform.%I INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING STORAGE) PARTITION BY RANGE (at)', tbl, legacy);
  EXECUTE format('ALTER TABLE platform.%I ADD PRIMARY KEY (id, at)', tbl);
  FOR r IN SELECT conname, pg_get_constraintdef(oid) AS def FROM pg_constraint
            WHERE conrelid = format('platform.%I', legacy)::regclass AND contype = 'f' ORDER BY conname LOOP
    EXECUTE format('ALTER TABLE platform.%I ADD CONSTRAINT %I %s', tbl, r.conname, r.def);
  END LOOP;
  FOREACH d IN ARRAY defs LOOP
    EXECUTE d; -- 定义里的表名就是 platform.<tbl>，现在指向新的分区表
  END LOOP;
  EXECUTE format('ALTER SEQUENCE platform.%I OWNED BY platform.%I.id', tbl || '_id_seq', tbl);

  -- 4. 表为空（新装）：删掉原表
  EXECUTE format('SELECT EXISTS (SELECT 1 FROM platform.%I)', legacy) INTO has_row;
  IF NOT has_row THEN
    EXECUTE format('DROP TABLE platform.%I', legacy);
    RETURN;
  END IF;

  -- 5. 历史分区：去掉原表自己的主键（由分区表的主键 (id, at) 代替；CHECK 约束保留，挂上时与分区表的合并），再挂上
  FOR r IN SELECT conname FROM pg_constraint
            WHERE conrelid = format('platform.%I', legacy)::regclass AND contype = 'p' LOOP
    EXECUTE format('ALTER TABLE platform.%I DROP CONSTRAINT %I', legacy, r.conname);
  END LOOP;
  EXECUTE format($q$SELECT greatest(date_trunc('month', now() AT TIME ZONE 'UTC'),
                               coalesce(date_trunc('month', max(at) AT TIME ZONE 'UTC'), '-infinity'))
                     + interval '1 month' FROM platform.%I$q$, legacy) INTO upper;
  EXECUTE format('ALTER TABLE platform.%I ATTACH PARTITION platform.%I FOR VALUES FROM (MINVALUE) TO (%L)', tbl, legacy, upper::text || '+00');
END
$fn$;

SELECT pg_temp.zk_partition_legacy('usage_record');
SELECT pg_temp.zk_partition_legacy('billing_ledger');
DROP FUNCTION pg_temp.zk_partition_legacy(text);

GRANT SELECT, INSERT, UPDATE, DELETE ON platform.usage_record TO zeokeel_platform_rw;
GRANT SELECT, INSERT ON platform.billing_ledger TO zeokeel_platform_rw;
