-- ADR-531：按所属对象增长、不按时间过期的明细表改为按所属对象 ID 哈希分区（HASH (<键>)，32 个分区 <表>_p00…<表>_p31）：
--   assistant_message (conversation_id)、agent_task_event (task_id)、agent_turn_record (task_id)、
--   agent_checkpoint (task_id)、agent_shell_job (task_id)、todo (user_id)、kb_page_version (page_id)。
-- 哈希分区不能把原表直接挂成分区，升级时复制数据（用户确认 "可以复制"）：原表改名为 <表>_old，
-- 建同结构的分区表，复制全部行，再建主键、唯一约束、索引与外键（批量建索引、一次性校验外键，比逐行快），最后删掉原表。
-- 主键不含分区键的改为 (<原主键列>, <键>)；其余唯一约束都已包含分区键。CHECK、默认值、权限按原表复制。
-- 用 DO 块，不需要 TEMP 权限。复制耗时与数据量成正比，在升级停机窗口内完成（升级前必须备份）。

DO $do$
DECLARE
  spec    text[];
  tbl     text;
  key     text;
  old     text;
  pk      text;
  idx     text[];
  uniq    text[];
  fks     text[];
  grants  text[];
  d       text;
  r       record;
  i       int;
BEGIN
  FOREACH spec SLICE 1 IN ARRAY ARRAY[
    ['assistant_message', 'conversation_id'],
    ['agent_task_event', 'task_id'],
    ['agent_turn_record', 'task_id'],
    ['agent_checkpoint', 'task_id'],
    ['agent_shell_job', 'task_id'],
    ['todo', 'user_id'],
    ['kb_page_version', 'page_id']] LOOP
    tbl := spec[1];
    key := spec[2];
    old := tbl || '_old';

    -- 1. 改名前记下：主键列、唯一约束、其他索引、外键、授权
    SELECT string_agg(quote_ident(a.attname), ', ' ORDER BY k.ord) INTO pk
      FROM pg_index ix
      CROSS JOIN LATERAL unnest(ix.indkey) WITH ORDINALITY AS k(attnum, ord)
      JOIN pg_attribute a ON a.attrelid = ix.indrelid AND a.attnum = k.attnum
     WHERE ix.indrelid = format('platform.%I', tbl)::regclass AND ix.indisprimary;
    IF pk IS NULL THEN
      RAISE EXCEPTION '表 platform.% 没有主键', tbl;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_index ix JOIN pg_attribute a ON a.attrelid = ix.indrelid AND a.attnum = ANY (ix.indkey)
                    WHERE ix.indrelid = format('platform.%I', tbl)::regclass AND ix.indisprimary AND a.attname = key) THEN
      pk := pk || ', ' || quote_ident(key);
    END IF;
    SELECT coalesce(array_agg(format('ALTER TABLE platform.%I ADD CONSTRAINT %I %s', tbl, conname, pg_get_constraintdef(oid)) ORDER BY conname), '{}')
      INTO uniq FROM pg_constraint WHERE conrelid = format('platform.%I', tbl)::regclass AND contype = 'u';
    SELECT coalesce(array_agg(format('ALTER TABLE platform.%I ADD CONSTRAINT %I %s', tbl, conname, pg_get_constraintdef(oid)) ORDER BY conname), '{}')
      INTO fks FROM pg_constraint WHERE conrelid = format('platform.%I', tbl)::regclass AND contype = 'f';
    SELECT coalesce(array_agg(pg_get_indexdef(ix.indexrelid) ORDER BY c.relname), '{}') INTO idx
      FROM pg_index ix JOIN pg_class c ON c.oid = ix.indexrelid
     WHERE ix.indrelid = format('platform.%I', tbl)::regclass
       AND NOT EXISTS (SELECT 1 FROM pg_constraint co WHERE co.conindid = ix.indexrelid AND co.conrelid = ix.indrelid);
    SELECT coalesce(array_agg(format('GRANT %s ON platform.%I TO %I', privilege_type, tbl, grantee)), '{}') INTO grants
      FROM information_schema.role_table_grants
     WHERE table_schema = 'platform' AND table_name = tbl AND grantee <> current_user;

    -- 2. 原表改名，其索引（连同约束）加 _old 后缀让出原名
    EXECUTE format('ALTER TABLE platform.%I RENAME TO %I', tbl, old);
    FOR r IN SELECT c.relname FROM pg_index ix JOIN pg_class c ON c.oid = ix.indexrelid
              WHERE ix.indrelid = format('platform.%I', old)::regclass LOOP
      EXECUTE format('ALTER INDEX platform.%I RENAME TO %I', r.relname, left(r.relname, 59) || '_old');
    END LOOP;

    -- 3. 分区表与 32 个哈希分区，复制数据
    EXECUTE format('CREATE TABLE platform.%I (LIKE platform.%I INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING STORAGE) PARTITION BY HASH (%I)', tbl, old, key);
    FOR i IN 0..31 LOOP
      EXECUTE format('CREATE TABLE platform.%I PARTITION OF platform.%I FOR VALUES WITH (MODULUS 32, REMAINDER %s)', tbl || '_p' || lpad(i::text, 2, '0'), tbl, i);
    END LOOP;
    EXECUTE format('INSERT INTO platform.%I SELECT * FROM platform.%I', tbl, old);

    -- 4. 主键、唯一约束、索引、外键、授权；删掉原表
    EXECUTE format('ALTER TABLE platform.%I ADD PRIMARY KEY (%s)', tbl, pk);
    FOREACH d IN ARRAY uniq || idx || fks || grants LOOP
      EXECUTE d; -- 索引定义里的表名就是 platform.<tbl>，现在指向新的分区表
    END LOOP;
    EXECUTE format('DROP TABLE platform.%I', old);
  END LOOP;
END
$do$;
