-- "总是允许" 规则（第 21.8.5 节，ADR-264～266；迁移 0024）。

-- name: auto_rule_active
-- 本人生效中的规则（未撤销、未过期）；新的在前。
SELECT id, scope, app, coalesce(object, ''), coalesce(capability_id, ''), label, expires_at
  FROM platform.agent_auto_rule
 WHERE user_id = $1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > $2)
 ORDER BY created_at DESC, id DESC;

-- name: auto_rule_upsert
-- 同一员工同一范围只有一条未撤销规则：已有时延长有效期并刷新标签。返回 id、创建时间、是否新建。
INSERT INTO platform.agent_auto_rule
       (id, user_id, scope, app, object, capability_id, label, covers, created_at, expires_at, source_confirmation)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
ON CONFLICT (user_id, scope, app, coalesce(object, ''), coalesce(capability_id, '')) WHERE revoked_at IS NULL
DO UPDATE SET expires_at = EXCLUDED.expires_at, label = EXCLUDED.label, covers = EXCLUDED.covers,
              source_confirmation = EXCLUDED.source_confirmation
RETURNING id, created_at, (xmax = 0);

-- name: auto_rule_list
-- 本人未撤销的规则（含已过期），新的在前。
SELECT id, scope, label, covers, created_at, expires_at, last_used_at, use_count
  FROM platform.agent_auto_rule
 WHERE user_id = $1 AND revoked_at IS NULL
 ORDER BY created_at DESC, id DESC
 LIMIT $2;

-- name: auto_rule_lock
SELECT user_id, revoked_at, label
  FROM platform.agent_auto_rule
 WHERE id = $1
   FOR UPDATE;

-- name: auto_rule_revoke
UPDATE platform.agent_auto_rule SET revoked_at = $2 WHERE id = $1 AND revoked_at IS NULL;

-- name: auto_rule_touch
UPDATE platform.agent_auto_rule SET use_count = use_count + 1, last_used_at = $2 WHERE id = $1;

-- name: auto_rule_hit_insert
INSERT INTO platform.agent_auto_rule_hit (id, rule_id, user_id, task_id, conversation_id, capability_id, title, at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: auto_rule_hits
SELECT h.at, h.title, h.capability_id, h.task_id, h.conversation_id
  FROM platform.agent_auto_rule_hit h
 WHERE h.rule_id = $1 AND h.user_id = $2
 ORDER BY h.at DESC, h.id DESC
 LIMIT $3;

-- name: auto_rule_counts
-- 全员生效中的规则数与人数（管理员只看数量）。
SELECT count(*), count(DISTINCT user_id)
  FROM platform.agent_auto_rule
 WHERE revoked_at IS NULL AND (expires_at IS NULL OR expires_at > $1);

-- name: auto_rule_confirmation
-- 确认卡对应的待确认记录（只认本人的 Agent 通道确认）。
SELECT user_id, channel, capability_id, status
  FROM platform.pending_confirmation
 WHERE id = $1;

-- name: auto_rule_app_name
SELECT name FROM platform.app WHERE key = $1 AND deleted_at IS NULL;

-- name: auto_rule_lock_ro
SELECT user_id, revoked_at, label
  FROM platform.agent_auto_rule
 WHERE id = $1;
