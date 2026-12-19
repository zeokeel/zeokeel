-- 0066：任务归还计数（第 11.1.2 节，ADR-474）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。
-- releases：优雅退出时归还（release）的累计次数。前 3 次归还不计入 attempts，之后的归还计入，达到 max_attempts 时
-- 改为 failed，防止每次都跑到实例退出的任务无限循环；续推进（continue）时清零。
ALTER TABLE platform.job ADD COLUMN IF NOT EXISTS releases int NOT NULL DEFAULT 0;
