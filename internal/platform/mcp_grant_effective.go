package platform

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// platform.mcp.grant.effective 是给管理界面「有效权限预览」用的只读能力（第 20.4.1、20.6.7 节）：
// 给定用户与目标（应用 key 或 ext:<prefix>），返回三层合并中的各层取值、生效 stage、合并后的 tool_filter
// 与命中的授权来源，避免管理员心算「三层取最严」。客户端策略仅在给出 clientId 时计算；
// 外部服务目标不受客户端策略与应用 stage 约束（只受 ext 授权）。

type mcpGrantEffectiveOut struct {
	UserID              uuid.UUID      `json:"userId"`
	Target              string         `json:"target"`
	AppStage            *string        `json:"appStage"`            // 应用目标：与运行时一致，未加载/未配置/非法时默认 readonly；ext 目标为 null
	AppStatus           *string        `json:"appStatus"`           // 平台 app 状态（active/disabled/...）；ext 目标为 null
	ClientStage         *string        `json:"clientStage"`         // 给出 clientId 时为策略 stage；否则 null
	ClientPolicyApplied bool           `json:"clientPolicyApplied"` // 是否计入客户端策略（未给 clientId / ext 目标为 false）
	GrantStage          string         `json:"grantStage"`
	EffectiveStage      string         `json:"effectiveStage"`
	Allow               []string       `json:"allow"` // null = 不限；[] = 全部不允许
	Deny                []string       `json:"deny"`
	HiddenMatches       int            `json:"hiddenMatches"` // org_admin 不可见的匹配授权数（仍参与生效值合并）
	Matches             []*mcpGrantOut `json:"matches"`
}

func (s *Service) mcpGrantEffectiveSpec() contract.CapabilitySpec {
	const stageEnum = `{"type":"string","enum":["off","readonly","write_confirm","write"]}`
	nullableStage := `{"type":["string","null"],"enum":["off","readonly","write_confirm","write",null]}`
	out := outSchema(`"userId":`+uuidType+`,"target":{"type":"string"},`+
		`"appStage":`+nullableStage+`,"appStatus":{"type":["string","null"]},"clientStage":`+nullableStage+`,"clientPolicyApplied":{"type":"boolean"},`+
		`"grantStage":`+stageEnum+`,"effectiveStage":`+stageEnum+`,`+
		`"allow":{"type":["array","null"],"items":{"type":"string"}},`+
		`"deny":{"type":"array","items":{"type":"string"}},`+
		`"hiddenMatches":{"type":"integer","minimum":0},`+
		`"matches":{"type":"array","items":`+mcpGrantItemOut+`}`,
		"userId", "target", "appStage", "appStatus", "clientStage", "clientPolicyApplied", "grantStage", "effectiveStage", "allow", "deny", "hiddenMatches", "matches")
	spec := querySpec("platform.mcp.grant.effective", "MCP 有效权限预览",
		"按用户与目标（应用 key 或 ext:<前缀>）计算 MCP 实际生效阶段：min(应用 stage, 客户端策略 stage, 所有匹配访问限制的 max_stage)，"+
			"并返回合并后的 tool_filter（allow 交集/deny 并集）与命中的访问限制来源。应用目标的 appStage 按运行时默认（未加载/未配置时 readonly）参与计算，appStatus 为平台 app 状态；"+
			"未给 clientId 时 clientStage 为 null 且 clientPolicyApplied=false（effectiveStage 不含客户端策略，仅为上限）；给出 clientId 时才计入客户端策略（策略损坏按 off）。"+
			"外部服务（ext:）只受 ext 访问限制约束，appStage/appStatus/clientStage 为 null。访问限制只收紧：无匹配访问限制时 grantStage 为 write（不收紧），effectiveStage 取应用/客户端策略阶段（外部服务为 write，默认可用）。"+
			"分级管理员（org_admin）只能预览管理范围内用户的外部服务访问限制；matches 只展示其可见的 ext 访问限制，其余参与生效值的访问限制计入 hiddenMatches。",
		prop("userId", uuidType)+","+prop("app", `{"type":"string","minLength":1,"maxLength":64,"description":"应用 key 或 ext:<外部服务前缀>"}`)+","+
			prop("clientId", `{"type":"string","minLength":1,"maxLength":200,"description":"可选：MCP 客户端 ID；给出时计算客户端策略 stage"}`),
		out, s.mcpGrantEffective,
		ex("预览张三对 CRM 的生效权限", `{"userId":"`+exUserZhang+`","app":"crm"}`,
			`{"userId":"`+exUserZhang+`","target":"crm","appStage":"readonly","appStatus":"active","clientStage":null,"clientPolicyApplied":false,"grantStage":"readonly","effectiveStage":"readonly","allow":null,"deny":[],"hiddenMatches":0,`+
				`"matches":[{"id":"`+exMCPGrant+`","subjectType":"user","subjectId":"`+exUserZhang+`","subjectName":"张三","includeSubDepartments":false,"app":"crm","maxStage":"readonly","toolFilter":null,"createdBy":"`+exAdminUser+`","createdAt":"2026-12-14T08:00:00Z"}]}`))
	return spec
}

func (s *Service) mcpGrantEffective(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		UserID   uuid.UUID `json:"userId"`
		App      string    `json:"app"`
		ClientID string    `json:"clientId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.UserID == uuid.Nil {
		return nil, validation("userId", reasonRequired, "userId 必填")
	}
	if in.App == "" {
		return nil, validation("app", reasonRequired, "app 必填（应用 key 或 ext:<前缀>）")
	}
	isExt := strings.HasPrefix(in.App, grantTargetExt)
	if !isExt && !grantAppKeyRe.MatchString(in.App) && !grantExtRe.MatchString(in.App) {
		return nil, validation("app", reasonInvalid, "app 必须是应用 key（小写字母数字）或 ext:<外部服务前缀>")
	}
	if !isExt {
		isExt = grantExtRe.MatchString(in.App)
	}
	out := mcpGrantEffectiveOut{UserID: in.UserID, Target: in.App, Matches: []*mcpGrantOut{}}
	var limit GrantLimitInfo
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		sc, admin, err := grantAdminScope(ctx, tx, c)
		if err != nil {
			return err
		}
		if !admin {
			if !isExt {
				return errOutOfScope()
			}
			if err := sc.checkUserVisible(ctx, tx, in.UserID); err != nil {
				return err
			}
		}
		if err := checkGrantTargetExists(ctx, tx, in.App); err != nil {
			return err
		}
		var userOK bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.users WHERE id = $1)`, in.UserID).Scan(&userOK); err != nil {
			return err
		}
		if !userOK {
			return validation("userId", reasonNotFound, "用户不存在")
		}
		// 应用 stage 与状态（仅应用目标）：与运行时 AppStates 一致，快照未加载 / 未配置 / 非法时默认 readonly。
		if !isExt {
			appStage := StageReadonly
			if s.d.Apps != nil {
				if st, _, ok := s.d.Apps.MCPSettings(in.App); ok {
					if _, valid := stageRank[st]; valid {
						appStage = st
					}
				}
			}
			out.AppStage = ptrString(appStage)
			var appStatus string
			if err := tx.QueryRow(ctx, `SELECT status FROM platform.app WHERE key = $1`, in.App).Scan(&appStatus); err != nil {
				return fmt.Errorf("读取应用状态: %w", err)
			}
			out.AppStatus = ptrString(appStatus)
		}
		// 客户端策略（仅应用目标且给出 clientId 时；未配置策略时 clientStage 为 write）。
		if !isExt && in.ClientID != "" {
			out.ClientPolicyApplied = true
			raw, err := store.GetSetting(ctx, tx, SettingClientPolicy)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return fmt.Errorf("读取客户端策略: %w", err)
			}
			pol := map[string]ClientPolicy{}
			if len(raw) > 0 && string(raw) != "null" {
				parsed, perr := ParseClientPolicy(raw)
				if perr != nil {
					// 策略损坏时与运行时一致：按全部关闭处理（安全默认）。
					out.ClientStage = ptrString(StageOff)
				} else {
					pol = parsed
				}
			}
			if out.ClientStage == nil {
				out.ClientStage = ptrString(clientStage(pol, in.ClientID, in.App))
			}
		}
		// 命中的授权来源与生效值来自同一查询/同一事务快照；org_admin 仅展示其可见的 ext 授权，
		// 其余参与生效值合并的授权只计数（hiddenMatches）。
		matches, err := queryMatchingGrants(ctx, tx, in.UserID, in.App)
		if err != nil {
			return fmt.Errorf("读取匹配授权: %w", err)
		}
		if limit, err = mergeGrantLimits(matches); err != nil {
			return err
		}
		for _, g := range matches {
			if admin {
				out.Matches = append(out.Matches, g)
				continue
			}
			visible, verr := grantVisibleToOrgAdmin(ctx, tx, sc, g)
			if verr != nil {
				return verr
			}
			if visible {
				out.Matches = append(out.Matches, g)
			} else {
				out.HiddenMatches++
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out.GrantStage = limit.Stage
	out.Allow = limit.Allow
	out.Deny = limit.Deny
	if out.Deny == nil {
		out.Deny = []string{}
	}
	effective := limit.Stage
	if out.AppStage != nil {
		effective = MinStage(effective, *out.AppStage)
	}
	if out.ClientStage != nil {
		effective = MinStage(effective, *out.ClientStage)
	}
	out.EffectiveStage = effective
	return result(out), nil
}

// grantVisibleToOrgAdmin 报告某条匹配授权是否在 org_admin 的 list/get 可见范围内：
// 仅 ext:<prefix> 目标 + 主体在其管理范围内（用户全部部门在范围内、组归属与全部成员在范围内、部门在范围内）。
// 全局授权、范围外主体/组授权对 org_admin 不可见（只计入 hiddenMatches）。
func grantVisibleToOrgAdmin(ctx context.Context, tx pgx.Tx, sc *orgScope, g *mcpGrantOut) (bool, error) {
	if g.App == nil || !strings.HasPrefix(*g.App, grantTargetExt) {
		return false, nil
	}
	if err := checkGrantSubjectScope(ctx, tx, sc, g.SubjectType, g.SubjectID); err != nil {
		var ce *contract.Error
		if errors.As(err, &ce) && (ce.Code == contract.CodeForbidden || ce.Code == contract.CodeNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func ptrString(s string) *string { return &s }
