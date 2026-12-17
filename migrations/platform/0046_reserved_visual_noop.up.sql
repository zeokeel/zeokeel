-- 0046：预留编号（第六轮 r6visual：外壳统一、任务中心与桌面通知不改表结构——任务中心读 platform.agent.task.list，
-- 桌面通知开关存浏览器本地，站内通知沿用 agent_task / agent_waiting，ADR-351～354）。空迁移，保证版本连续。
-- 若另有工作包需要 0046，请把内容写入本文件（替换 SELECT 1），不要新建同号文件。
SELECT 1;
