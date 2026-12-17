package main

import "github.com/zeokeel/zeokeel/internal/store"

// validateAPIGroup 校验 API 组名（第 5.2.4 节）：规则唯一实现在 internal/store。
func validateAPIGroup(s string) error { return store.ValidateAPIGroup(s) }

// validateAppKey 校验应用 key（第 00 章）：规则唯一实现在 internal/store。
func validateAppKey(s string) error { return store.ValidateAppKey(s) }
