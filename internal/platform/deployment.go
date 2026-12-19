package platform

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 部署环境标识（ADR-097）：开发、测试、正式三套部署各自设置，控制台顶栏与应用站点显示，防止在错误的环境中操作。
const (
	SettingEnvLabel = "deployment.env_label" // 例如 "测试环境"；空串或未设置时不显示
	SettingEnvColor = "deployment.env_color" // 预设色名或 #RRGGBB；未设置时界面取默认色
)

// maxEnvLabelRunes 是环境标识的最大字数。
const maxEnvLabelRunes = 20

// envColors 是环境标识可用的预设色名（与界面标签颜色一致）。
// bounded: 只读常量表，初始化后不再写入。
var envColors = map[string]bool{"red": true, "orange": true, "gold": true, "green": true, "cyan": true, "blue": true, "purple": true, "gray": true}

var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// validateDeploymentSetting 校验环境标识设置；handled 为 false 表示不是这两个键。
func validateDeploymentSetting(key string, v any) (handled bool, msg string) {
	switch key {
	case SettingEnvLabel:
		s, ok := v.(string)
		if !ok || utf8.RuneCountInString(s) > maxEnvLabelRunes {
			return true, "必须是不超过 20 个字的文本"
		}
	case SettingEnvColor:
		s, ok := v.(string)
		if !ok || (s != "" && !envColors[s] && !hexColor.MatchString(s)) {
			return true, "必须是 red、orange、gold、green、cyan、blue、purple、gray 之一或 #RRGGBB"
		}
	default:
		return false, ""
	}
	return true, ""
}

func (s *Service) deploymentSpecs() []contract.CapabilitySpec {
	info := querySpec("platform.deployment.info", "部署环境标识",
		"返回本部署的环境标识（envLabel，例如 测试环境）与颜色（envColor），控制台顶栏与应用站点据此提示当前环境；未设置时为空串。"+
			"publicUrl 为站点地址（server.public_url），控制台据此显示 MCP 接入地址。",
		"", outSchema(`"envLabel":{"type":"string"},"envColor":{"type":"string"},"publicUrl":{"type":"string"}`, "envLabel", "envColor"), s.deploymentInfo,
		ex("读取环境标识", `{}`, ""))
	uiOnly(&info)
	info.Tier = contract.TierCore
	return []contract.CapabilitySpec{info}
}

func (s *Service) deploymentInfo(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	out := map[string]any{"envLabel": "", "envColor": "", "publicUrl": strings.TrimSuffix(s.d.PublicURL, "/")}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		all, err := store.ListSettings(ctx, tx)
		if err != nil {
			return err
		}
		for key, field := range map[string]string{SettingEnvLabel: "envLabel", SettingEnvColor: "envColor"} {
			var v string
			if raw, ok := all[key]; ok && json.Unmarshal(raw, &v) == nil {
				out[field] = v
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}
