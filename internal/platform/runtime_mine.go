package platform

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// platform.runtime.mine：员工自助查看本人的运行环境（ADR-188）。
//
// 设计取向：员工关心的是「助理还能不能替我跑命令」「工作区还剩多少空间」，不是 hostUid/基础镜像这些技术细节；
// 因此输出只有可用性、工作区用量与活跃会话的到期时间。运行时未启用时不报错，返回 enabled=false 与业务化原因，
// 让界面显示说明而不是错误页。

// runtimeMineFreshness 是员工查看时可接受的用量缓存年龄（过旧则当场测量）。
const runtimeMineFreshness = time.Minute

func runtimeMineOut() string {
	ws := outSchema(`"usedMB":{"type":"integer","minimum":0},"limitMB":{"type":"integer","minimum":0},"full":{"type":"boolean"}`, "usedMB", "limitMB", "full")
	item := outSchema(`"id":`+uuidType+`,"sessionId":`+uuidType+`,"state":`+runtimeStateEnum+`,"lastActiveAt":`+dateTime+`,"expiresAt":`+dateTime+
		`,"usedMB":{"type":"integer","minimum":0},"limitMB":{"type":"integer","minimum":0}`,
		"id", "sessionId", "state", "lastActiveAt", "expiresAt", "limitMB")
	lim := outSchema(runtimeLimitItemProps, "cpuMillis", "memoryMB", "workspaceMB")
	return outSchema(`"enabled":{"type":"boolean"},"reason":{"type":"string"},"workspace":`+ws+`,"limits":`+lim+`,"runtimes":{"type":"array","items":`+item+`}`,
		"enabled", "workspace", "limits", "runtimes")
}

func (s *Service) runtimeMine(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if c == nil || c.Principal == nil || c.Principal.UserID == uuid.Nil {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "未认证")
	}
	me := c.Principal.UserID
	eng := s.runtimeEngine()
	// 本人生效的资源限额（ADR-462）；workspace.limitMB 是工作区上限（不含会话临时空间）。
	eff, lerr := s.RuntimeLimitsFor(ctx, me)
	if lerr != nil {
		s.d.Logger.WarnContext(ctx, "读取资源限额失败，按默认值展示", "err", lerr)
	}
	limit := eff.DiskMB
	out := map[string]any{"enabled": false, "runtimes": []any{}, "limits": limitsOut(eff),
		"workspace": map[string]any{"usedMB": 0, "limitMB": limit, "full": false}}
	if eng == nil {
		out["reason"] = "管理员尚未开启助理运行环境，助理暂时只能对话和调用应用功能，不能执行命令"
		return result(out), nil
	}
	if st := eng.Settings(); !st.Enabled {
		out["reason"] = "助理运行环境当前不可用，助理暂时只能对话和调用应用功能；请联系管理员处理"
		return result(out), nil
	}
	out["enabled"] = true

	// 只列对话的运行时：员工的 MCP 运行时（purpose = mcp，ADR-414）不对应对话，在连接卡片上看状态
	var active []*UserRuntime
	var latest *UserRuntime
	err := s.runtimeTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+runtimeSelectCols+` FROM platform.user_runtime
WHERE user_id = $1 AND purpose = 'session' AND state IN ('creating','running','resetting') ORDER BY last_active_at DESC, id`, me)
		if err != nil {
			return fmt.Errorf("读取本人运行时: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			rt, e := scanRuntimeRow(rows)
			if e != nil {
				return e
			}
			active = append(active, rt)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(active) > 0 {
			return nil
		}
		rt, e := scanRuntimeRow(tx.QueryRow(ctx, `SELECT `+runtimeSelectCols+` FROM platform.user_runtime
WHERE user_id = $1 AND purpose = 'session' ORDER BY last_active_at DESC, id LIMIT 1`, me))
		latest = rt // 没有任何运行时行时为 nil
		return e
	})
	if err != nil {
		return nil, err
	}

	items := make([]any, 0, len(active))
	var wsBytes int64
	wsLimit := limit
	measured := false
	var best RuntimeDiskUsage // 用量最大的活跃运行时（镜像模式下带 Hard/AvailBytes，用于判断已满）
	for _, rt := range active {
		item := map[string]any{
			"id": rt.ID.String(), "sessionId": rt.SessionID.String(), "state": string(rt.State),
			"lastActiveAt": rt.LastActiveAt.UTC(), "expiresAt": rt.ExpiresAt.UTC(), "limitMB": limit,
		}
		if u, uerr := s.runtimeDiskUsage(ctx, eng, rt, runtimeMineFreshness); uerr == nil {
			item["usedMB"] = u.UsedMB()
			if !measured || u.UsedBytes > wsBytes {
				wsBytes, measured = u.UsedBytes, true
				best = u
			}
		}
		items = append(items, item)
	}
	if !measured && latest != nil && latest.WorkspaceDir != "" {
		// 没有活跃会话：只统计用户级 workspace（会话可写层已随会话销毁）。
		if n, _, uerr := eng.PathUsage(ctx, latest.WorkspaceDir); uerr == nil {
			wsBytes = n
		}
	}
	u := RuntimeDiskUsage{UsedBytes: wsBytes, LimitMB: wsLimit}
	if measured {
		u = best
		u.LimitMB = wsLimit
	}
	out["workspace"] = map[string]any{"usedMB": u.UsedMB(), "limitMB": wsLimit, "full": u.Full()}
	out["runtimes"] = items
	return result(out), nil
}
