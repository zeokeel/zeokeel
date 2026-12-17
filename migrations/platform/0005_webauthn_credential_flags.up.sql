-- WebAuthn 凭据补充 flags、AAGUID、transports（规格第 4.5.4 节、第 9.2.3 节）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；授权规则同 0001。本文件发布后只增不改（第 15.4 节）。
-- flags 为 NULL 表示本迁移之前注册的凭据：首次断言时以断言中的标志补写，此后 go-webauthn 检查 BE（备份资格）一致性。

ALTER TABLE platform.webauthn_credential
  ADD COLUMN flags      smallint,                        -- 认证器数据标志字节（UP 0x01、UV 0x04、BE 0x08、BS 0x10）
  ADD COLUMN aaguid     bytea,                           -- 认证器型号标识（16 字节）
  ADD COLUMN transports text[] NOT NULL DEFAULT '{}';    -- usb | nfc | ble | internal | hybrid …
