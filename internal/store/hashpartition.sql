-- 把普通表 sch.tbl 改为按 key 哈希分区（parts 个分区 <表>_p00…），复制数据（ADR-531、ADR-533）。已是分区表时不做任何事。
-- 原表改名为 <表>_old；建同结构的分区表与分区，复制全部行，再建主键（不含分区键时补上）、唯一约束、索引、外键与授权，
-- 最后删掉原表。占位符由 store.HashPartitionTable 替换为 SQL 字符串字面量与整数。
DO $do$
DECLARE
  sch    text := {{schema}};
  tbl    text := {{table}};
  key    text := {{key}};
  parts  int  := {{parts}};
  old    text := {{table}} || '_old';
  rel    regclass;
  pk     text;
  uniq   text[];
  fks    text[];
  idx    text[];
  grants text[];
  d      text;
  r      record;
  i      int;
BEGIN
  rel := to_regclass(format('%I.%I', sch, tbl));
  IF rel IS NULL THEN
    RAISE EXCEPTION '表 %.% 不存在', sch, tbl;
  END IF;
  IF EXISTS (SELECT 1 FROM pg_partitioned_table WHERE partrelid = rel) THEN
    RETURN;
  END IF;

  -- 1. 改名前记下：主键列、唯一约束、其他索引、外键、授权
  SELECT string_agg(quote_ident(a.attname), ', ' ORDER BY k.ord) INTO pk
    FROM pg_index ix
    CROSS JOIN LATERAL unnest(ix.indkey) WITH ORDINALITY AS k(attnum, ord)
    JOIN pg_attribute a ON a.attrelid = ix.indrelid AND a.attnum = k.attnum
   WHERE ix.indrelid = rel AND ix.indisprimary;
  IF pk IS NULL THEN
    RAISE EXCEPTION '表 %.% 没有主键', sch, tbl;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_index ix JOIN pg_attribute a ON a.attrelid = ix.indrelid AND a.attnum = ANY (ix.indkey)
                  WHERE ix.indrelid = rel AND ix.indisprimary AND a.attname = key) THEN
    pk := pk || ', ' || quote_ident(key);
  END IF;
  SELECT coalesce(array_agg(format('ALTER TABLE %I.%I ADD CONSTRAINT %I %s', sch, tbl, conname, pg_get_constraintdef(oid)) ORDER BY conname), '{}')
    INTO uniq FROM pg_constraint WHERE conrelid = rel AND contype = 'u';
  SELECT coalesce(array_agg(format('ALTER TABLE %I.%I ADD CONSTRAINT %I %s', sch, tbl, conname, pg_get_constraintdef(oid)) ORDER BY conname), '{}')
    INTO fks FROM pg_constraint WHERE conrelid = rel AND contype = 'f' AND conparentid = 0; -- 不含引用分区表时 PG 自动生成的分区级子约束
  SELECT coalesce(array_agg(pg_get_indexdef(ix.indexrelid) ORDER BY c.relname), '{}') INTO idx
    FROM pg_index ix JOIN pg_class c ON c.oid = ix.indexrelid
   WHERE ix.indrelid = rel
     AND NOT EXISTS (SELECT 1 FROM pg_constraint co WHERE co.conindid = ix.indexrelid AND co.conrelid = ix.indrelid);
  SELECT coalesce(array_agg(format('GRANT %s ON %I.%I TO %I', privilege_type, sch, tbl, grantee)), '{}') INTO grants
    FROM information_schema.role_table_grants
   WHERE table_schema = sch AND table_name = tbl AND grantee <> current_user;

  -- 2. 原表改名，其索引（连同约束）加 _old 后缀让出原名
  EXECUTE format('ALTER TABLE %I.%I RENAME TO %I', sch, tbl, old);
  FOR r IN SELECT c.relname FROM pg_index ix JOIN pg_class c ON c.oid = ix.indexrelid WHERE ix.indrelid = rel LOOP
    EXECUTE format('ALTER INDEX %I.%I RENAME TO %I', sch, r.relname, left(r.relname, 59) || '_old');
  END LOOP;

  -- 3. 分区表与哈希分区，复制数据
  EXECUTE format('CREATE TABLE %I.%I (LIKE %I.%I INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING STORAGE) PARTITION BY HASH (%I)',
                 sch, tbl, sch, old, key);
  FOR i IN 0..parts - 1 LOOP
    EXECUTE format('CREATE TABLE %I.%I PARTITION OF %I.%I FOR VALUES WITH (MODULUS %s, REMAINDER %s)',
                   sch, tbl || '_p' || lpad(i::text, 2, '0'), sch, tbl, parts, i);
  END LOOP;
  EXECUTE format('INSERT INTO %I.%I SELECT * FROM %I.%I', sch, tbl, sch, old);

  -- 4. 主键、唯一约束、索引、外键、授权；删掉原表
  EXECUTE format('ALTER TABLE %I.%I ADD PRIMARY KEY (%s)', sch, tbl, pk);
  FOREACH d IN ARRAY uniq || idx || fks || grants LOOP
    EXECUTE d; -- 索引定义里的表名就是 <sch>.<tbl>，现在指向新的分区表
  END LOOP;
  EXECUTE format('DROP TABLE %I.%I', sch, old);
END
$do$;
