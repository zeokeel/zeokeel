package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 自动注入的【当前信息】（ADR-502）：今天日期、星期、时间、时区，员工姓名、部门、公司、身份与应用角色、界面语言；
// 员工不用在守则里写。

// agentPromptVars 是一回合的当前信息。Now 取任务开始的时间（同一任务内不变，不破坏模型的提示缓存）。
type agentPromptVars struct {
	UserName   string
	Department string
	Company    string
	// Roles 是员工的身份与应用角色（"应用构建者""客户关系管理：销售"），没有时为空。
	Roles []string
	// Language 是员工在偏好里选的界面语言（"中文（简体）""English"），没选过时为空。
	Language string
	Now      time.Time
	Loc      *time.Location
}

var agentWeekdays = [...]string{"星期日", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六"}

// agentCurrentInfo 是人设段末尾的【当前信息】；没有时间时为空。
func agentCurrentInfo(v agentPromptVars) string {
	if v.Now.IsZero() {
		return ""
	}
	loc := v.Loc
	if loc == nil {
		loc = time.Local
	}
	local := v.Now.In(loc)
	_, off := local.Zone()
	sign := "+"
	if off < 0 {
		sign, off = "-", -off
	}
	tz := fmt.Sprintf("UTC%s%02d:%02d", sign, off/3600, off%3600/60)
	line := "\n【当前信息】今天是 " + local.Format("2006-01-02") + " " + agentWeekdays[local.Weekday()] + " " + local.Format("15:04") +
		"（员工发出这次请求的时间，时区 " + tz + "）；“今天”“明天”“本周”“月底”等按这个时间理解。"
	if v.UserName != "" {
		line += "员工：" + v.UserName
		if v.Department != "" {
			line += "（" + v.Department + "）"
		}
		line += "。"
	}
	if v.Company != "" && v.Company != v.Department {
		line += "公司：" + v.Company + "。"
	}
	if len(v.Roles) > 0 {
		line += "身份：" + strings.Join(v.Roles, "；") + "（只说明员工是谁，权限以平台校验为准）。"
	}
	if v.Language != "" {
		line += "界面语言：" + v.Language + "（员工用别的语言提问时按提问的语言回答）。"
	}
	return line + "\n"
}

// agentLanguageNames 是界面语言代码的显示名。bounded: 只读常量表。
var agentLanguageNames = map[string]string{"zh-CN": "中文（简体）", "en-US": "English"}

// loadAgentPromptVarsTx 读取员工姓名与主部门（没有部门时为空）；时间取任务开始时（没有时取当前时间）。
func (s *Service) loadAgentPromptVarsTx(ctx context.Context, tx pgx.Tx, task *Task) (agentPromptVars, error) {
	v := agentPromptVars{Now: task.CreatedAt, Loc: s.billingLoc()}
	if v.Now.IsZero() {
		v.Now = s.d.Now()
	}
	err := tx.QueryRow(ctx, memoryQ("agent_prompt_user"), task.UserID).Scan(&v.UserName, &v.Department, &v.Company)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return v, fmt.Errorf("读取当前信息: %w", err)
	}
	prefs, err := loadPreferences(ctx, tx, task.UserID, false)
	if err != nil {
		return v, fmt.Errorf("读取界面语言: %w", err)
	}
	var lang string
	if json.Unmarshal(prefs["locale"], &lang) == nil && lang != "" {
		if n, ok := agentLanguageNames[lang]; ok {
			v.Language = n
		} else {
			v.Language = lang
		}
	}
	return v, nil
}

// agentRoleSummary 是员工的平台身份与各应用的角色（"应用构建者"、"客户关系管理：销售、业务管理员"）。
// 读取失败时返回空（不影响本回合）。
func (s *Service) agentRoleSummary(ctx context.Context, user uuid.UUID) []string {
	var out []string
	if sub, err := s.Subject(ctx, user); err == nil {
		for _, r := range platformRoleTitles {
			if slices.Contains(sub.PlatformRoles, r.Role) {
				out = append(out, r.Title)
			}
		}
	}
	apps, err := s.myPermApps(ctx, user)
	if err != nil {
		return out
	}
	for _, a := range apps {
		titles := make([]string, 0, len(a.Roles))
		for _, r := range a.Roles {
			if r.Title != "" {
				titles = append(titles, r.Title)
			}
		}
		if len(titles) > 0 {
			out = append(out, a.Name+"："+strings.Join(titles, "、"))
		}
	}
	return out
}
