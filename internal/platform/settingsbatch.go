package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// updateSettingsBatch 是 platform.settings.update 的批量形式：values 为普通设置，secrets 为密钥类设置（明文，加密保存）。
// 全部校验通过后在一个事务中写入；输出与审计中密钥为 ***。
func (s *Service) updateSettingsBatch(ctx context.Context, c *contract.Call, values map[string]json.RawMessage, secrets map[string]string) (*contract.Result, error) {
	write := map[string]any{}
	shown := map[string]any{}
	for k, raw := range values {
		write[k], shown[k] = raw, raw
	}
	masked := map[string]any{}
	for k, plain := range secrets {
		purpose := secretSettings[k]
		if s.d.EncryptSecret == nil {
			return nil, contract.Errorf(contract.CodeUnavailable, "密钥加密服务未启用")
		}
		enc, err := s.d.EncryptSecret(purpose, plain)
		if err != nil {
			return nil, fmt.Errorf("加密设置 %s: %w", k, err)
		}
		write[k], shown[k], masked[k] = enc, maskedValue, maskedValue
	}
	keys := make([]string, 0, len(write))
	for k := range write {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	logArgs, _ := json.Marshal(map[string]any{"values": values, "secrets": masked})
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		for _, k := range keys {
			if err := store.PutSetting(ctx, tx, k, write[k], c.Principal.UserID.String(), s.d.Now()); err != nil {
				if errors.Is(err, store.ErrReadOnlySetting) {
					return nil, validation("values."+k, reasonInvalid, "设置 "+k+" 只读，不能修改")
				}
				return nil, err
			}
		}
		if _, ok := write[SettingSearchCustomWords]; ok {
			if err := s.enqueueSearchReindexAll(ctx, tx, c.Principal.UserID); err != nil {
				return nil, err
			}
		}
		return &outcome{Value: map[string]any{"values": shown}, Ident: map[string]any{"keys": keys}, AuditArgs: logArgs}, nil
	})
}

// settingsUpdateArgs 是 platform.settings.update 的输入（单项或批量形式）。
type settingsUpdateArgs struct {
	Key     string                     `json:"key"`
	Value   json.RawMessage            `json:"value"`
	Values  map[string]json.RawMessage `json:"values"`
	Secrets map[string]string          `json:"secrets"`
}

// checkSettingsUpdate 是 settings.update 不访问数据库的全部校验：handler 与确认前校验共用（第 10.5 节），
// 不合法的修改在创建待确认记录之前就被拒绝。notify.channels 的结构由 updateNotifyChannels 校验。
func checkSettingsUpdate(in settingsUpdateArgs) error {
	if in.Values != nil || in.Secrets != nil {
		if in.Key != "" || in.Value != nil {
			return validation("key", reasonInvalid, "key / value 与 values / secrets 不能同时给出")
		}
		return checkSettingsBatch(in.Values, in.Secrets)
	}
	if in.Key == "" || in.Value == nil {
		return validation("key", reasonRequired, "需要 key 与 value（或 values / secrets）")
	}
	if readOnlySettings[in.Key] {
		return validation("key", reasonInvalid, "设置 "+in.Key+" 只读，不能修改")
	}
	if isPreferenceKey(in.Key) {
		return validation("key", reasonInvalid, "ui.preferences.* 是个人界面偏好的保留前缀，请用 platform.ui.preferences.set")
	}
	if in.Key == SettingNotifyChannels {
		return nil
	}
	if _, secret := secretSettings[in.Key]; secret {
		var plain string
		if err := json.Unmarshal(in.Value, &plain); err != nil || plain == "" {
			return validation("value", reasonInvalid, in.Key+" 必须是非空字符串")
		}
		return nil
	}
	return validateSetting(in.Key, in.Value)
}

func checkSettingsBatch(values map[string]json.RawMessage, secrets map[string]string) error {
	if n := len(values) + len(secrets); n == 0 || n > 20 {
		return validation("values", reasonInvalid, "一次修改 1–20 项设置")
	}
	for k, raw := range values {
		field := "values." + k
		switch {
		case readOnlySettings[k]:
			return validation(field, reasonInvalid, "设置 "+k+" 只读，不能修改")
		case isPreferenceKey(k):
			return validation(field, reasonInvalid, "ui.preferences.* 是个人界面偏好的保留前缀，请用 platform.ui.preferences.set")
		case k == SettingNotifyChannels:
			return validation(field, reasonInvalid, "通知渠道请单独修改（key = notify.channels）")
		}
		if _, secret := secretSettings[k]; secret {
			return validation(field, reasonInvalid, k+" 是密钥类设置，请放在 secrets 中")
		}
		if err := validateSetting(k, raw); err != nil {
			var ce *contract.Error
			if errors.As(err, &ce) && len(ce.FieldErrors) == 1 {
				ce.FieldErrors[0].Field = field
			}
			return err
		}
	}
	for k, plain := range secrets {
		if _, secret := secretSettings[k]; !secret {
			return validation("secrets."+k, reasonInvalid, k+" 不是密钥类设置，请放在 values 中")
		}
		if readOnlySettings[k] {
			return validation("secrets."+k, reasonInvalid, "设置 "+k+" 只读，不能修改")
		}
		if plain == "" {
			return validation("secrets."+k, reasonInvalid, k+" 必须是非空字符串")
		}
	}
	return nil
}

// Precheck 实现 registry.Prechecks：按能力 ID 返回确认前校验（第 10.5 节），没有时返回 nil。
func (s *Service) Precheck(capabilityID string) func(ctx context.Context, c *contract.Call) error {
	switch capabilityID {
	case "platform.user.disable":
		// 确认前就说明平台本地管理员不能停用（ADR-552），不让管理员确认后才看到报错
		return func(ctx context.Context, c *contract.Call) error {
			if err := precheckUserTarget(ctx, c); err != nil {
				return err
			}
			id, err := decodeID(c)
			if err != nil {
				return err
			}
			return s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error { return ensureNotLocalAdmin(ctx, tx, id) })
		}
	case "platform.user.revoke_sessions", "platform.user.reset_password":
		return precheckUserTarget // users.go
	case "platform.settings.update":
	default:
		return nil
	}
	return func(_ context.Context, c *contract.Call) error {
		var in settingsUpdateArgs
		if err := decodeArgs(c, &in); err != nil {
			return err
		}
		return checkSettingsUpdate(in)
	}
}
