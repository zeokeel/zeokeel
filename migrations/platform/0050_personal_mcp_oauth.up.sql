-- 自定义连接（个人 MCP）的浏览器登录授权（第 23.5.6.1 节，ADR-377～380）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。

ALTER TABLE platform.fed_personal_server
  ADD COLUMN auth_kind           text NOT NULL DEFAULT 'static' CHECK (auth_kind IN ('static','oauth')),
  ADD COLUMN oauth_config        jsonb,                         -- 发现结果与 Client ID（不含机密）
  ADD COLUMN oauth_client_secret text,                          -- 应用密钥密文（动态注册或员工填写，可空）
  ADD COLUMN oauth_access        text,                          -- 访问令牌密文
  ADD COLUMN oauth_refresh       text,                          -- 刷新令牌密文
  ADD COLUMN oauth_expires_at    timestamptz,
  ADD COLUMN oauth_expired       boolean NOT NULL DEFAULT false; -- 需要重新授权

-- 授权流程：授权成功后才创建连接（不留半成品，ADR-379）；state 只存 SHA-256。
CREATE TABLE platform.fed_personal_oauth_flow (
  id               uuid PRIMARY KEY,
  owner_id         uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  server_id        uuid REFERENCES platform.fed_personal_server(id) ON DELETE CASCADE, -- 重新授权时为原连接
  state_hash       text NOT NULL UNIQUE,
  code_verifier    text NOT NULL,              -- PKCE verifier 密文
  draft            jsonb NOT NULL,             -- {title, url, transport, oauth}（不含机密）
  draft_cipher     text,                       -- {headers, clientSecret} 密文
  status           text NOT NULL DEFAULT 'waiting' CHECK (status IN ('waiting','done','failed')),
  result_server_id uuid REFERENCES platform.fed_personal_server(id) ON DELETE SET NULL,
  error            text,
  created_at       timestamptz NOT NULL,
  expires_at       timestamptz NOT NULL
);
CREATE INDEX ix_fed_personal_oauth_flow_owner ON platform.fed_personal_oauth_flow (owner_id, created_at);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.fed_personal_oauth_flow TO zeokeel_platform_rw;
