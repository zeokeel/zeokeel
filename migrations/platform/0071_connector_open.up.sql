-- 0071：连接器默认对全员开放（ADR-493，第 23.5.1.1 节）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改。
-- 语义变化：connector_grant 没有任何一行 = 全员可用；有行 = 只开放给这些对象。管理员用 enabled = false 关闭一个连接器。
ALTER TABLE platform.connector_option ADD COLUMN IF NOT EXISTS enabled boolean NOT NULL DEFAULT true;
