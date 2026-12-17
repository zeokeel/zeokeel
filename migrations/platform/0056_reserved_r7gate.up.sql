-- 0056：r7gate（对外发送闸门 connector_send，ADR-405～408）。
-- 不改表结构：冻结内容与逐项结果用批量确认（0052 的 pending_confirmation.kind / item_results），
-- 会话内免确认用 0052 的 assistant_conversation.batch_rules。空迁移，保证版本连续。
SELECT 1;
