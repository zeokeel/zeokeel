-- 工作区报告类文件的历史版本（第 21.11.8 节，ADR-349）：内容复制在员工工作区隐藏目录 .zeokeel-versions/<id>，
-- 此表只是索引。每个文件最多保留 20 个版本（超出由平台删除最旧的行与内容）。
CREATE TABLE IF NOT EXISTS platform.agent_file_version (
  id         uuid PRIMARY KEY,
  user_id    uuid NOT NULL,
  path       text NOT NULL,
  sha256     text NOT NULL,
  bytes      bigint NOT NULL,
  source     text NOT NULL CHECK (source IN ('ai_write', 'before_edit', 'task', 'restore', 'export')),
  task_id    uuid,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS ix_agent_file_version_path ON platform.agent_file_version (user_id, path, created_at DESC);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.agent_file_version TO zeokeel_platform_rw;
