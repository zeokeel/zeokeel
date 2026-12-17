-- 微信 ClawBot 渠道（第 21.12.5 节，ADR-303～306）：员工绑定、入站去重、出站队列。
CREATE TABLE platform.agent_wechat_binding (
  id               uuid PRIMARY KEY,
  user_id          uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  status           text NOT NULL CHECK (status IN ('pending','active','expired','unbound')),
  qrcode           text,
  qr_url           text,
  qr_expires_at    timestamptz,
  qr_refreshes     int NOT NULL DEFAULT 0,
  qr_state         text,
  poll_host        text,
  bot_id           text,
  wechat_user_id   text,
  base_url         text,
  token_cipher     text,
  sync_buf         text NOT NULL DEFAULT '',
  context_token    text,
  context_at       timestamptz,
  conversation_id  uuid,
  notify           boolean NOT NULL DEFAULT true,
  paused_until     timestamptz,
  last_error       text,
  last_inbound_at  timestamptz,
  last_outbound_at timestamptz,
  lease_owner      text,
  lease_until      timestamptz,
  created_at       timestamptz NOT NULL,
  updated_at       timestamptz NOT NULL,
  bound_at         timestamptz,
  ended_at         timestamptz
);
-- 每位员工至多一个扫码中、一个已绑定（新绑定确认后才替换旧绑定）
CREATE UNIQUE INDEX ux_agent_wechat_binding_pending ON platform.agent_wechat_binding (user_id) WHERE status = 'pending';
CREATE UNIQUE INDEX ux_agent_wechat_binding_active ON platform.agent_wechat_binding (user_id) WHERE status = 'active';
CREATE INDEX ix_agent_wechat_binding_live ON platform.agent_wechat_binding (status, lease_until) WHERE status IN ('pending','active');
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.agent_wechat_binding TO zeokeel_platform_rw;

CREATE TABLE platform.agent_wechat_inbound (
  binding_id  uuid NOT NULL REFERENCES platform.agent_wechat_binding(id) ON DELETE CASCADE,
  msg_key     text NOT NULL,
  received_at timestamptz NOT NULL,
  task_id     uuid,
  PRIMARY KEY (binding_id, msg_key)
);
CREATE INDEX ix_agent_wechat_inbound_at ON platform.agent_wechat_inbound (received_at);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.agent_wechat_inbound TO zeokeel_platform_rw;

CREATE TABLE platform.agent_wechat_outbox (
  id         uuid PRIMARY KEY,
  binding_id uuid NOT NULL REFERENCES platform.agent_wechat_binding(id) ON DELETE CASCADE,
  user_id    uuid NOT NULL,
  dedup_key  text NOT NULL UNIQUE,
  kind       text NOT NULL CHECK (kind IN ('reply','notice','system')),
  text       text NOT NULL,
  task_id    uuid,
  status     text NOT NULL CHECK (status IN ('pending','sent','failed','dropped')),
  attempts   int NOT NULL DEFAULT 0,
  next_at    timestamptz NOT NULL,
  error      text,
  created_at timestamptz NOT NULL,
  sent_at    timestamptz
);
CREATE INDEX ix_agent_wechat_outbox_due ON platform.agent_wechat_outbox (next_at) WHERE status = 'pending';
CREATE INDEX ix_agent_wechat_outbox_binding ON platform.agent_wechat_outbox (binding_id, created_at DESC);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.agent_wechat_outbox TO zeokeel_platform_rw;
