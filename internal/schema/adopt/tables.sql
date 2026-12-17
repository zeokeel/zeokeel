-- 列出 schema 中可接入的表（普通表与分区父表，不含分区子表），按名称的字节序排列。
-- $1 = schema
SELECT c.relname::text
  FROM pg_class c
  JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = $1 AND c.relkind IN ('r', 'p') AND NOT c.relispartition
 ORDER BY c.relname COLLATE "C"
