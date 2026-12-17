-- 助理人设与记忆（第 21.14 节，ADR-256～259）。
-- agent_profile：一人一行，没有行 = 全部取组织默认（默认名字、默认守则模板，设置键 agent.persona_default）。
CREATE TABLE platform.agent_profile (
  user_id        uuid PRIMARY KEY REFERENCES platform.users(id) ON DELETE CASCADE,
  name           text NOT NULL DEFAULT '' CHECK (char_length(name) <= 32),
  avatar         text NOT NULL DEFAULT '' CHECK (octet_length(avatar) <= 180000),
  guidelines     text NOT NULL DEFAULT '' CHECK (char_length(guidelines) <= 4000),
  guidelines_set boolean NOT NULL DEFAULT false,
  memory_enabled boolean NOT NULL DEFAULT true,
  created_at     timestamptz NOT NULL,
  updated_at     timestamptz NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.agent_profile TO zeokeel_platform_rw;

-- agent_memory：长期记忆（fact / preference）与每日工作日志（daily）；只属于 user_id 本人。
CREATE TABLE platform.agent_memory (
  id            uuid PRIMARY KEY,
  user_id       uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  kind          text NOT NULL CHECK (kind IN ('fact','preference','daily')),
  day           date,
  content       text NOT NULL CHECK (char_length(content) BETWEEN 1 AND 4000),
  source        text NOT NULL CHECK (source IN ('user','conversation','external')),
  source_detail text NOT NULL DEFAULT '',
  task_id       uuid,
  tokens        tsvector NOT NULL,
  created_at    timestamptz NOT NULL,
  updated_at    timestamptz NOT NULL,
  CONSTRAINT ck_agent_memory_day CHECK ((kind = 'daily') = (day IS NOT NULL))
);
CREATE UNIQUE INDEX ux_agent_memory_daily ON platform.agent_memory (user_id, day) WHERE kind = 'daily';
CREATE INDEX ix_agent_memory_tokens ON platform.agent_memory USING gin (tokens);
CREATE INDEX ix_agent_memory_user ON platform.agent_memory (user_id, kind, updated_at DESC);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.agent_memory TO zeokeel_platform_rw;
