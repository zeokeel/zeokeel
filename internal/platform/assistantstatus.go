package platform

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// assistantStatusSpecs：platform.assistant.status（v2）——平台级的 AI 构建助手是否已配置，供工作台决定是否显示 "描述需求" 入口。
// 只返回 {configured, personal}，不返回模型名等配置（应用级 <app>.assistant.status 另返回 model）。
// personal（workbench，向后兼容扩展）：个人助理是否可用——总开关关闭为 disabled，模型未配置为 not_configured。
func (s *Service) assistantStatusSpecs() []contract.CapabilitySpec {
	sp := querySpec("platform.assistant.status", "AI 构建助手是否可用",
		"返回 AI 构建助手是否已启用且模型参数完整（configured），以及个人助理是否可用（personal）。未配置时界面以模板库与分步搭建为新建应用的主入口。",
		"", outSchema(`"configured":{"type":"boolean"},"personal":{"type":"object","properties":{"available":{"type":"boolean"},"reason":{"type":"string","enum":["disabled","not_configured"]},"seesImages":{"type":"boolean","description":"个人助理当前选用的模型是否支持读图（ADR-430）"}},"required":["available"]}`, "configured"), s.assistantStatus,
		ex("查询", `{}`, ""))
	sp.Expose = contract.Exposure{UI: true}
	sp.Tier = contract.TierHidden
	return []contract.CapabilitySpec{sp}
}

func (s *Service) assistantStatus(ctx context.Context, _ *contract.Call) (*contract.Result, error) {
	ok := false
	if s.d.AssistantConfigured != nil {
		var err error
		if ok, err = s.d.AssistantConfigured(ctx); err != nil {
			return nil, err
		}
	}
	text := "助手未配置"
	if ok {
		text = "助手已配置"
	}
	personal := map[string]any{"available": true}
	// seesImages（ADR-430）：读不到时省略（界面按能看图处理提示），不影响可用性判断。
	if ok && !s.AssistantDisabled() && s.d.DB != nil {
		if sees, err := s.PersonalModelSeesImages(ctx); err == nil {
			personal["seesImages"] = sees
		} else if s.d.Logger != nil {
			s.d.Logger.WarnContext(ctx, "读取个人助理模型的读图能力失败", "err", err)
		}
	}
	switch {
	case s.AssistantDisabled():
		personal = map[string]any{"available": false, "reason": "disabled"}
	case !ok:
		personal = map[string]any{"available": false, "reason": "not_configured"}
	}
	return &contract.Result{Value: map[string]any{"configured": ok, "personal": personal}, Text: text}, nil
}

// PersonalModelSeesImages 报告个人助理用途（personal）当前选用的模型是否支持读图（ADR-430）。
func (s *Service) PersonalModelSeesImages(ctx context.Context) (bool, error) {
	var sees bool
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		m, err := ResolveAIModelTx(ctx, tx, "personal", "", s.d.Now())
		if err != nil {
			return err
		}
		if m == nil {
			if m, err = defaultAIModelTx(ctx, tx); err != nil {
				return err
			}
		}
		sees = m.SupportsVision()
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("读取个人助理模型: %w", err)
	}
	return sees, nil
}
