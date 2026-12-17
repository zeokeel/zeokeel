-- 0031：浏览器连接多实例共享（ADR-294）与应用运营视图索引（ADR-291）。

-- 连接码：只存码的 SHA-256；每个用户只保留最新一个；兑换即删除。
CREATE TABLE platform.browser_pairing (
  code_hash  bytea PRIMARY KEY,
  user_id    uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  created_at timestamptz NOT NULL,
  expires_at timestamptz NOT NULL
);
CREATE UNIQUE INDEX ux_browser_pairing_user ON platform.browser_pairing (user_id);

-- 在线状态：一条在线插件连接一行；承接实例每 30 秒刷新心跳，超过 90 秒未刷新视为离线。
CREATE TABLE platform.browser_presence (
  session_id   text PRIMARY KEY,
  user_id      uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  device_id    uuid,
  device_name  text NOT NULL DEFAULT '',
  browser      text NOT NULL DEFAULT '',
  ext_version  text NOT NULL DEFAULT '',
  instance_id  text NOT NULL,
  connected_at timestamptz NOT NULL,
  heartbeat_at timestamptz NOT NULL
);
CREATE INDEX ix_browser_presence_user ON platform.browser_presence (user_id, connected_at DESC);
CREATE INDEX ix_browser_presence_instance ON platform.browser_presence (instance_id);

-- 待确认：域级授权（临时会话）与逐次网络请求确认；等待方轮询 status。
CREATE TABLE platform.browser_confirmation (
  id          text PRIMARY KEY,
  user_id     uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  kind        text NOT NULL,
  detail      jsonb NOT NULL,
  status      text NOT NULL CHECK (status IN ('pending', 'allowed', 'denied', 'expired')),
  created_at  timestamptz NOT NULL,
  expires_at  timestamptz NOT NULL,
  decided_at  timestamptz
);
CREATE INDEX ix_browser_confirmation_user ON platform.browser_confirmation (user_id, created_at) WHERE status = 'pending';

-- 跨实例动作中继：请求实例写入，承接实例领取执行并回写结果。
CREATE TABLE platform.browser_relay (
  id           uuid PRIMARY KEY,
  instance_id  text NOT NULL,
  session_id   text NOT NULL,
  user_id      uuid NOT NULL,
  kind         text NOT NULL CHECK (kind IN ('tabs', 'open', 'evaluate', 'stop_user', 'disconnect_device')),
  request      jsonb NOT NULL,
  status       text NOT NULL CHECK (status IN ('pending', 'running', 'done')),
  result       jsonb,
  created_at   timestamptz NOT NULL,
  deadline_at  timestamptz NOT NULL,
  finished_at  timestamptz
);
CREATE INDEX ix_browser_relay_pending ON platform.browser_relay (instance_id, created_at) WHERE status = 'pending';

GRANT SELECT, INSERT, UPDATE, DELETE ON platform.browser_pairing, platform.browser_presence,
  platform.browser_confirmation, platform.browser_relay TO zeokeel_platform_rw;

-- 应用运营视图按应用读调用日志（ADR-291）。
CREATE INDEX ix_call_log_app ON platform.call_log (app_key, at) WHERE app_key IS NOT NULL;
