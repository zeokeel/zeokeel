-- 工作区待删除文件（第 21.11.5 节，ADR-302）：删除在事务提交后执行，失败的保留在此由运行时维护任务重试；
-- 行存在期间文件不出现在 platform.assistant.file.list 中。
CREATE TABLE IF NOT EXISTS platform.agent_file_cleanup (
  id         uuid PRIMARY KEY,
  user_id    uuid NOT NULL,
  path       text NOT NULL,
  attempts   integer NOT NULL DEFAULT 0,
  last_error text,
  created_at timestamptz NOT NULL DEFAULT now(),
  next_at    timestamptz NOT NULL DEFAULT now(),
  UNIQUE (user_id, path)
);
CREATE INDEX IF NOT EXISTS ix_agent_file_cleanup_next ON platform.agent_file_cleanup (next_at);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.agent_file_cleanup TO zeokeel_platform_rw;
