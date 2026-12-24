-- ADR-534：被外键引用的实体表改为 32 个哈希分区（复制数据）：assistant_conversation (id)、agent_task (id)、
-- bot_conversation (id)，以及 bot_message (conversation_id)。
-- 分区表的唯一约束必须包含分区键，下列不含分区键的唯一约束移到辅助表：
--   agent_task 的 ux_task_session_executing（同会话至多一个执行中任务，ADR-201）与 ux_task_spawn_key（ADR-481）：
--     辅助表 agent_task_session_executing、agent_task_spawn_key，由 agent_task 上的行级触发器维护；
--     辅助表主键沿用原约束名，冲突时的错误码（23505）与约束名不变，调用方无需改动。
--   bot_conversation 的 (bot_id, channel, peer_key) 与 bot_message 的 ux_bot_message_external：
--     辅助表 bot_conversation_key、bot_message_external，由写入语句在同一条语句里维护（ON CONFLICT 落在辅助表上），
--     随会话、消息级联删除。
-- 引用这些表的外键（任务明细、反馈、出网记录等）先删后建，指向新的分区表。
-- 用 DO 块，不需要 TEMP 权限。复制与重建外键的耗时与数据量成正比，在升级停机窗口内完成（升级前必须备份）。

-- 1. 不含分区键的唯一约束移到辅助表
DROP INDEX platform.ux_task_session_executing;
DROP INDEX platform.ux_task_spawn_key;
ALTER TABLE platform.bot_conversation DROP CONSTRAINT bot_conversation_bot_id_channel_peer_key_key;
DROP INDEX platform.ux_bot_message_external;

CREATE TABLE platform.agent_task_session_executing (
  session_id uuid NOT NULL,
  task_id    uuid NOT NULL,
  CONSTRAINT ux_task_session_executing PRIMARY KEY (session_id)
);
INSERT INTO platform.agent_task_session_executing (session_id, task_id)
SELECT session_id, id FROM platform.agent_task WHERE state = 'running' AND lease_until IS NOT NULL;

CREATE TABLE platform.agent_task_spawn_key (
  spawned_by_task_id uuid NOT NULL,
  spawn_key          text NOT NULL,
  task_id            uuid NOT NULL,
  CONSTRAINT ux_task_spawn_key PRIMARY KEY (spawned_by_task_id, spawn_key)
);
INSERT INTO platform.agent_task_spawn_key (spawned_by_task_id, spawn_key, task_id)
SELECT spawned_by_task_id, spawn_key, id FROM platform.agent_task WHERE spawn_key IS NOT NULL AND spawned_by_task_id IS NOT NULL;

CREATE TABLE platform.bot_conversation_key (
  bot_id          uuid NOT NULL,
  channel         text NOT NULL,
  peer_key        text NOT NULL,
  conversation_id uuid NOT NULL,
  CONSTRAINT ux_bot_conversation_peer PRIMARY KEY (bot_id, channel, peer_key)
);
CREATE INDEX ix_bot_conversation_key_conv ON platform.bot_conversation_key (conversation_id);
INSERT INTO platform.bot_conversation_key (bot_id, channel, peer_key, conversation_id)
SELECT bot_id, channel, peer_key, id FROM platform.bot_conversation;

CREATE TABLE platform.bot_message_external (
  bot_id          uuid NOT NULL,
  channel         text NOT NULL,
  external_id     text NOT NULL,
  message_id      uuid NOT NULL,
  conversation_id uuid NOT NULL,
  CONSTRAINT ux_bot_message_external PRIMARY KEY (bot_id, channel, external_id)
);
CREATE INDEX ix_bot_message_external_msg ON platform.bot_message_external (message_id, conversation_id);
INSERT INTO platform.bot_message_external (bot_id, channel, external_id, message_id, conversation_id)
SELECT bot_id, channel, external_id, id, conversation_id FROM platform.bot_message WHERE external_id <> '' AND role = 'user';

GRANT SELECT, INSERT, DELETE ON platform.agent_task_session_executing, platform.agent_task_spawn_key,
  platform.bot_conversation_key, platform.bot_message_external TO zeokeel_platform_rw;
GRANT UPDATE ON platform.bot_conversation_key TO zeokeel_platform_rw; -- 会话写入用 ON CONFLICT DO UPDATE 取已有会话 ID

-- 2. 改为哈希分区（同 0080，另外先删后建引用这些表的外键）
DO $do$
DECLARE
  spec    text[];
  tbl     text;
  key     text;
  old     text;
  rel     regclass;
  pk      text;
  idx     text[];
  uniq    text[];
  fks     text[];
  incoming text[];
  grants  text[];
  d       text;
  r       record;
  i       int;
BEGIN
  FOREACH spec SLICE 1 IN ARRAY ARRAY[
    ['assistant_conversation', 'id'],
    ['agent_task', 'id'],
    ['bot_conversation', 'id'],
    ['bot_message', 'conversation_id']] LOOP
    tbl := spec[1];
    key := spec[2];
    old := tbl || '_old';
    rel := format('platform.%I', tbl)::regclass;

    SELECT string_agg(quote_ident(a.attname), ', ' ORDER BY k.ord) INTO pk
      FROM pg_index ix
      CROSS JOIN LATERAL unnest(ix.indkey) WITH ORDINALITY AS k(attnum, ord)
      JOIN pg_attribute a ON a.attrelid = ix.indrelid AND a.attnum = k.attnum
     WHERE ix.indrelid = rel AND ix.indisprimary;
    IF NOT EXISTS (SELECT 1 FROM pg_index ix JOIN pg_attribute a ON a.attrelid = ix.indrelid AND a.attnum = ANY (ix.indkey)
                    WHERE ix.indrelid = rel AND ix.indisprimary AND a.attname = key) THEN
      pk := pk || ', ' || quote_ident(key);
    END IF;
    SELECT coalesce(array_agg(format('ALTER TABLE platform.%I ADD CONSTRAINT %I %s', tbl, conname, pg_get_constraintdef(oid)) ORDER BY conname), '{}')
      INTO uniq FROM pg_constraint WHERE conrelid = rel AND contype = 'u';
    SELECT coalesce(array_agg(format('ALTER TABLE platform.%I ADD CONSTRAINT %I %s', tbl, conname, pg_get_constraintdef(oid)) ORDER BY conname), '{}')
      INTO fks FROM pg_constraint WHERE conrelid = rel AND contype = 'f' AND conparentid = 0; -- 不含引用分区表时 PG 自动生成的分区级子约束
    -- 别的表引用本表的外键（分区表上的只取父表那一条，分区上的随父表删建）
    SELECT coalesce(array_agg(format('ALTER TABLE %s ADD CONSTRAINT %I %s', conrelid::regclass, conname, pg_get_constraintdef(oid)) ORDER BY conrelid::regclass::text, conname), '{}')
      INTO incoming FROM pg_constraint WHERE confrelid = rel AND conrelid <> rel AND contype = 'f' AND conparentid = 0;
    SELECT coalesce(array_agg(pg_get_indexdef(ix.indexrelid) ORDER BY c.relname), '{}') INTO idx
      FROM pg_index ix JOIN pg_class c ON c.oid = ix.indexrelid
     WHERE ix.indrelid = rel
       AND NOT EXISTS (SELECT 1 FROM pg_constraint co WHERE co.conindid = ix.indexrelid AND co.conrelid = ix.indrelid);
    SELECT coalesce(array_agg(format('GRANT %s ON platform.%I TO %I', privilege_type, tbl, grantee)), '{}') INTO grants
      FROM information_schema.role_table_grants
     WHERE table_schema = 'platform' AND table_name = tbl AND grantee <> current_user;

    FOR r IN SELECT conrelid::regclass AS child, conname FROM pg_constraint
              WHERE confrelid = rel AND conrelid <> rel AND contype = 'f' AND conparentid = 0 LOOP
      EXECUTE format('ALTER TABLE %s DROP CONSTRAINT %I', r.child, r.conname);
    END LOOP;

    EXECUTE format('ALTER TABLE platform.%I RENAME TO %I', tbl, old);
    FOR r IN SELECT c.relname FROM pg_index ix JOIN pg_class c ON c.oid = ix.indexrelid WHERE ix.indrelid = rel LOOP
      EXECUTE format('ALTER INDEX platform.%I RENAME TO %I', r.relname, left(r.relname, 59) || '_old');
    END LOOP;
    -- 自引用外键在原表上也要先删，否则复制进新表前的原表删不掉
    FOR r IN SELECT conname FROM pg_constraint WHERE conrelid = rel AND confrelid = rel AND contype = 'f' LOOP
      EXECUTE format('ALTER TABLE platform.%I DROP CONSTRAINT %I', old, r.conname);
    END LOOP;

    EXECUTE format('CREATE TABLE platform.%I (LIKE platform.%I INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING STORAGE) PARTITION BY HASH (%I)', tbl, old, key);
    FOR i IN 0..31 LOOP
      EXECUTE format('CREATE TABLE platform.%I PARTITION OF platform.%I FOR VALUES WITH (MODULUS 32, REMAINDER %s)', tbl || '_p' || lpad(i::text, 2, '0'), tbl, i);
    END LOOP;
    EXECUTE format('INSERT INTO platform.%I SELECT * FROM platform.%I', tbl, old);

    EXECUTE format('ALTER TABLE platform.%I ADD PRIMARY KEY (%s)', tbl, pk);
    FOREACH d IN ARRAY uniq || idx || fks || grants LOOP
      EXECUTE d;
    END LOOP;
    EXECUTE format('DROP TABLE platform.%I', old);
    FOREACH d IN ARRAY incoming LOOP
      EXECUTE d; -- 定义里引用的是 platform.<tbl>，现在指向新的分区表
    END LOOP;
  END LOOP;
END
$do$;

-- 3. 辅助表随会话、消息级联删除
ALTER TABLE platform.bot_conversation_key ADD CONSTRAINT bot_conversation_key_conversation_fkey
  FOREIGN KEY (conversation_id) REFERENCES platform.bot_conversation(id) ON DELETE CASCADE;
ALTER TABLE platform.bot_message_external ADD CONSTRAINT bot_message_external_message_fkey
  FOREIGN KEY (message_id, conversation_id) REFERENCES platform.bot_message(id, conversation_id) ON DELETE CASCADE;

-- 4. agent_task 的触发器维护两张辅助表：行进入（离开）唯一约束的范围时插入（删除）辅助表的行；
--    范围与键都没变时（例如续租只改 lease_until 的值）不动辅助表。
CREATE FUNCTION platform.agent_task_unique_sync() RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog AS $fn$
DECLARE
  old_exec  boolean := TG_OP <> 'INSERT' AND OLD.state = 'running' AND OLD.lease_until IS NOT NULL;
  new_exec  boolean := TG_OP <> 'DELETE' AND NEW.state = 'running' AND NEW.lease_until IS NOT NULL;
  old_spawn boolean := TG_OP <> 'INSERT' AND OLD.spawn_key IS NOT NULL AND OLD.spawned_by_task_id IS NOT NULL;
  new_spawn boolean := TG_OP <> 'DELETE' AND NEW.spawn_key IS NOT NULL AND NEW.spawned_by_task_id IS NOT NULL;
BEGIN
  IF TG_OP = 'UPDATE' AND old_exec AND new_exec AND OLD.session_id = NEW.session_id THEN
    old_exec := false;
    new_exec := false;
  END IF;
  IF TG_OP = 'UPDATE' AND old_spawn AND new_spawn AND OLD.spawned_by_task_id = NEW.spawned_by_task_id AND OLD.spawn_key = NEW.spawn_key THEN
    old_spawn := false;
    new_spawn := false;
  END IF;
  IF old_exec THEN
    DELETE FROM platform.agent_task_session_executing WHERE session_id = OLD.session_id AND task_id = OLD.id;
  END IF;
  IF old_spawn THEN
    DELETE FROM platform.agent_task_spawn_key WHERE spawned_by_task_id = OLD.spawned_by_task_id AND spawn_key = OLD.spawn_key AND task_id = OLD.id;
  END IF;
  IF new_exec THEN
    INSERT INTO platform.agent_task_session_executing (session_id, task_id) VALUES (NEW.session_id, NEW.id);
  END IF;
  IF new_spawn THEN
    INSERT INTO platform.agent_task_spawn_key (spawned_by_task_id, spawn_key, task_id) VALUES (NEW.spawned_by_task_id, NEW.spawn_key, NEW.id);
  END IF;
  RETURN NULL;
END
$fn$;
CREATE TRIGGER agent_task_unique_sync
  AFTER INSERT OR DELETE OR UPDATE OF state, lease_until, session_id, spawned_by_task_id, spawn_key ON platform.agent_task
  FOR EACH ROW EXECUTE FUNCTION platform.agent_task_unique_sync();
