-- 应用运营视图（ADR-291）。$tz 参数为 IANA 时区名，分日按平台时区。

-- name: activity_counts
-- $1 app, $2 7 天前, $3 30 天前, $4 14 天前, $5 system 用户
SELECT count(DISTINCT user_id) FILTER (WHERE at >= $2),
       count(DISTINCT user_id),
       count(DISTINCT user_id) FILTER (WHERE at >= $4 AND at < $2)
FROM platform.call_log
WHERE app_key = $1 AND env = 'prod' AND at >= $3 AND user_id IS NOT NULL AND user_id <> $5 AND channel <> 'workflow';

-- name: activity_daily
-- $1 app, $2 起点, $3 时区, $4 system 用户
SELECT (at AT TIME ZONE $3)::date, count(DISTINCT user_id), count(*)
FROM platform.call_log
WHERE app_key = $1 AND env = 'prod' AND at >= $2 AND user_id IS NOT NULL AND user_id <> $4 AND channel <> 'workflow'
GROUP BY 1;

-- name: assistant_counts
SELECT count(*), count(*) FILTER (WHERE outcome <> 'ok'), count(DISTINCT user_id)
FROM platform.call_log
WHERE app_key = $1 AND env = 'prod' AND at >= $2 AND channel IN ('agent', 'assistant');

-- name: assistant_daily
SELECT (at AT TIME ZONE $3)::date, count(*), count(*) FILTER (WHERE outcome <> 'ok')
FROM platform.call_log
WHERE app_key = $1 AND env = 'prod' AND at >= $2 AND channel IN ('agent', 'assistant')
GROUP BY 1;

-- name: errors_total
SELECT count(*) FROM platform.call_log WHERE app_key = $1 AND env = 'prod' AND at >= $2 AND outcome <> 'ok';

-- name: errors_top
SELECT capability_id, coalesce(error_code, ''), count(*), max(at)
FROM platform.call_log
WHERE app_key = $1 AND env = 'prod' AND at >= $2 AND outcome <> 'ok'
GROUP BY 1, 2
ORDER BY 3 DESC, 4 DESC
LIMIT 10;

-- name: approvals_counts
SELECT count(*), count(*) FILTER (WHERE due_at < $2)
FROM platform.todo
WHERE app_key = $1 AND env = 'prod' AND source = 'approval' AND status = 'open';

-- name: approvals_oldest
SELECT t.title, coalesce(u.display_name, ''), t.created_at, t.due_at, t.ref_id, t.link
FROM platform.todo t LEFT JOIN platform.users u ON u.id = t.user_id
WHERE t.app_key = $1 AND t.env = 'prod' AND t.source = 'approval' AND t.status = 'open'
ORDER BY t.created_at, t.id
LIMIT 5;

-- name: active_users
-- 只统计 active 用户（角色人数）
SELECT id FROM platform.users WHERE id = ANY($1) AND status = 'active';

-- name: role_members
-- 应用角色展开为用户（直接、用户组、部门、含下级部门），{{sys}} 为 app_<key>_sys
SELECT rb.role_id, rb.subject_id FROM {{sys}}.role_binding rb WHERE rb.subject_type = 'user'
UNION
SELECT rb.role_id, gm.user_id FROM {{sys}}.role_binding rb JOIN platform.group_member gm ON gm.group_id = rb.subject_id
 WHERE rb.subject_type = 'group'
UNION
SELECT rb.role_id, ud.user_id FROM {{sys}}.role_binding rb JOIN platform.user_department ud ON ud.dept_id = rb.subject_id
 WHERE rb.subject_type = 'department' AND NOT rb.include_sub_departments
UNION
SELECT rb.role_id, ud.user_id FROM {{sys}}.role_binding rb
  JOIN platform.department_closure dc ON dc.ancestor_id = rb.subject_id
  JOIN platform.user_department ud ON ud.dept_id = dc.descendant_id
 WHERE rb.subject_type = 'department' AND rb.include_sub_departments;

-- name: data_totals
-- 业务表当前记录数：只读统计信息（不扫业务表）
SELECT c.relname::text, GREATEST(coalesce(st.n_live_tup, 0), c.reltuples::bigint, 0)
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_stat_user_tables st ON st.relid = c.oid
WHERE n.nspname = $1 AND c.relkind IN ('r', 'p') AND NOT c.relispartition;

-- name: data_new
-- 新增记录数：应用审计中 create / import 成功行的记录 ID 数，按对象与日
SELECT split_part(capability_id, '.', 2), (at AT TIME ZONE $2)::date, sum(coalesce(cardinality(record_ids), 0))::bigint
FROM {{sys}}.audit
WHERE at >= $1 AND outcome = 'ok' AND (capability_id LIKE '%.create' OR capability_id LIKE '%.import')
GROUP BY 1, 2;
