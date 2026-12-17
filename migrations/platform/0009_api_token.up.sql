-- 开放 API 长期令牌（规格第 4.5.4 节、第 9.9 节；ADR-080）：个人访问令牌（zkp_）与服务账号密钥（zks_）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。

-- 只存 sha256(完整令牌)；令牌只吊销不删除（审计与 "最近使用" 可追溯）。
CREATE TABLE platform.api_token (
  id             uuid PRIMARY KEY,
  kind           text NOT NULL CHECK (kind IN ('personal', 'service')),
  user_id        uuid NOT NULL REFERENCES platform.users(id),   -- 个人：本人；服务：服务客户端的服务用户
  client_id      text REFERENCES platform.oauth_client(id),     -- 只有服务密钥有
  name           text NOT NULL,
  token_hash     text NOT NULL,
  display_prefix text NOT NULL,                                 -- 令牌前 12 个字符，界面显示用
  scopes         text[] NOT NULL,
  expires_at     timestamptz NOT NULL,
  last_used_at   timestamptz,
  last_used_ip   text,
  revoked_at     timestamptz,
  revoked_by     uuid,
  created_by     uuid NOT NULL,
  created_at     timestamptz NOT NULL,
  CHECK ((kind = 'service') = (client_id IS NOT NULL))
);
CREATE INDEX ix_api_token_user ON platform.api_token (user_id, created_at DESC);
CREATE INDEX ix_api_token_client ON platform.api_token (client_id) WHERE client_id IS NOT NULL;
GRANT SELECT, INSERT, UPDATE ON platform.api_token TO zeokeel_platform_rw;
