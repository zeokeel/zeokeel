-- 助理调用连接器（agent_connector.go，第 23.5.3 节，ADR-401～404）。

-- name: wechat_conversation_of_user
-- 员工已绑定微信的会话（微信里不能完成第三方授权）。
SELECT conversation_id FROM platform.agent_wechat_binding WHERE user_id = $1 AND status = 'active'

-- name: tasks_waiting_connector
-- 本人正在等某个连接器授权的任务（问题 connect_<名称>）。
SELECT id FROM platform.agent_task
 WHERE user_id = $1 AND state = 'waiting_user' AND waiting_for->>'id' = $2
 ORDER BY created_at

-- name: platform_admins
-- 平台管理员（直接绑定或经用户组），用于"通知管理员开通"。
SELECT DISTINCT u.id FROM platform.users u WHERE u.status = 'active' AND EXISTS (
  SELECT 1 FROM platform.role_binding rb WHERE rb.role = 'platform_admin'
    AND ((rb.subject_type = 'user' AND rb.subject_id = u.id)
      OR (rb.subject_type = 'group' AND rb.subject_id IN (SELECT group_id FROM platform.group_member WHERE user_id = u.id))))

-- name: user_display_name
SELECT coalesce(nullif(display_name, ''), username) FROM platform.users WHERE id = $1

-- name: notify_admin_recent
-- 同一员工同一连接器 24 小时内已经通知过（标题 + 正文里的员工名相同）。
SELECT EXISTS (SELECT 1 FROM platform.notification
 WHERE kind = 'system' AND title = $1 AND body = $2 AND created_at > $3)

-- name: notify_admin_insert
INSERT INTO platform.notification (id, user_id, app_key, kind, title, body, link, read_at, created_at)
VALUES ($1, $2, NULL, 'system', $3, $4, '{"page":"admin_connectors"}'::jsonb, NULL, $5)
