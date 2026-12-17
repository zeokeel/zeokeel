-- 助理 "总是允许" 规则（第 21.8.5 节，ADR-264～266）：员工对低 / 中风险非删除的应用写操作设置的自动执行规则与命中记录。
CREATE TABLE platform.agent_auto_rule (
  id                  uuid PRIMARY KEY,
  user_id             uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  scope               text NOT NULL CHECK (scope IN ('object','capability')),
  app                 text NOT NULL,
  object              text,
  capability_id       text,
  label               text NOT NULL,
  covers              jsonb NOT NULL DEFAULT '[]',
  created_at          timestamptz NOT NULL,
  expires_at          timestamptz,
  revoked_at          timestamptz,
  last_used_at        timestamptz,
  use_count           bigint NOT NULL DEFAULT 0,
  source_confirmation uuid,
  CONSTRAINT ck_agent_auto_rule_scope CHECK (
    (scope = 'object' AND object IS NOT NULL AND capability_id IS NULL) OR
    (scope = 'capability' AND capability_id IS NOT NULL AND object IS NULL))
);
CREATE UNIQUE INDEX ux_agent_auto_rule_active ON platform.agent_auto_rule
  (user_id, scope, app, coalesce(object, ''), coalesce(capability_id, '')) WHERE revoked_at IS NULL;
CREATE INDEX ix_agent_auto_rule_user ON platform.agent_auto_rule (user_id, created_at DESC);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.agent_auto_rule TO zeokeel_platform_rw;

CREATE TABLE platform.agent_auto_rule_hit (
  id              uuid PRIMARY KEY,
  rule_id         uuid NOT NULL REFERENCES platform.agent_auto_rule(id) ON DELETE CASCADE,
  user_id         uuid NOT NULL,
  task_id         uuid,
  conversation_id uuid,
  capability_id   text NOT NULL,
  title           text NOT NULL,
  at              timestamptz NOT NULL
);
CREATE INDEX ix_agent_auto_rule_hit_rule ON platform.agent_auto_rule_hit (rule_id, at DESC);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.agent_auto_rule_hit TO zeokeel_platform_rw;
