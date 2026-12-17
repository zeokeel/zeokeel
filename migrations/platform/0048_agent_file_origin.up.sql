-- 工作区整理（第 21.11.9 节，ADR-359～362）：按路径记录助理文件的来源角色，"我的文件"据此默认隐藏过程文件。
-- role：deliverable（交付）| edited（改动了员工已有文件）| process（过程文件）。mod_nano/bytes 是登记时文件的修改时间（纳秒）
-- 与大小：文件之后被员工改动过（不再一致）时，过程文件不再隐藏。legacy=true 表示升级时从历史任务产物反查出的过程文件
-- （"我的文件"给一次性整理提示）。
CREATE TABLE IF NOT EXISTS platform.agent_file_origin (
  user_id         uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  path            text NOT NULL,
  role            text NOT NULL CHECK (role IN ('deliverable', 'edited', 'process')),
  task_id         uuid,
  conversation_id uuid,
  presented       boolean NOT NULL DEFAULT false,
  legacy          boolean NOT NULL DEFAULT false,
  mod_nano        bigint,
  bytes           bigint,
  updated_at      timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, path)
);
CREATE INDEX IF NOT EXISTS ix_agent_file_origin_task ON platform.agent_file_origin (task_id) WHERE task_id IS NOT NULL;
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.agent_file_origin TO zeokeel_platform_rw;

-- 每个员工工作区一次性的升级整理（把旧版 outputs/ 里的命令日志、网页全文移到归档区，并给历史产物分类）。
CREATE TABLE IF NOT EXISTS platform.agent_workspace_state (
  user_id     uuid PRIMARY KEY REFERENCES platform.users(id) ON DELETE CASCADE,
  migrated_at timestamptz NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.agent_workspace_state TO zeokeel_platform_rw;
