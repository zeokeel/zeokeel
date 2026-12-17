-- 读取一张表的列（第 10.9.6 节）。域类型解析为基础类型；数组取元素类型名前缀 "_" 的 typname。
-- $1 = 表的 oid
SELECT a.attname,
       format_type(a.atttypid, a.atttypmod),
       et.typname,
       et.typtype::text,
       et.typcategory = 'A',
       a.attnotnull,
       coalesce(col_description(a.attrelid, a.attnum), ''),
       CASE WHEN t.typtype = 'd' THEN t.typtypmod ELSE a.atttypmod END,
       CASE WHEN et.typtype = 'e' THEN
         (SELECT array_agg(e.enumlabel::text ORDER BY e.enumsortorder) FROM pg_enum e WHERE e.enumtypid = et.oid)
       END
  FROM pg_attribute a
  JOIN pg_type t ON t.oid = a.atttypid
  JOIN pg_type et ON et.oid = CASE WHEN t.typtype = 'd' THEN t.typbasetype ELSE t.oid END
 WHERE a.attrelid = $1 AND a.attnum > 0 AND NOT a.attisdropped
 ORDER BY a.attnum
