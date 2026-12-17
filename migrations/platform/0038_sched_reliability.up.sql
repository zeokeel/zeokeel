-- 0038：后台调度与微信渠道可靠性（第六轮 r6sched，ADR-319～322）。

-- ADR-319：Agent 任务连续执行出错（模型调用之前的确定性错误、数据损坏等）计数与退避。
-- run_errors：连续执行出错次数（执行正常返回时清零）；retry_after：退避期内不领取；达到上限转 failed。
ALTER TABLE platform.agent_task ADD COLUMN IF NOT EXISTS run_errors integer NOT NULL DEFAULT 0;
ALTER TABLE platform.agent_task ADD COLUMN IF NOT EXISTS retry_after timestamptz;

-- ADR-321：微信入站消息处理失败计数。同一条消息连续失败达到上限后跳过（推进游标并回复员工），不再卡住整个绑定。
ALTER TABLE platform.agent_wechat_binding ADD COLUMN IF NOT EXISTS inbound_fail_key text;
ALTER TABLE platform.agent_wechat_binding ADD COLUMN IF NOT EXISTS inbound_fail_count integer NOT NULL DEFAULT 0;

-- 审计 6.2-4：待删除文件登记时记下文件指纹（inode、大小、修改时间）；重试删除前比对，
-- 同路径已是新写入的文件时只清除登记行、不删新文件。
ALTER TABLE platform.agent_file_cleanup ADD COLUMN IF NOT EXISTS file_ino bigint;
ALTER TABLE platform.agent_file_cleanup ADD COLUMN IF NOT EXISTS file_size bigint;
ALTER TABLE platform.agent_file_cleanup ADD COLUMN IF NOT EXISTS file_mtime timestamptz;
