-- 0067：GrantToken 接线、助理行为元数据与离职清理（第 20.4.5、21.17 节，ADR-476）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。

-- grant_jti：员工指令任务（origin = user_directive）创建时签发的授权令牌；令牌删除时置空。
-- 升级前已有的任务为 NULL（行为不变：按 origin 判定确认）。
ALTER TABLE platform.agent_task ADD COLUMN IF NOT EXISTS grant_jti uuid
  REFERENCES platform.agent_grant_token(jti) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS ix_grant_token_user ON platform.agent_grant_token (user_id, issued_at DESC);

-- agent_activity：助理行为审计，只记元数据（规则见 21.17.2，禁止正文）。按月分区（第 15.10 节），
-- 先建默认分区（与 sandbox_egress 一致）；保留 agent.activity_retention_days（默认 180 天），由维护任务删除。
CREATE SEQUENCE IF NOT EXISTS platform.agent_activity_id_seq;
CREATE TABLE platform.agent_activity (
  id       bigint NOT NULL DEFAULT nextval('platform.agent_activity_id_seq'),
  at       timestamptz NOT NULL,
  user_id  uuid NOT NULL,
  task_id  uuid,
  kind     text NOT NULL CHECK (kind IN ('task','tool','sandbox_exec','browser','file','mail','im','approval','rule','memory','profile','computer')),
  action   text NOT NULL CHECK (char_length(action) <= 64),
  summary  jsonb NOT NULL CHECK (jsonb_typeof(summary) = 'object' AND octet_length(summary::text) <= 4096),
  outcome  text NOT NULL CHECK (outcome IN ('ok','denied','error')),
  PRIMARY KEY (id, at)
) PARTITION BY RANGE (at);
CREATE TABLE platform.agent_activity_default PARTITION OF platform.agent_activity DEFAULT;
CREATE INDEX ix_agent_activity_user ON platform.agent_activity (user_id, at DESC);
CREATE INDEX ix_agent_activity_at ON platform.agent_activity (at);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.agent_activity TO zeokeel_platform_rw;
GRANT USAGE ON SEQUENCE platform.agent_activity_id_seq TO zeokeel_platform_rw;

