package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrNotFound 表示查询的行不存在。
var ErrNotFound = errors.New("记录不存在")

// ErrReadOnlySetting 表示设置初始化后不可修改（deployment_id、dsl.api_group）。
var ErrReadOnlySetting = errors.New("该设置初始化后不可修改")

// 平台库基础仓储。q 必须处于以 zeokeel_platform_rw（或属主）身份执行的事务中（第 4.2.3 节）。

// GetSetting 读取设置的 JSON 值。
func GetSetting(ctx context.Context, q DBTX, key string) (json.RawMessage, error) {
	var v []byte
	err := q.QueryRow(ctx, `SELECT value FROM platform.setting WHERE key = $1`, key).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("设置 %s: %w", key, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("读取设置 %s: %w", key, err)
	}
	return v, nil
}

// GetSettingString 读取 JSON 字符串类型的设置。
func GetSettingString(ctx context.Context, q DBTX, key string) (string, error) {
	raw, err := GetSetting(ctx, q, key)
	if err != nil {
		return "", err
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", fmt.Errorf("设置 %s 不是字符串: %w", key, err)
	}
	return s, nil
}

// ListSettings 读取全部设置。
func ListSettings(ctx context.Context, q DBTX) (map[string]json.RawMessage, error) {
	rows, err := q.Query(ctx, `SELECT key, value FROM platform.setting ORDER BY key`)
	if err != nil {
		return nil, fmt.Errorf("读取设置: %w", err)
	}
	defer rows.Close()
	out := map[string]json.RawMessage{}
	for rows.Next() {
		var k string
		var v []byte
		if err := rows.Scan(&k, &v); err != nil {
			return nil, fmt.Errorf("读取设置: %w", err)
		}
		out[k] = v
	}
	return out, rows.Err()
}

// PutSetting 写入设置并在同一事务中发送 settings_changed（随提交送达）。只读键返回 ErrReadOnlySetting。
func PutSetting(ctx context.Context, q DBTX, key string, value any, updatedBy string, now time.Time) error {
	if readOnlySettings[key] {
		return fmt.Errorf("%s: %w", key, ErrReadOnlySetting)
	}
	if err := upsertSetting(ctx, q, key, value, updatedBy, now); err != nil {
		return err
	}
	return NotifyEvent(ctx, q, Event{Type: EventSettingsChanged, Key: key})
}

func upsertSetting(ctx context.Context, q DBTX, key string, value any, updatedBy string, now time.Time) error {
	b, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("编码设置 %s: %w", key, err)
	}
	_, err = q.Exec(ctx, `INSERT INTO platform.setting (key, value, updated_by, updated_at)
VALUES ($1, $2, NULLIF($3, '')::uuid, $4)
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at`,
		key, b, updatedBy, now)
	if err != nil {
		return fmt.Errorf("写入设置 %s: %w", key, err)
	}
	return nil
}

// Instance 对应 platform.instance 的一行。
type Instance struct {
	ID        string
	Hostname  string
	Version   string
	Roles     []string
	Pools     PoolLimits
	StartedAt time.Time
	LastSeen  time.Time
	Loaded    map[string]int64 // 应用 key → 已加载快照号；-1 表示已卸载
}

// RegisterInstance 登记实例（启动第 5 步）；同 ID 已存在时覆盖。
func RegisterInstance(ctx context.Context, q DBTX, in Instance) error {
	pools, err := json.Marshal(in.Pools)
	if err != nil {
		return fmt.Errorf("编码连接池: %w", err)
	}
	loaded := in.Loaded
	if loaded == nil {
		loaded = map[string]int64{}
	}
	lb, err := json.Marshal(loaded)
	if err != nil {
		return fmt.Errorf("编码已加载快照: %w", err)
	}
	if in.LastSeen.IsZero() {
		in.LastSeen = in.StartedAt
	}
	_, err = q.Exec(ctx, `INSERT INTO platform.instance (id, hostname, version, roles, pools, started_at, last_seen, loaded)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (id) DO UPDATE SET hostname = EXCLUDED.hostname, version = EXCLUDED.version, roles = EXCLUDED.roles,
  pools = EXCLUDED.pools, started_at = EXCLUDED.started_at, last_seen = EXCLUDED.last_seen, loaded = EXCLUDED.loaded`,
		in.ID, in.Hostname, in.Version, in.Roles, pools, in.StartedAt, in.LastSeen, lb)
	if err != nil {
		return fmt.Errorf("登记实例: %w", err)
	}
	return nil
}

// HeartbeatInstance 更新 last_seen（每 10 秒）。实例行不存在时返回 ErrNotFound。
func HeartbeatInstance(ctx context.Context, q DBTX, id string, now time.Time) error {
	tag, err := q.Exec(ctx, `UPDATE platform.instance SET last_seen = $2 WHERE id = $1`, id, now)
	if err != nil {
		return fmt.Errorf("更新实例心跳: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("实例 %s: %w", id, ErrNotFound)
	}
	return nil
}

// SetInstanceLoaded 记录实例已加载的应用快照号；卸载应用时 snapshot 传 -1（第 6.19.2 节）。
func SetInstanceLoaded(ctx context.Context, q DBTX, id, app string, snapshot int64) error {
	tag, err := q.Exec(ctx, `UPDATE platform.instance SET loaded = jsonb_set(loaded, ARRAY[$2::text], to_jsonb($3::bigint)) WHERE id = $1`,
		id, app, snapshot)
	if err != nil {
		return fmt.Errorf("更新已加载快照: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("实例 %s: %w", id, ErrNotFound)
	}
	return nil
}

// ListInstances 读取全部实例。
func ListInstances(ctx context.Context, q DBTX) ([]Instance, error) {
	rows, err := q.Query(ctx, `SELECT id::text, hostname, version, roles, pools, started_at, last_seen, loaded FROM platform.instance ORDER BY started_at`)
	if err != nil {
		return nil, fmt.Errorf("读取实例: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Instance, error) {
		var in Instance
		var pools, loaded []byte
		if err := r.Scan(&in.ID, &in.Hostname, &in.Version, &in.Roles, &pools, &in.StartedAt, &in.LastSeen, &loaded); err != nil {
			return in, fmt.Errorf("读取实例: %w", err)
		}
		if err := json.Unmarshal(pools, &in.Pools); err != nil {
			return in, fmt.Errorf("解析实例连接池: %w", err)
		}
		if err := json.Unmarshal(loaded, &in.Loaded); err != nil {
			return in, fmt.Errorf("解析已加载快照: %w", err)
		}
		return in, nil
	})
}

// DeleteInstance 删除实例行（优雅退出时）。
func DeleteInstance(ctx context.Context, q DBTX, id string) error {
	if _, err := q.Exec(ctx, `DELETE FROM platform.instance WHERE id = $1`, id); err != nil {
		return fmt.Errorf("删除实例: %w", err)
	}
	return nil
}

// User 对应 platform.users 的一行。
type User struct {
	ID           string
	Username     string
	DisplayName  string
	Email        *string
	Phone        *string
	Status       string
	PasswordHash *string
	TOTPSecret   *string
	Locale       string
	Timezone     string
	ManagerID    *string
	IsService    bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
	LastLoginAt  *time.Time
}

// GetUser 按 ID 读取用户。
func GetUser(ctx context.Context, q DBTX, id string) (*User, error) {
	var u User
	err := q.QueryRow(ctx, `SELECT id::text, username, display_name, email, phone, status, password_hash, totp_secret,
  locale, timezone, manager_id::text, is_service, created_at, updated_at, last_login_at
FROM platform.users WHERE id = $1`, id).Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Phone, &u.Status,
		&u.PasswordHash, &u.TOTPSecret, &u.Locale, &u.Timezone, &u.ManagerID, &u.IsService, &u.CreatedAt, &u.UpdatedAt, &u.LastLoginAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("用户 %s: %w", id, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("读取用户 %s: %w", id, err)
	}
	return &u, nil
}

// InsertDataKey 写入数据密钥。
func InsertDataKey(ctx context.Context, q DBTX, k DataKey) error {
	if k.CreatedAt.IsZero() {
		k.CreatedAt = time.Now()
	}
	if _, err := q.Exec(ctx, `INSERT INTO platform.data_key (id, purpose, ciphertext, kek_version, created_at) VALUES ($1, $2, $3, $4, $5)`,
		k.ID, k.Purpose, k.Ciphertext, k.KEKVersion, k.CreatedAt); err != nil {
		return fmt.Errorf("写入数据密钥 %s: %w", k.ID, err)
	}
	return nil
}

// ListDataKeys 读取全部数据密钥（启动第 4 步解密 DEK）。
func ListDataKeys(ctx context.Context, q DBTX) ([]DataKey, error) {
	rows, err := q.Query(ctx, `SELECT id, purpose, ciphertext, kek_version, created_at FROM platform.data_key ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("读取数据密钥: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (DataKey, error) {
		var k DataKey
		err := r.Scan(&k.ID, &k.Purpose, &k.Ciphertext, &k.KEKVersion, &k.CreatedAt)
		return k, err
	})
}

// RewrapDataKey 更新数据密钥的密文与 KEK 版本（zeokeel rotate-kek）。
func RewrapDataKey(ctx context.Context, q DBTX, id string, ciphertext []byte, kekVersion int) error {
	tag, err := q.Exec(ctx, `UPDATE platform.data_key SET ciphertext = $2, kek_version = $3 WHERE id = $1`, id, ciphertext, kekVersion)
	if err != nil {
		return fmt.Errorf("更新数据密钥 %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("数据密钥 %s: %w", id, ErrNotFound)
	}
	return nil
}
