package platform

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// BotChannelAppCredentials 返回渠道层连接所用的企业应用凭据明文（只在内存中使用，第 23.6.3.1 节）：
// item 为 feishu / dingtalk（企业应用的 App ID / Secret、飞书域名）或 wecom_bot（智能机器人 BotID / Secret）。
// 与身份源是否启用无关（企业应用可以只建出停用的身份源，ADR-381）；未配置时返回 nil。
func (s *Service) BotChannelAppCredentials(ctx context.Context, item string) (*EnterpriseAppSecret, error) {
	var sec *EnterpriseAppSecret
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		sec, err = s.enterpriseAppSecretTx(ctx, tx, item)
		return err
	})
	return sec, err
}
