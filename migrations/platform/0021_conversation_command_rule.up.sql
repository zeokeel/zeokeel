-- 会话级命令规则（ADR-242）：员工在命令审批卡选择「本次对话内都允许」时写入；NULL = 无规则。
-- 只放宽该会话中"员工指令 + 读过外部内容"任务的沙箱命令执行，不影响能力写操作确认与 Confirm=human。
ALTER TABLE platform.assistant_conversation ADD COLUMN command_rule jsonb;
