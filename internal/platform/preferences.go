package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 个人界面偏好（列宽、主题等，第 1 章、第 10.12 节）保存在 platform.setting 中键为
// "ui.preferences.<用户 ID>" 的行（平台库没有专用的表，第 4.5 节表清单）。该前缀保留：
// platform.settings.get 不返回、platform.settings.update 不能写入；写入不发送 settings_changed。
const prefSettingPrefix = "ui.preferences."

// maxPreferencesBytes 是单个用户全部偏好序列化后的上限。
const maxPreferencesBytes = 64 * 1024

func prefKey(user uuid.UUID) string { return prefSettingPrefix + user.String() }

func isPreferenceKey(k string) bool { return strings.HasPrefix(k, prefSettingPrefix) }

func (s *Service) preferenceSpecs() []contract.CapabilitySpec {
	get := querySpec("platform.ui.preferences.get", "读取界面偏好", "读取本人的界面偏好（主题、列宽、列表列设置等），以及全站默认外观（defaults）。",
		"", outSchema(`"preferences":{"type":"object"},"defaults":{"type":"object","properties":{"appearance":{"type":"object"}}}`, "preferences"),
		s.preferencesGet, ex("读取偏好", `{}`, ""))
	uiOnly(&get)
	keyS := `{"type":"string","pattern":"^[A-Za-z0-9_.:-]{1,200}$"}`
	set := mutationSpec("platform.ui.preferences.set", "保存界面偏好", "保存本人的一项界面偏好；value 为 null 表示删除该项。全部偏好合计不超过 64 KB。",
		contract.RiskLow, true, prop("key", keyS)+","+prop("value", `{}`),
		outSchema(`"key":{"type":"string"},"value":{}`, "key", "value"), []string{"key", "value"}, s.preferencesSet,
		ex("切换深色主题", `{"key":"theme","value":"dark"}`, `{"key":"theme","value":"dark"}`),
		ex("保存商机列表的列宽", `{"key":"table.crm.opportunity.columns","value":{"name":240,"amount":120}}`, ""))
	uiOnly(&set)
	set.Scopes = []string{"platform:write"}
	return []contract.CapabilitySpec{get, set}
}

func loadPreferences(ctx context.Context, tx pgx.Tx, user uuid.UUID, lock bool) (map[string]json.RawMessage, error) {
	q := `SELECT value FROM platform.setting WHERE key = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	var raw []byte
	err := tx.QueryRow(ctx, q, prefKey(user)).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return map[string]json.RawMessage{}, nil
	}
	if err != nil {
		return nil, err
	}
	return parsePreferences(raw), nil
}

// parsePreferences 解析偏好 JSON；损坏或为空时返回空集合。
func parsePreferences(raw []byte) map[string]json.RawMessage {
	m := map[string]json.RawMessage{}
	if len(raw) == 0 {
		return m
	}
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return map[string]json.RawMessage{}
	}
	return m
}

func (s *Service) preferencesGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var m map[string]json.RawMessage
	var defaults map[string]any
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		// 本人偏好与全站默认外观（ADR-438）一条语句读出
		var raw, appearance []byte
		var imageVersion *string
		if err := tx.QueryRow(ctx, uiAppQ("prefs_with_defaults"), prefKey(c.Principal.UserID)).Scan(&raw, &appearance, &imageVersion); err != nil {
			return err
		}
		m, defaults = parsePreferences(raw), siteAppearanceDefaults(appearance, imageVersion)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"preferences": m, "defaults": defaults}), nil
}

func (s *Service) preferencesSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Key   string          `json:"key"`
		Value json.RawMessage `json:"value"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		user := c.Principal.UserID
		m, err := loadPreferences(ctx, tx, user, true)
		if err != nil {
			return nil, err
		}
		if len(in.Value) == 0 || string(in.Value) == "null" {
			delete(m, in.Key)
		} else {
			m[in.Key] = in.Value
		}
		if err := savePreferencesTx(ctx, tx, user, m, s.d.Now()); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"key": in.Key, "value": in.Value}, Ident: map[string]any{"key": in.Key}}, nil
	})
}

// savePreferencesTx 写回本人的全部界面偏好（合计不超过 64 KB）。
func savePreferencesTx(ctx context.Context, tx pgx.Tx, user uuid.UUID, m map[string]json.RawMessage, now time.Time) error {
	b, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("编码界面偏好失败: %w", err)
	}
	if len(b) > maxPreferencesBytes {
		return validation("value", reasonInvalid, "界面偏好合计超过 64 KB")
	}
	if _, err := tx.Exec(ctx, `INSERT INTO platform.setting (key, value, updated_by, updated_at) VALUES ($1, $2, $3, $4)
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at`,
		prefKey(user), b, user, now); err != nil {
		return fmt.Errorf("保存界面偏好失败: %w", err)
	}
	return nil
}
