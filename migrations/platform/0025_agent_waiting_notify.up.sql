-- "助理在等你" 通知类别（第 20.3.4 节，ADR-244）：放宽 notify_pref.kind，员工可单独设置这类通知的 IM / 邮件推送。
ALTER TABLE platform.notify_pref DROP CONSTRAINT IF EXISTS notify_pref_kind_check;
ALTER TABLE platform.notify_pref ADD CONSTRAINT notify_pref_kind_check
  CHECK (kind IN ('approval','mention','automation','system','sla','agent_task','agent_waiting'));
