-- 0059：r8notify（ADR-427～429）。由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。

-- 1) 员工 "正在看这个对话" 的在场记录（ADR-427）：本人打开对话页的任务事件流（SSE）时登记一行，流存续期间每 20 秒续期，
--    流结束时删除。任务完成 / 失败 / 暂停时，若本人对该对话有 60 秒内续期过的记录，就不写 agent_task 通知。
--    记录只是短时状态：UNLOGGED（崩溃后清空只会多发通知，不会漏发）；进程异常退出留下的行按 seen_at 过期、登记时顺带清理。
CREATE UNLOGGED TABLE platform.agent_conversation_presence (
  stream_id       uuid PRIMARY KEY,          -- 一条事件流一行（同一对话开多个标签页各自登记）
  user_id         uuid NOT NULL,
  conversation_id uuid NOT NULL,
  seen_at         timestamptz NOT NULL
);
CREATE INDEX ix_agent_conversation_presence ON platform.agent_conversation_presence (conversation_id, user_id, seen_at);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.agent_conversation_presence TO zeokeel_platform_rw;

-- 2) 微信 "在微信里提醒我"（ADR-429）：含义收窄为 "网页 / 手机发起的待确认事项与定时任务结果也推到微信"；
--    网页发起的对话的完成、失败、追问不再推送。已绑定员工的开关值保持不变（关闭过的仍关闭），不需要改数据。
COMMENT ON COLUMN platform.agent_wechat_binding.notify IS
  '在微信里提醒我：待确认事项与定时任务结果也推到微信（ADR-429）；微信里发起的对话总是回复';
