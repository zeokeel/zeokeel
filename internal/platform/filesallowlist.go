package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

// SettingFileMIMEAllowlist 是附件 MIME 白名单的平台设置（第 13.1.3 节、第 15.1.2 节）：
// 配置文件 files.mime_allowlist 给默认值，本设置存在时覆盖。值为字符串数组，元素为 type/subtype 或 type/*。
const SettingFileMIMEAllowlist = "files.mime_allowlist"

var mimePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9!#$&^_.+-]*/([a-z0-9][a-z0-9!#$&^_.+-]*|\*)$`)

// parseFileMIMEAllowlist 解析并校验 files.mime_allowlist。
func parseFileMIMEAllowlist(raw json.RawMessage) ([]string, error) {
	var l []string
	if err := json.Unmarshal(raw, &l); err != nil || l == nil {
		return nil, errors.New("必须是 MIME 类型字符串数组（如 [\"image/*\", \"application/pdf\"]）")
	}
	if len(l) > 200 {
		return nil, errors.New("最多 200 项")
	}
	for _, m := range l {
		if !mimePattern.MatchString(m) {
			return nil, fmt.Errorf("%q 不是合法的 MIME 类型（type/subtype 或 type/*，小写，不带参数）", m)
		}
	}
	return l, nil
}

// FileMIMEAllowlist 返回平台设置覆盖的附件 MIME 白名单；未设置时返回 nil（调用方使用配置文件默认值）。
// 供 files.Deps.Allowlist 使用（cmd/zeokeel 适配）。
func (s *Service) FileMIMEAllowlist(ctx context.Context) ([]string, error) {
	var raw json.RawMessage
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		raw, err = store.GetSetting(ctx, tx, SettingFileMIMEAllowlist)
		if errors.Is(err, store.ErrNotFound) {
			raw, err = nil, nil
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("读取附件 MIME 白名单: %w", err)
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	l, err := parseFileMIMEAllowlist(raw)
	if err != nil {
		return nil, fmt.Errorf("解析附件 MIME 白名单: %w", err)
	}
	return l, nil
}
