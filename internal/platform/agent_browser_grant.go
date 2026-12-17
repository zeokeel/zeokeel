package platform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// 助理首次操作某个网站的授权（ADR-293，第 20.6.5 节）：
//   - browser_run_script 遇到本任务尚未授权的站点 → 问题卡 approve_browser_<站点哈希>（kind = browser_grant），
//     任务转 waiting_user（8 小时），等待通知标题 "助理想在 <站点> 上操作你的浏览器，需要你允许"；
//   - 员工回答 "允许在这个网站操作" → 站点记入 agent_task.used.browserGrants（库中持久化，跨实例有效）；
//     之后执行脚本时以 BrowserEvaluate.Granted 交给浏览器桥，桥写 browser_grant 审计后执行，不再二次确认。

const (
	agentBrowserGrantPrefix = "approve_browser_"
	agentBrowserGrantYes    = "允许在这个网站操作"
	agentBrowserGrantNo     = "不允许"
)

// agentBrowserWait 是浏览器工具要求先问员工时的问题卡。
type agentBrowserWait struct {
	QuestionID string
	Questions  []map[string]any
}

func agentBrowserGrantID(origin string) string {
	h := sha256.Sum256([]byte(strings.ToLower(origin)))
	return agentBrowserGrantPrefix + hex.EncodeToString(h[:8])
}

// agentBrowserGrantQuestion 构造站点授权问题卡（不含脚本原文；站点、页面标题与目的给员工判断）。
func agentBrowserGrantQuestion(origin, title, purpose string) *agentBrowserWait {
	site := agentBrowserSite(origin)
	text := "助理想在 " + site + " 上操作你的浏览器（使用你的登录状态）"
	if p := strings.TrimSpace(purpose); p != "" {
		text += "，用来" + truncateAgentRunes(p, 80)
	}
	text += "。允许后，本次任务里助理可以在这个网站上读取页面；提交、修改类请求仍会逐条请你确认。"
	id := agentBrowserGrantID(origin)
	q := map[string]any{
		"id": id, "text": text, "kind": "browser_grant", "site": site, "origin": origin,
		"options": []string{agentBrowserGrantYes, agentBrowserGrantNo},
	}
	if t := strings.TrimSpace(title); t != "" {
		q["pageTitle"] = truncateAgentRunes(t, 120)
	}
	if p := strings.TrimSpace(purpose); p != "" {
		q["purpose"] = truncateAgentRunes(p, 200)
	}
	return &agentBrowserWait{QuestionID: id, Questions: []map[string]any{q}}
}

// taskBrowserGrants 返回任务已授权的站点（agent_task.used.browserGrants）。
func taskBrowserGrants(task *Task) []string {
	if task == nil || len(bytes.TrimSpace(task.Used)) == 0 {
		return nil
	}
	var m struct {
		Grants []string `json:"browserGrants"`
	}
	_ = json.Unmarshal(task.Used, &m)
	return m.Grants
}

// taskBrowserGranted 报告任务是否已获员工允许在该站点操作。
func taskBrowserGranted(task *Task, origin string) bool {
	return origin != "" && slices.Contains(taskBrowserGrants(task), strings.ToLower(origin))
}

// recordBrowserGrantTx 在员工回答 approve_browser_* 问题时记录授权（回答 "允许在这个网站操作" 时）。
// 站点取自同一问题卡（任务最近一次 tool_result 的第一个问题），问题 ID 必须与等待 ID 一致。
func (s *Service) recordBrowserGrantTx(ctx context.Context, tx pgx.Tx, task *Task, answers map[string]json.RawMessage) error {
	if task.WaitingFor == nil || !strings.HasPrefix(task.WaitingFor.ID, agentBrowserGrantPrefix) {
		return nil
	}
	var v any
	if json.Unmarshal(answers[task.WaitingFor.ID], &v) != nil {
		return nil
	}
	yes := false
	switch a := v.(type) {
	case string:
		yes = a == agentBrowserGrantYes
	case []any:
		for _, x := range a {
			if sx, ok := x.(string); ok && sx == agentBrowserGrantYes {
				yes = true
			}
		}
	}
	if !yes {
		return nil
	}
	var raw []byte
	err := tx.QueryRow(ctx, agentNotifyQ("wait_question"), task.ID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取站点授权问题: %w", err)
	}
	var q struct {
		ID     string `json:"id"`
		Origin string `json:"origin"`
	}
	if json.Unmarshal(raw, &q) != nil || q.ID != task.WaitingFor.ID || agentBrowserGrantID(q.Origin) != q.ID {
		return nil
	}
	m := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(task.Used)) > 0 {
		_ = json.Unmarshal(task.Used, &m)
	}
	var grants []string
	_ = json.Unmarshal(m["browserGrants"], &grants)
	origin := strings.ToLower(q.Origin)
	if !slices.Contains(grants, origin) {
		grants = append(grants, origin)
	}
	b, _ := json.Marshal(grants)
	m["browserGrants"] = b
	out, _ := json.Marshal(m)
	if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET used = $2::jsonb WHERE id = $1`, task.ID, string(out)); err != nil {
		return fmt.Errorf("记录站点授权: %w", err)
	}
	return nil
}
