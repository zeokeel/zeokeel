-- 第三方 MCP 联邦与 OpenAPI 转能力（规格第 10.14.8 节）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；授权规则同 0001。本文件发布后只增不改（第 15.4 节）。

CREATE TABLE platform.fed_server (
  id            uuid PRIMARY KEY,
  prefix        text NOT NULL UNIQUE,
  kind          text NOT NULL CHECK (kind IN ('mcp','openapi')),
  title         text NOT NULL,
  url           text NOT NULL,
  base_url      text,
  auth          jsonb NOT NULL,
  client_secret text,
  status        text NOT NULL CHECK (status IN ('active','disabled')),
  synced_at     timestamptz,
  created_by    uuid NOT NULL,
  created_at    timestamptz NOT NULL,
  updated_at    timestamptz NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.fed_server TO zeokeel_platform_rw;

CREATE TABLE platform.fed_tool (
  server_id      uuid NOT NULL REFERENCES platform.fed_server(id) ON DELETE CASCADE,
  name           text NOT NULL,
  tool_key       text NOT NULL,
  status         text NOT NULL CHECK (status IN ('pending','enabled','disabled')),
  current_def    jsonb NOT NULL,
  current_hash   text NOT NULL,
  approved_def   jsonb,
  approved_hash  text,
  approved_by    uuid,
  approved_at    timestamptz,
  unsupported    text,
  removed        boolean NOT NULL DEFAULT false,
  updated_at     timestamptz NOT NULL,
  PRIMARY KEY (server_id, name),
  UNIQUE (server_id, tool_key)
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.fed_tool TO zeokeel_platform_rw;

CREATE TABLE platform.fed_credential (
  server_id      uuid NOT NULL REFERENCES platform.fed_server(id) ON DELETE CASCADE,
  user_id        uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  access_token   text NOT NULL,
  refresh_token  text,
  expires_at     timestamptz,
  created_at     timestamptz NOT NULL,
  updated_at     timestamptz NOT NULL,
  PRIMARY KEY (server_id, user_id)
);
CREATE INDEX ix_fed_credential_user ON platform.fed_credential (user_id);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.fed_credential TO zeokeel_platform_rw;

CREATE TABLE platform.fed_oauth_state (
  state_hash     text PRIMARY KEY,
  server_id      uuid NOT NULL REFERENCES platform.fed_server(id) ON DELETE CASCADE,
  user_id        uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  code_verifier  text NOT NULL,
  expires_at     timestamptz NOT NULL
);
CREATE INDEX ix_fed_oauth_state_expires ON platform.fed_oauth_state (expires_at);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.fed_oauth_state TO zeokeel_platform_rw;
