package platform

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 组织没有开通（如钉钉「CLI 访问管理」）时，员工在授权弹窗里一键通知管理员（第 23.5.7.3 节，ADR-404）：
// 给平台管理员发站内通知，点开进入连接器目录；同一员工同一连接器 24 小时内只发一次。

const connectorNotifyAdminWindow = 24 * time.Hour

func (s *Service) connectorNotifySpec() contract.CapabilitySpec {
	sp := mutationSpec("platform.connector.auth.notify_admin", "通知管理员开通连接器",
		"公司还没有开通某个连接器的访问（如钉钉命令行访问）时，通知平台管理员处理；24 小时内重复通知不再发送。", contract.RiskLow, false,
		connectorNameIn, outSchema(`"sent":{"type":"boolean"}`, "sent"), []string{"name"}, s.connectorNotifyAdmin,
		ex("通知管理员开通钉钉", `{"name":"demo"}`, ""))
	uiOnly(&sp)
	return sp
}

func (s *Service) connectorNotifyAdmin(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	m, _, _, err := s.connectorAuthTarget(ctx, c, in.Name)
	if err != nil {
		return nil, err
	}
	me := c.Principal.UserID
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		var who string
		if err := tx.QueryRow(ctx, agentConnQ("user_display_name"), me).Scan(&who); err != nil {
			return nil, fmt.Errorf("读取员工姓名: %w", err)
		}
		now := s.d.Now()
		title := "有员工想用" + m.Title + "连接器，需要你开通"
		body := who + "想让助理使用" + m.Title + "，但公司" + m.Title + "还没有开通相应的访问。请到「连接器」查看开通说明（如钉钉需在开发者后台开启「CLI 访问管理」）。"
		var recent bool
		if err := tx.QueryRow(ctx, agentConnQ("notify_admin_recent"), title, body, now.Add(-connectorNotifyAdminWindow)).Scan(&recent); err != nil {
			return nil, fmt.Errorf("检查是否已通知: %w", err)
		}
		sum := map[string]any{"name": in.Name}
		if recent {
			return &outcome{Value: map[string]any{"sent": false}, Ident: sum, Summary: sum}, nil
		}
		rows, err := tx.Query(ctx, agentConnQ("platform_admins"))
		if err != nil {
			return nil, err
		}
		admins, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return nil, err
		}
		for _, uid := range admins {
			if _, err := tx.Exec(ctx, agentConnQ("notify_admin_insert"), s.d.NewID(), uid, title, body, now); err != nil {
				return nil, fmt.Errorf("写开通提醒通知: %w", err)
			}
		}
		sum["admins"] = len(admins)
		return &outcome{Value: map[string]any{"sent": len(admins) > 0}, Ident: sum, Summary: sum}, nil
	})
}
