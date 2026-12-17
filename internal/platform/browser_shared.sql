-- 浏览器连接多实例共享（ADR-294）：连接码、在线状态、待确认与动作中继。

-- name: pairing_drop_user
DELETE FROM platform.browser_pairing WHERE user_id = $1;

-- name: pairing_save
INSERT INTO platform.browser_pairing (code_hash, user_id, created_at, expires_at)
VALUES ($1, $2, now(), $3);

-- name: pairing_take
DELETE FROM platform.browser_pairing WHERE code_hash = $1 RETURNING user_id, expires_at;

-- name: pairing_clear
DELETE FROM platform.browser_pairing;

-- name: presence_clear_instance
DELETE FROM platform.browser_presence WHERE instance_id = $1;

-- name: presence_insert
INSERT INTO platform.browser_presence (session_id, user_id, device_id, device_name, browser, ext_version, instance_id, connected_at, heartbeat_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (session_id) DO UPDATE SET user_id = excluded.user_id, device_id = excluded.device_id,
  device_name = excluded.device_name, browser = excluded.browser, ext_version = excluded.ext_version,
  instance_id = excluded.instance_id, connected_at = excluded.connected_at, heartbeat_at = excluded.heartbeat_at;

-- name: presence_list
-- $1 为零值 uuid 时返回全员；$2 是心跳下限（更早视为离线）。
SELECT session_id, user_id, device_id, device_name, browser, ext_version, instance_id, connected_at
FROM platform.browser_presence
WHERE ($1 = '00000000-0000-0000-0000-000000000000'::uuid OR user_id = $1) AND heartbeat_at > $2
ORDER BY connected_at DESC, session_id;

-- name: confirmation_insert
INSERT INTO platform.browser_confirmation (id, user_id, kind, detail, status, created_at, expires_at)
VALUES ($1, $2, $3, $4, 'pending', $5, $6);

-- name: confirmation_pending
SELECT id, kind, detail, created_at, expires_at FROM platform.browser_confirmation
WHERE user_id = $1 AND status = 'pending' AND expires_at > $2
ORDER BY created_at, id;

-- name: confirmation_state
SELECT status, expires_at FROM platform.browser_confirmation WHERE id = $1;

-- name: confirmation_lock
SELECT status, expires_at FROM platform.browser_confirmation WHERE id = $1 AND user_id = $2 FOR UPDATE;

-- name: confirmation_set
UPDATE platform.browser_confirmation SET status = $2, decided_at = $3 WHERE id = $1 AND status = 'pending';

-- name: relay_insert
INSERT INTO platform.browser_relay (id, instance_id, session_id, user_id, kind, request, status, created_at, deadline_at)
VALUES ($1, $2, $3, $4, $5, $6, 'pending', now(), $7);

-- name: relay_claim
UPDATE platform.browser_relay r SET status = 'running'
FROM (SELECT id FROM platform.browser_relay WHERE instance_id = $1 AND status = 'pending' AND deadline_at > now()
      ORDER BY created_at LIMIT 20 FOR UPDATE SKIP LOCKED) p
WHERE r.id = p.id
RETURNING r.id, r.session_id, r.user_id, r.kind, r.request, r.deadline_at;

-- name: relay_finish
UPDATE platform.browser_relay SET status = 'done', result = $2, finished_at = now() WHERE id = $1;

-- name: relay_result
SELECT status, result FROM platform.browser_relay WHERE id = $1;

-- name: purge_relay
DELETE FROM platform.browser_relay WHERE created_at < now() - interval '10 minutes';

-- name: purge_confirmation
DELETE FROM platform.browser_confirmation WHERE expires_at < now() - interval '10 minutes';

-- name: purge_presence
DELETE FROM platform.browser_presence WHERE heartbeat_at < now() - interval '10 minutes';

-- name: purge_pairing
DELETE FROM platform.browser_pairing WHERE expires_at < now();
