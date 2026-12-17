-- v2 应用构建体验（规格第 4.5.3 节、第 6.19、6.20 节）：应用的描述、来源、上线时间与测试环境状态；
-- 任务、待确认调用、调用日志、站内通知的环境列（第 3.9 节）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。

ALTER TABLE platform.app
  ADD COLUMN description     text,                            -- 新建时用户描述的需求（≤ 2000 字符）
  ADD COLUMN origin          text NOT NULL DEFAULT 'blank',   -- blank | template:<模板名> | ai | import
  ADD COLUMN launched_at     timestamptz,                     -- 首次发布到正式版的时间；NULL = 构建中（第 6.20.7 节）
  ADD COLUMN test_env_status text NOT NULL DEFAULT 'none';    -- none | provisioning | ready | syncing | blocked | failed | deleting

-- 已有应用视为已上线。
UPDATE platform.app SET launched_at = created_at WHERE launched_at IS NULL;

ALTER TABLE platform.job                  ADD COLUMN env text NOT NULL DEFAULT 'prod';  -- prod | test
ALTER TABLE platform.pending_confirmation ADD COLUMN env text NOT NULL DEFAULT 'prod';  -- 冻结的环境（第 6.20.3 节）
ALTER TABLE platform.call_log             ADD COLUMN env text NOT NULL DEFAULT 'prod';
ALTER TABLE platform.notification         ADD COLUMN env text NOT NULL DEFAULT 'prod';
