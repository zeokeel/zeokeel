-- 微信 ClawBot 渠道（第 21.12.5 节，ADR-303～306；迁移 0034）。

-- name: binding_by_id
SELECT id, user_id, status, coalesce(qrcode, ''), coalesce(qr_url, ''), qr_expires_at, qr_refreshes, coalesce(qr_state, ''),
       coalesce(poll_host, ''), coalesce(bot_id, ''), coalesce(wechat_user_id, ''), coalesce(base_url, ''), coalesce(token_cipher, ''),
       sync_buf, coalesce(context_token, ''), context_at, conversation_id, notify, paused_until, coalesce(last_error, ''),
       last_inbound_at, last_outbound_at, coalesce(lease_owner, ''), lease_until, created_at, bound_at
  FROM platform.agent_wechat_binding WHERE id = $1;

-- name: binding_by_id_lock
SELECT id, user_id, status, coalesce(qrcode, ''), coalesce(qr_url, ''), qr_expires_at, qr_refreshes, coalesce(qr_state, ''),
       coalesce(poll_host, ''), coalesce(bot_id, ''), coalesce(wechat_user_id, ''), coalesce(base_url, ''), coalesce(token_cipher, ''),
       sync_buf, coalesce(context_token, ''), context_at, conversation_id, notify, paused_until, coalesce(last_error, ''),
       last_inbound_at, last_outbound_at, coalesce(lease_owner, ''), lease_until, created_at, bound_at
  FROM platform.agent_wechat_binding WHERE id = $1 FOR UPDATE;

-- name: binding_of_user
-- 本人当前绑定：扫码中优先（正在操作），其次已绑定，再次最近一次结束的绑定（显示失效 / 二维码过期提示）。
SELECT id, user_id, status, coalesce(qrcode, ''), coalesce(qr_url, ''), qr_expires_at, qr_refreshes, coalesce(qr_state, ''),
       coalesce(poll_host, ''), coalesce(bot_id, ''), coalesce(wechat_user_id, ''), coalesce(base_url, ''), coalesce(token_cipher, ''),
       sync_buf, coalesce(context_token, ''), context_at, conversation_id, notify, paused_until, coalesce(last_error, ''),
       last_inbound_at, last_outbound_at, coalesce(lease_owner, ''), lease_until, created_at, bound_at
  FROM platform.agent_wechat_binding WHERE user_id = $1
 ORDER BY CASE status WHEN 'pending' THEN 0 WHEN 'active' THEN 1 ELSE 2 END, created_at DESC
 LIMIT 1;

-- name: binding_active_of_user
SELECT id, user_id, status, coalesce(qrcode, ''), coalesce(qr_url, ''), qr_expires_at, qr_refreshes, coalesce(qr_state, ''),
       coalesce(poll_host, ''), coalesce(bot_id, ''), coalesce(wechat_user_id, ''), coalesce(base_url, ''), coalesce(token_cipher, ''),
       sync_buf, coalesce(context_token, ''), context_at, conversation_id, notify, paused_until, coalesce(last_error, ''),
       last_inbound_at, last_outbound_at, coalesce(lease_owner, ''), lease_until, created_at, bound_at
  FROM platform.agent_wechat_binding WHERE user_id = $1 AND status = 'active';

-- name: binding_end_pending
-- 结束本人旧的扫码中绑定（重新获取二维码）。
UPDATE platform.agent_wechat_binding
   SET status = 'unbound', qrcode = NULL, ended_at = $2, updated_at = $2, lease_owner = NULL, lease_until = NULL
 WHERE user_id = $1 AND status = 'pending';

-- name: binding_insert_pending
INSERT INTO platform.agent_wechat_binding (id, user_id, status, qrcode, qr_url, qr_expires_at, qr_state, base_url, created_at, updated_at)
VALUES ($1, $2, 'pending', $3, $4, $5, 'wait', $6, $7, $7);

-- name: binding_qr_refresh
UPDATE platform.agent_wechat_binding
   SET qrcode = $2, qr_url = $3, qr_expires_at = $4, qr_refreshes = qr_refreshes + 1, qr_state = 'wait', poll_host = NULL, updated_at = $5
 WHERE id = $1 AND status = 'pending';

-- name: binding_qr_state
UPDATE platform.agent_wechat_binding SET qr_state = $2, poll_host = coalesce($3, poll_host), updated_at = $4
 WHERE id = $1 AND status = 'pending';

-- name: binding_fail_pending
-- 扫码未完成而结束：last_error = qr_expired | bound_elsewhere。
UPDATE platform.agent_wechat_binding
   SET status = 'unbound', qrcode = NULL, last_error = $2, ended_at = $3, updated_at = $3, lease_owner = NULL, lease_until = NULL
 WHERE id = $1 AND status = 'pending';

-- name: binding_end_active
-- 结束本人已绑定的微信（解除绑定或被新绑定替换）：清除凭据。
UPDATE platform.agent_wechat_binding
   SET status = 'unbound', token_cipher = NULL, context_token = NULL, ended_at = $2, updated_at = $2, lease_owner = NULL, lease_until = NULL
 WHERE user_id = $1 AND status = 'active'
RETURNING id;

-- name: binding_activate
UPDATE platform.agent_wechat_binding
   SET status = 'active', qrcode = NULL, qr_url = NULL, qr_state = NULL, poll_host = NULL,
       bot_id = $2, wechat_user_id = $3, base_url = $4, token_cipher = $5, sync_buf = '', last_error = NULL,
       bound_at = $6, updated_at = $6, conversation_id = $7
 WHERE id = $1 AND status = 'pending';

-- name: binding_last_conversation
-- 最近一次绑定用过的 "微信" 会话（重新绑定沿用，会话仍存在时）。
SELECT b.conversation_id FROM platform.agent_wechat_binding b
  JOIN platform.assistant_conversation c ON c.id = b.conversation_id AND c.user_id = b.user_id
 WHERE b.user_id = $1 AND b.conversation_id IS NOT NULL
 ORDER BY b.created_at DESC LIMIT 1;

-- name: binding_set_notify
UPDATE platform.agent_wechat_binding SET notify = $2, updated_at = $3 WHERE user_id = $1 AND status = 'active'
RETURNING id;

-- name: binding_save_cursor
UPDATE platform.agent_wechat_binding SET sync_buf = $2, last_error = NULL, paused_until = NULL, updated_at = $3
 WHERE id = $1 AND status = 'active';

-- name: binding_set_error
UPDATE platform.agent_wechat_binding SET last_error = $2, updated_at = $3 WHERE id = $1;

-- name: binding_pause
UPDATE platform.agent_wechat_binding SET paused_until = $2, last_error = 'session_expired', updated_at = $3
 WHERE id = $1 AND status = 'active';

-- name: binding_expire
UPDATE platform.agent_wechat_binding
   SET status = 'expired', token_cipher = NULL, context_token = NULL, last_error = 'session_expired', paused_until = NULL,
       ended_at = $2, updated_at = $2, lease_owner = NULL, lease_until = NULL
 WHERE id = $1 AND status = 'active';

-- name: binding_context
UPDATE platform.agent_wechat_binding
   SET context_token = CASE WHEN $2 = '' THEN context_token ELSE $2 END, context_at = CASE WHEN $2 = '' THEN context_at ELSE $3 END,
       last_inbound_at = $3, updated_at = $3
 WHERE id = $1;

-- name: binding_set_conversation
UPDATE platform.agent_wechat_binding SET conversation_id = $2, updated_at = $3 WHERE id = $1;

-- name: binding_claim
-- 认领（或续约）扫码中 / 已绑定的绑定：未被占用、租约已过期或本实例持有的。
UPDATE platform.agent_wechat_binding SET lease_owner = $1, lease_until = $2
 WHERE id IN (SELECT id FROM platform.agent_wechat_binding
               WHERE status IN ('pending','active') AND (lease_owner IS NULL OR lease_owner = $1 OR lease_until IS NULL OR lease_until < $3)
               ORDER BY created_at
               FOR UPDATE SKIP LOCKED
               LIMIT $4)
RETURNING id;

-- name: binding_release_all
UPDATE platform.agent_wechat_binding SET lease_owner = NULL, lease_until = NULL WHERE lease_owner = $1;

-- name: binding_counts
SELECT count(*) FILTER (WHERE status = 'active'),
       count(*) FILTER (WHERE status = 'pending' AND (qr_expires_at IS NULL OR qr_expires_at > $1)),
       count(*) FILTER (WHERE (status = 'active' AND last_error IS NOT NULL)
                           OR (status = 'expired' AND NOT EXISTS (
                                SELECT 1 FROM platform.agent_wechat_binding b2
                                 WHERE b2.user_id = agent_wechat_binding.user_id AND b2.status = 'active')))
  FROM platform.agent_wechat_binding;

-- name: user_live
-- 员工是否仍在职（status = active）。
SELECT status = 'active' FROM platform.users WHERE id = $1;

-- name: inbound_insert
INSERT INTO platform.agent_wechat_inbound (binding_id, msg_key, received_at) VALUES ($1, $2, $3)
ON CONFLICT DO NOTHING;

-- name: inbound_set_task
UPDATE platform.agent_wechat_inbound SET task_id = $3 WHERE binding_id = $1 AND msg_key = $2;

-- name: conversation_exists
SELECT EXISTS (SELECT 1 FROM platform.assistant_conversation WHERE id = $1 AND user_id = $2 AND kind = 'personal');

-- name: conversation_insert
INSERT INTO platform.assistant_conversation (id, app, user_id, title, clarify_rounds, created_at, updated_at, kind)
VALUES ($1, NULL, $2, $3, 0, $4, $4, 'personal');

-- name: waiting_question
-- 该会话里等员工回答的追问（非命令审批、未过期），最新的一个。
SELECT id FROM platform.agent_task
 WHERE conversation_id = $1 AND user_id = $2 AND state = 'waiting_user'
   AND waiting_for->>'id' NOT LIKE $3 AND (waiting_for->>'expiresAt')::timestamptz > $4
 ORDER BY updated_at DESC LIMIT 1;

-- name: outbox_insert
INSERT INTO platform.agent_wechat_outbox (id, binding_id, user_id, dedup_key, kind, text, task_id, status, next_at, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, 'pending', $8, $8)
ON CONFLICT (dedup_key) DO NOTHING;

-- name: outbox_insert_part
-- 分条回复的一条：created_at 决定送达顺序（$9），立即可发（$8）。
INSERT INTO platform.agent_wechat_outbox (id, binding_id, user_id, dedup_key, kind, text, task_id, status, next_at, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, 'pending', $8, $9)
ON CONFLICT (dedup_key) DO NOTHING;

-- name: outbox_due
-- 到期待发的消息（与绑定一起锁定，多实例互斥）。
SELECT o.id, o.attempts, o.text, o.binding_id, b.status, coalesce(b.base_url, ''), coalesce(b.token_cipher, ''),
       coalesce(b.wechat_user_id, ''), coalesce(b.context_token, ''), b.context_at, o.task_id
  FROM platform.agent_wechat_outbox o
  JOIN platform.agent_wechat_binding b ON b.id = o.binding_id
 WHERE o.status = 'pending' AND o.next_at <= $1
   -- 同一任务的分条回复按顺序送达：更早的一条还在退避重试时，后面的先不发（ADR-322）
   AND NOT EXISTS (SELECT 1 FROM platform.agent_wechat_outbox p
                    WHERE o.task_id IS NOT NULL AND p.task_id = o.task_id AND p.binding_id = o.binding_id
                      AND p.status = 'pending' AND p.next_at > $1 AND p.created_at < o.created_at)
 ORDER BY o.created_at, o.id
 FOR UPDATE OF o SKIP LOCKED
 LIMIT $2;

-- name: outbox_sent
UPDATE platform.agent_wechat_outbox SET status = 'sent', attempts = attempts + 1, sent_at = $2, error = NULL WHERE id = $1;

-- name: outbox_retry
UPDATE platform.agent_wechat_outbox SET attempts = attempts + 1, next_at = $2, error = $3 WHERE id = $1;

-- name: outbox_end
UPDATE platform.agent_wechat_outbox SET status = $2, attempts = attempts + $4, error = $3 WHERE id = $1;

-- name: outbox_drop_all
-- 渠道关闭：丢弃全部待发消息。
UPDATE platform.agent_wechat_outbox SET status = 'dropped', error = 'channel_disabled' WHERE status = 'pending';

-- name: outbox_drop_binding
UPDATE platform.agent_wechat_outbox SET status = 'dropped', error = 'unbound' WHERE binding_id = $1 AND status = 'pending';

-- name: binding_outbound_at
UPDATE platform.agent_wechat_binding SET last_outbound_at = $2 WHERE id = $1;

-- name: binding_last_undelivered
-- 最近一条因缺少会话凭据未送达的提醒（显示 "需要你先在微信里发一条消息"）。
SELECT EXISTS (SELECT 1 FROM platform.agent_wechat_outbox
                WHERE binding_id = $1 AND status = 'failed' AND error = 'no_context' AND created_at > coalesce($2, '-infinity'::timestamptz));

-- name: cleanup
WITH a AS (DELETE FROM platform.agent_wechat_inbound WHERE received_at < $1),
     b AS (DELETE FROM platform.agent_wechat_outbox WHERE status <> 'pending' AND created_at < $1)
SELECT 1;

-- name: outbox_claim
-- 认领本轮要发的消息：把 next_at 推到发送租约之后再提交，发送在事务外进行（ADR-321）；进程中断时租约过后重发（client_id 不变）。
UPDATE platform.agent_wechat_outbox SET next_at = $2 WHERE id = ANY($1) AND status = 'pending';

-- name: outbox_release
-- 本轮来不及发（超过时长上限 / 停机）的消息放回队列。
UPDATE platform.agent_wechat_outbox SET next_at = $2 WHERE id = ANY($1) AND status = 'pending';

-- name: binding_inbound_fail
-- 记一次入站消息处理失败；换了一条消息就重新计数。返回当前次数。
UPDATE platform.agent_wechat_binding
   SET inbound_fail_count = CASE WHEN inbound_fail_key = $2 THEN inbound_fail_count + 1 ELSE 1 END,
       inbound_fail_key = $2
 WHERE id = $1
RETURNING inbound_fail_count;

-- name: binding_inbound_ok
UPDATE platform.agent_wechat_binding SET inbound_fail_key = NULL, inbound_fail_count = 0
 WHERE id = $1 AND inbound_fail_key IS NOT NULL;
