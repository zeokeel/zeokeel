-- 0041：回答操作栏、编辑重发与自动标题（第六轮 r6msg，第 21.3.4.5 节，ADR-331～333）。本文件发布后只增不改（第 15.4 节）。

-- ADR-333 会话标题来源：message = 创建时截断原话、等待首轮完成后生成；auto = 已生成（或生成失败保留原话）；user = 员工改过名。
-- 默认 auto：既有会话与微信、定时任务等入口创建的会话不会被自动改名；只有 personal.chat 新建的会话写 message。
ALTER TABLE platform.assistant_conversation
  ADD COLUMN title_source text NOT NULL DEFAULT 'auto'
  CONSTRAINT ck_assistant_conversation_title_source CHECK (title_source IN ('message', 'auto', 'user'));

-- ADR-332 编辑重发 / 重新生成：被替换的轮次的消息打上时间，不再出现在会话详情与模型历史中（任务本身保留）。
ALTER TABLE platform.assistant_message ADD COLUMN superseded_at timestamptz;

-- ADR-331 回答反馈：一个任务一条（覆盖式），只能由任务所有者提交。
CREATE TABLE platform.assistant_feedback (
  task_id          uuid PRIMARY KEY REFERENCES platform.agent_task(id) ON DELETE CASCADE,
  user_id          uuid NOT NULL REFERENCES platform.users(id),
  conversation_id  uuid REFERENCES platform.assistant_conversation(id) ON DELETE CASCADE,
  rating           text NOT NULL CONSTRAINT ck_assistant_feedback_rating CHECK (rating IN ('up', 'down')),
  reason           text CONSTRAINT ck_assistant_feedback_reason CHECK (reason IS NULL OR reason IN ('inaccurate', 'incomplete', 'verbose', 'unsafe', 'other')),
  comment          text CONSTRAINT ck_assistant_feedback_comment CHECK (comment IS NULL OR char_length(comment) <= 500),
  created_at       timestamptz NOT NULL,
  updated_at       timestamptz NOT NULL
);
CREATE INDEX ix_assistant_feedback_conversation ON platform.assistant_feedback (conversation_id);
CREATE INDEX ix_assistant_feedback_updated ON platform.assistant_feedback (updated_at DESC);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.assistant_feedback TO zeokeel_platform_rw;
