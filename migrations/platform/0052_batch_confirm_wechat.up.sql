-- 第七轮 r7confirm（ADR-387～390）：批量确认、确认决定来源、会话内免确认规则、微信待确认编号。

-- 批量确认（第 23.5.4.1 节）：kind = batch 时 args 冻结整批 items，item_results 写回逐项结果。
ALTER TABLE platform.pending_confirmation
  ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'single' CHECK (kind IN ('single', 'batch')),
  ADD COLUMN IF NOT EXISTS decided_via text CHECK (decided_via IN ('ui', 'wechat', 'rule')),
  ADD COLUMN IF NOT EXISTS item_results jsonb,
  ADD COLUMN IF NOT EXISTS progress_at timestamptz;

-- 会话内 "这次对话里，再发给这些人不用问我"（ADR-388）：[{key, label, at}]。
ALTER TABLE platform.assistant_conversation ADD COLUMN IF NOT EXISTS batch_rules jsonb;

-- 推送到微信的待确认项与编号（ADR-390）。
CREATE TABLE platform.agent_wechat_pending (
  id            uuid PRIMARY KEY,
  binding_id    uuid NOT NULL REFERENCES platform.agent_wechat_binding(id) ON DELETE CASCADE,
  user_id       uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  no            int NOT NULL,
  kind          text NOT NULL CHECK (kind IN ('confirmation', 'command')),
  ref           text NOT NULL,          -- 确认 ID，或命令审批的问题 ID（同一命令在不同任务里问题 ID 相同，故唯一键含任务）
  task_id       uuid NOT NULL,
  title         text NOT NULL,
  created_at    timestamptz NOT NULL,
  closed_at     timestamptz,
  closed_reason text CHECK (closed_reason IN ('wechat', 'platform', 'expired')),
  UNIQUE (binding_id, kind, task_id, ref)
);
CREATE INDEX ix_agent_wechat_pending_open ON platform.agent_wechat_pending (binding_id, no) WHERE closed_at IS NULL;
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.agent_wechat_pending TO zeokeel_platform_rw;
