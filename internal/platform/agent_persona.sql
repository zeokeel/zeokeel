-- 助理人设（platform.agent.profile.*、platform.agent.admin.persona.*，第 21.14 节，ADR-256）。

-- name: agent_profile_get
SELECT name, avatar, guidelines, guidelines_set, memory_enabled, memory_auto
  FROM platform.agent_profile
 WHERE user_id = $1;

-- name: agent_profile_upsert
-- 首次修改时建行；未给出的项保持原值（新行取默认值）。$8 = memory_auto（ADR-345）。
INSERT INTO platform.agent_profile AS p (user_id, name, avatar, guidelines, guidelines_set, memory_enabled, memory_auto, created_at, updated_at)
VALUES ($1, coalesce($2, ''), coalesce($3, ''), coalesce($4, ''), coalesce($5, false), coalesce($6, true), coalesce($8, true), $7, $7)
ON CONFLICT (user_id) DO UPDATE SET
       name           = coalesce($2, p.name),
       avatar         = coalesce($3, p.avatar),
       guidelines     = coalesce($4, p.guidelines),
       guidelines_set = coalesce($5, p.guidelines_set),
       memory_enabled = coalesce($6, p.memory_enabled),
       memory_auto    = coalesce($8, p.memory_auto),
       updated_at     = $7;

-- name: agent_memory_stats
-- 管理员统计（ADR-259：只有数量）：有记忆的员工数、长期 / 日志条数、关闭记忆的员工数。
SELECT (SELECT count(DISTINCT user_id) FROM platform.agent_memory),
       (SELECT count(*) FROM platform.agent_memory WHERE kind <> 'daily'),
       (SELECT count(*) FROM platform.agent_memory WHERE kind = 'daily'),
       (SELECT count(*) FROM platform.agent_profile WHERE NOT memory_enabled);
