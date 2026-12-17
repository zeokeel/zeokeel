-- 批量确认（第 23.5.4.1 节，ADR-387、388）。

-- name: batch_insert
INSERT INTO platform.pending_confirmation
  (id, user_id, client_id, scopes, channel, capability_id, args, args_hash, snapshot_no, preview, risk, status, requires_reauth,
   created_at, expires_at, env, allowed_caps, agent_origin, kind, decided_via, decided_at)
VALUES ($1, $2, $3, '{}', 'agent', $4, $5, $6, NULL, $7, 'medium', $8, false, $9, $10, 'prod', NULL, $11, 'batch', $12, $13);

-- name: conversation_batch_rules
SELECT batch_rules FROM platform.assistant_conversation WHERE id = $1 AND user_id = $2;

-- name: conversation_batch_rules_set
UPDATE platform.assistant_conversation SET batch_rules = $3::jsonb WHERE id = $1 AND user_id = $2;

-- name: conversation_batch_rules_lock
SELECT batch_rules FROM platform.assistant_conversation WHERE id = $1 AND user_id = $2 FOR UPDATE;

-- name: batch_results_lock
SELECT item_results FROM platform.pending_confirmation WHERE id = $1 FOR UPDATE;

-- name: batch_results_set
UPDATE platform.pending_confirmation SET item_results = $2::jsonb, progress_at = $3 WHERE id = $1;

-- name: batch_finish
-- 逐项执行结束：approved → executed / failed。
UPDATE platform.pending_confirmation SET status = $2, result = $3::jsonb, agent_result = $4::jsonb, progress_at = $5
 WHERE id = $1 AND status = 'approved';

-- name: batch_retry
-- 重试失败的：已结束的批量确认回到 approved（只有一个请求能成功）。
UPDATE platform.pending_confirmation SET status = 'approved', progress_at = $2
 WHERE id = $1 AND kind = 'batch' AND status IN ('executed', 'failed');

-- name: mark_decided
-- 决定（第 10.6.3 节第 4.1 步）：只有仍为 pending 且未过期的确认能被决定；记录决定来源。
UPDATE platform.pending_confirmation SET status = $2, decided_at = $3, decided_via = $4
 WHERE id = $1 AND status = 'pending' AND expires_at > $3;
