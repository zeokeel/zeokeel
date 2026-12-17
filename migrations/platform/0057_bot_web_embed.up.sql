-- 0057：企业机器人网页嵌入的访问密钥（第 23.6.3.2 节，ADR-409）。
-- 每个机器人的网页渠道一个访问密钥（32 位随机串，出现在嵌入链接 /bot/web/<密钥> 中），管理员可以重置，重置后旧链接立即失效。
-- 只有 kind = 'web' 的渠道有值；微信服务号的令牌与加解密密钥仍存在 secret_cipher（ADR-391）。
ALTER TABLE platform.bot_channel ADD COLUMN access_key text CHECK (access_key IS NULL OR char_length(access_key) BETWEEN 16 AND 64);
CREATE UNIQUE INDEX ux_bot_channel_access_key ON platform.bot_channel (access_key) WHERE access_key IS NOT NULL;
