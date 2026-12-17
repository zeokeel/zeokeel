-- 个人 MCP 连接（第 10.14.10 节，ADR-339～342）：员工自己添加的外部 MCP 服务器，只对本人可见可用。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。

CREATE TABLE platform.fed_personal_server (
  id             uuid PRIMARY KEY,
  owner_id       uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  slug           text NOT NULL,                 -- 工具名中的连接短名，添加后不变
  title          text NOT NULL,
  url            text NOT NULL,
  transport      text NOT NULL CHECK (transport IN ('streamable','sse')),
  headers_cipher text,                          -- 请求头（含 Authorization）JSON 的密文
  auth_set       boolean NOT NULL DEFAULT false,
  header_names   text[] NOT NULL DEFAULT '{}',  -- 自定义请求头名称（不含 Authorization）
  enabled        boolean NOT NULL DEFAULT true,
  tools          jsonb NOT NULL DEFAULT '[]',
  tools_at       timestamptz,
  last_error     text,
  created_at     timestamptz NOT NULL,
  updated_at     timestamptz NOT NULL,
  UNIQUE (owner_id, slug)
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.fed_personal_server TO zeokeel_platform_rw;

CREATE TABLE platform.fed_personal_session_off (
  server_id       uuid NOT NULL REFERENCES platform.fed_personal_server(id) ON DELETE CASCADE,
  conversation_id uuid NOT NULL,
  created_at      timestamptz NOT NULL,
  PRIMARY KEY (server_id, conversation_id)
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.fed_personal_session_off TO zeokeel_platform_rw;
