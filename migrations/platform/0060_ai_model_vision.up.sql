-- 0060：模型 "支持读图" 开关（第八轮 r8vision，ADR-430，第 21.15 节）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改。
-- NULL = 按协议与型号推断（已有模型升级后行为不变）；默认模型的同名开关是设置 assistant.supports_vision。
ALTER TABLE platform.ai_model ADD COLUMN IF NOT EXISTS supports_vision boolean;
