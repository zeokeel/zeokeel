-- 0019：浏览器插件长期配对设备（第 20.6.5 节，ADR-191）。
-- 设备令牌只存 SHA-256；revoked_at 非空即失效；连续 90 天未连接（last_seen_at）由查询判定失效。
CREATE TABLE platform.browser_device (
  id           uuid PRIMARY KEY,
  user_id      uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  name         text NOT NULL,
  browser      text NOT NULL CHECK (browser IN ('chrome', 'edge')),
  ext_version  text NOT NULL DEFAULT '',
  token_hash   bytea NOT NULL,
  created_at   timestamptz NOT NULL,
  last_seen_at timestamptz,
  revoked_at   timestamptz,
  revoked_by   uuid REFERENCES platform.users(id) ON DELETE SET NULL
);
CREATE UNIQUE INDEX ux_browser_device_token ON platform.browser_device (token_hash);
CREATE INDEX ix_browser_device_user ON platform.browser_device (user_id, created_at DESC) WHERE revoked_at IS NULL;

GRANT SELECT, INSERT, UPDATE, DELETE ON platform.browser_device TO zeokeel_platform_rw;
