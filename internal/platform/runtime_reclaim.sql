-- 沙盒生命周期：每用户固定 uid、空闲回收、对话删除释放（第 20.2.4 节，ADR-315～318）。

-- name: user_uid
SELECT host_uid FROM platform.runtime_uid WHERE user_id = $1 FOR UPDATE;

-- name: user_uid_read
SELECT host_uid FROM platform.runtime_uid WHERE user_id = $1;

-- name: taken_uids
-- 他人已登记的固定 uid，以及他人仍在使用的存量活跃运行时 uid（升级前分配、尚未迁移的行）。
SELECT host_uid FROM platform.runtime_uid WHERE user_id <> $1
UNION
SELECT host_uid FROM platform.user_runtime
 WHERE state IN ('creating','running','resetting') AND user_id <> $1;

-- name: upsert_uid
INSERT INTO platform.runtime_uid (user_id, host_uid, created_at) VALUES ($1, $2, $3)
ON CONFLICT (user_id) DO UPDATE SET host_uid = EXCLUDED.host_uid;

-- name: candidates
-- 运行中的运行时与「是否有任务正在用它」：排队或执行中的任务（按会话或已绑定的运行时）。
SELECT r.id, r.user_id, r.last_active_at, coalesce(r.release_reason, ''),
       EXISTS (SELECT 1 FROM platform.agent_task t
                WHERE (t.session_id = r.session_id OR t.user_runtime_id = r.id)
                  AND t.state IN ('queued','running')) AS busy,
       r.purpose
  FROM platform.user_runtime r
 WHERE r.state = 'running' AND ($1::uuid IS NULL OR r.user_id = $1)
 ORDER BY r.user_id, r.last_active_at DESC, r.id DESC;

-- name: recheck
SELECT coalesce(r.release_reason, ''),
       EXISTS (SELECT 1 FROM platform.agent_task t
                WHERE (t.session_id = r.session_id OR t.user_runtime_id = r.id)
                  AND t.state IN ('queued','running')) AS busy
  FROM platform.user_runtime r
 WHERE r.id = $1;

-- name: mark_conversation
-- 删除对话：标记该对话各会话仍活跃的运行时待释放（与删除同一事务；任务行随后级联删除）。
UPDATE platform.user_runtime SET release_reason = $2, updated_at = $3
 WHERE state IN ('creating','running','resetting')
   AND session_id IN (SELECT t.session_id FROM platform.agent_task t WHERE t.conversation_id = $1);

-- name: end_reasons
-- 管理端运行时列表的"回收原因"（U15，ADR-366）：每个已停止 / 失败运行时最近一次结束事件。
-- expire / fail 取 detail.reason（ttl、idle、superseded、conversation_deleted、stale）；手动停止为 stopped；强制结束为 killed。
SELECT DISTINCT ON (e.runtime_id) e.runtime_id,
       CASE e.kind
         WHEN 'stop' THEN 'stopped'
         WHEN 'kill' THEN 'killed'
         ELSE coalesce(nullif(e.detail->>'reason', ''), CASE e.kind WHEN 'fail' THEN 'failed' ELSE 'ttl' END)
       END
  FROM platform.user_runtime_event e
 WHERE e.runtime_id = ANY ($1::uuid[]) AND e.kind IN ('stop', 'kill', 'fail', 'expire')
 ORDER BY e.runtime_id, e.at DESC, e.id DESC;
