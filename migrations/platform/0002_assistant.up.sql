-- AI 配置助手的会话与消息（规格第 4.5.8 节、第 14.5 节）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；授权规则同 0001。本文件发布后只增不改（第 15.4 节）。
-- 每日 token 用量复用 platform.quota_usage（kind = assistant_tokens），不另建表。

-- 4.5.8 AI 助手 --------------------------------------------------------------

CREATE TABLE platform.assistant_conversation (
  id              uuid PRIMARY KEY,
  app             text NOT NULL,
  user_id         uuid NOT NULL REFERENCES platform.users(id),
  title           text NOT NULL,
  clarify_rounds  int NOT NULL DEFAULT 0,
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL
);
CREATE INDEX ix_assistant_conversation_user ON platform.assistant_conversation (user_id, app, updated_at DESC);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.assistant_conversation TO zeokeel_platform_rw;

CREATE TABLE platform.assistant_message (
  conversation_id  uuid NOT NULL REFERENCES platform.assistant_conversation(id) ON DELETE CASCADE,
  seq              int NOT NULL,
  role             text NOT NULL,
  content          jsonb NOT NULL,
  idempotency_key  text,
  result           jsonb,
  created_at       timestamptz NOT NULL,
  PRIMARY KEY (conversation_id, seq)
);
CREATE UNIQUE INDEX ux_assistant_message_idem ON platform.assistant_message (conversation_id, idempotency_key)
  WHERE idempotency_key IS NOT NULL;
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.assistant_message TO zeokeel_platform_rw;
