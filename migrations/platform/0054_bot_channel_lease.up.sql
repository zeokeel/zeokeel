-- 0054：机器人渠道的连接租约（第 23.6.3.1 节，ADR-398）。
-- 含 worker 角色的实例每 15 秒认领 / 续约启用的钉钉、飞书、企业微信渠道（60 秒），同一渠道同一时刻只由一个实例连接
-- （企业微信同一机器人新连接会踢掉旧连接，飞书 / 钉钉多连接时事件只随机推给其中一条）。
ALTER TABLE platform.bot_channel
  ADD COLUMN lease_owner text,
  ADD COLUMN lease_until timestamptz;
