package schema

import (
	"context"
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/naming"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

// DataKeyEnsurer 确保应用数据密钥 dek_app_<key>（用途 app_fields）存在；已存在时不做任何事（第 5.5.10 节）。
type DataKeyEnsurer interface {
	EnsureAppDataKey(ctx context.Context, app string) error
}

// ensureDataKey 在目标模型含加密字段（盲索引列）时确保应用数据密钥存在。
// 在发布事务之外生成密钥：发布回滚时留下的密钥无害（下次发布复用）。
func (s *Service) ensureDataKey(ctx context.Context, key string, m *physical.Model) error {
	if !hasEncrypted(m) {
		return nil
	}
	if s.d.DataKeys == nil {
		return contract.Errorf(contract.CodeInternal, "未配置数据密钥服务，不能发布含加密字段的版本")
	}
	if err := s.d.DataKeys.EnsureAppDataKey(ctx, key); err != nil {
		return fmt.Errorf("生成应用数据密钥: %w", err)
	}
	return nil
}

func hasEncrypted(m *physical.Model) bool {
	if m == nil {
		return false
	}
	prefix := naming.AutoID(naming.AutoBlindIndex, "")
	for _, t := range m.Tables {
		for _, c := range t.Columns {
			if strings.HasPrefix(c.FieldID, prefix) {
				return true
			}
		}
	}
	return false
}
