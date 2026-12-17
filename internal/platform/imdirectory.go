package platform

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// IMTarget 是一个开启了个人工作通知的 IM 身份提供方，以及给定用户中可推送的人（ADR-084）。
// Secret 是解密后的应用 Secret，只在内存中使用。
type IMTarget struct {
	IdPID    uuid.UUID
	Kind     string // wecom | dingtalk | feishu
	ClientID string
	AgentID  string
	Domain   string
	Secret   string
	Kinds    []string             // 推送的通知类别
	Users    map[uuid.UUID]string // 平台用户 → im_user_id
}

const imTargetsSQL = `SELECT i.id, i.kind, i.config, coalesce(i.secret, ''), ui.user_id, ui.im_user_id
FROM platform.idp i
JOIN platform.user_identity ui ON ui.idp_id = i.id
JOIN platform.users u ON u.id = ui.user_id
WHERE i.enabled AND i.kind IN ('wecom', 'dingtalk', 'feishu') AND (i.config->>'messaging')::boolean
  AND ui.user_id = ANY($1) AND ui.im_user_id IS NOT NULL AND u.status = 'active'
ORDER BY i.id, ui.user_id`

// IMTargets 返回开启工作通知的 IM 身份提供方及 users 中在职、有 im_user_id 的用户（由 cmd/zeokeel 适配为 workflow.IMDirectory）。
func (s *Service) IMTargets(ctx context.Context, users []uuid.UUID) ([]IMTarget, error) {
	if len(users) == 0 {
		return nil, nil
	}
	type row struct {
		idp    uuid.UUID
		kind   string
		cfg    []byte
		secret string
		user   uuid.UUID
		imUser string
	}
	var rows []row
	err := s.syncRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rs, err := tx.Query(ctx, imTargetsSQL, users)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var r row
			if err := rs.Scan(&r.idp, &r.kind, &r.cfg, &r.secret, &r.user, &r.imUser); err != nil {
				return err
			}
			rows = append(rows, r)
		}
		return rs.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("读取工作通知目标: %w", err)
	}
	var out []IMTarget
	idx := map[uuid.UUID]int{}
	for _, r := range rows {
		i, ok := idx[r.idp]
		if !ok {
			var cfg IMConfig
			if err := json.Unmarshal(r.cfg, &cfg); err != nil {
				return nil, fmt.Errorf("身份提供方 %s 的配置无效: %w", r.idp, err)
			}
			t := IMTarget{IdPID: r.idp, Kind: r.kind, ClientID: cfg.ClientID, AgentID: cfg.AgentID, Domain: cfg.Domain,
				Kinds: cfg.PushKinds(), Users: map[uuid.UUID]string{}}
			if r.secret != "" {
				if s.d.DecryptSecret == nil {
					return nil, fmt.Errorf("密钥解密服务未启用")
				}
				plain, err := s.d.DecryptSecret(r.secret)
				if err != nil {
					return nil, fmt.Errorf("解密身份提供方密钥: %w", err)
				}
				sec, err := ParseIMSecret(plain)
				if err != nil {
					return nil, fmt.Errorf("身份提供方 %s 的密钥格式无效: %w", r.idp, err)
				}
				t.Secret = sec.App
			}
			out = append(out, t)
			i = len(out) - 1
			idx[r.idp] = i
		}
		out[i].Users[r.user] = r.imUser
	}
	return out, nil
}
