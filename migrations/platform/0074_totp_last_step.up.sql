-- 0074：TOTP 验证码防重放（ADR-523，第 9.2 节、第 4.5 节）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改。
-- 最近一次用于登录或重新认证的 TOTP 时间步（Unix 秒 / 30）；同一时间步或更早的验证码不再接受。NULL = 尚未使用。
ALTER TABLE platform.users ADD COLUMN IF NOT EXISTS totp_last_step bigint;
