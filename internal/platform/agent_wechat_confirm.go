package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 在微信里完成确认（第 21.12.5 节、第 23.5.5 节，ADR-389、390；推翻 ADR-304 的确认部分）：
//   - 任务进入等待确认 / 命令审批时，推送摘要与回复说明，并在 agent_wechat_pending 登记编号；
//   - 员工回复词表里的词（可带编号、"全部"）即决定，与平台同一状态转换（decided_via = wechat）；
//   - 其他文字作废最近一条，作为新指示交给助理；过期 / 已在平台处理的给出说明；
//   - 入站处理中 "有待确认" 优先于 "有待回答的提问"。

//go:embed agent_wechat_confirm.sql
var wechatConfirmSQLText string

var wechatConfirmSQL = parseNamedSQL(wechatConfirmSQLText)

func wechatConfirmQ(name string) string {
	return namedQ(wechatConfirmSQL, "agent_wechat_confirm.sql", name)
}

const (
	wechatPendingConfirmation = "confirmation"
	wechatPendingCommand      = "command"
	// wechatRecentClosed：没有待确认时，这段时间内关闭的项仍会对 "同意" 给出 "已过期 / 已处理" 的说明。
	wechatRecentClosed = 24 * time.Hour
)

// 词表（去掉空白和标点后精确匹配）。"允许 / 不允许" 与平台命令审批按钮的用词一致。
var (
	// bounded: 只读常量表，初始化后不再写入。
	wechatApproveWords = map[string]bool{"同意": true, "确认": true, "可以": true, "发送": true, "好": true, "ok": true, "允许": true}
	// bounded: 只读常量表，初始化后不再写入。
	wechatRejectWords = map[string]bool{"不同意": true, "取消": true, "不发": true, "拒绝": true, "不允许": true}
)

// wechatDecision 是一条回复解析出的决定。No > 0 指定编号；All 作用于全部。
type wechatDecision struct {
	Approve bool
	No      int
	All     bool
}

// parseWechatDecision 解析员工的回复是否是确认决定。
func parseWechatDecision(text string) (wechatDecision, bool) {
	var b strings.Builder
	for _, r := range strings.ToLower(text) {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		b.WriteRune(r)
	}
	s := b.String()
	var d wechatDecision
	if rest, ok := strings.CutPrefix(s, "全部"); ok {
		s, d.All = rest, true
	} else if rest, ok := strings.CutSuffix(s, "全部"); ok {
		s, d.All = rest, true
	}
	if !d.All {
		// 末尾编号："同意2"、"同意第2项"、"同意第2条"
		i := len(s)
		for i > 0 && s[i-1] >= '0' && s[i-1] <= '9' {
			i--
		}
		digits := s[i:]
		head := s[:i]
		if digits == "" {
			if t, ok := strings.CutSuffix(head, "项"); ok {
				head = t
			} else if t, ok := strings.CutSuffix(head, "条"); ok {
				head = t
			}
			j := len(head)
			for j > 0 && head[j-1] >= '0' && head[j-1] <= '9' {
				j--
			}
			if j < len(head) && strings.HasSuffix(head[:j], "第") {
				digits, head = head[j:], strings.TrimSuffix(head[:j], "第")
			}
		} else {
			head = strings.TrimSuffix(head, "第")
		}
		if digits != "" {
			n, err := strconv.Atoi(digits)
			if err != nil || n <= 0 {
				return wechatDecision{}, false
			}
			d.No = n
		}
		s = head
	}
	switch {
	case wechatApproveWords[s]:
		d.Approve = true
	case wechatRejectWords[s]:
	default:
		return wechatDecision{}, false
	}
	return d, true
}

// wechatPending 是一项已推送到微信、等员工决定的确认或命令审批。
type wechatPending struct {
	ID     uuid.UUID
	No     int
	Kind   string
	Ref    string
	TaskID uuid.UUID
	Title  string
}

// wechatReplyHint 是摘要末尾的回复说明。
func wechatReplyHint(action string) string {
	if action == "" {
		action = "执行"
	}
	return "回复\"同意\"" + action + "，回复\"取消\"不" + action + "；想改就直接说。"
}

// wechatConfirmPushTx 为进入等待的确认 / 命令审批生成微信摘要并登记编号；不是这两类时 ok = false（走原有提示）。
func (s *Service) wechatConfirmPushTx(ctx context.Context, tx pgx.Tx, b *wechatBinding, task *Task, w *WaitingFor, path string) (string, bool, error) {
	var kind, ref, title, body string
	switch {
	case w.Type == WaitingConfirmation || w.Type == WaitingApproval:
		id, err := uuid.Parse(w.ID)
		if err != nil {
			return "", false, nil
		}
		conf, err := getConfirmation(ctx, tx, id, false)
		if err != nil {
			return "", false, fmt.Errorf("读取待确认: %w", err)
		}
		if conf == nil || conf.Status != ConfirmationPending || conf.UserID != task.UserID || conf.ClientID != "agent:"+task.ID.String() {
			return "", false, nil
		}
		if conf.RequiresReauth { // 需要重新认证：只能回平台
			return s.withLink("助理需要你确认一项操作，这项需要在平台验证身份后确认", "打开确认", path), true, nil
		}
		kind, ref = wechatPendingConfirmation, conf.ID.String()
		title, body = s.wechatConfirmationSummaryTx(ctx, tx, conf, path)
	case w.Type == WaitingUser && strings.HasPrefix(w.ID, agentBashApprovePrefix):
		var cmd, reason string
		if err := tx.QueryRow(ctx, wechatConfirmQ("wait_command"), task.ID).Scan(&cmd, &reason); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return "", false, fmt.Errorf("读取命令审批: %w", err)
		}
		kind, ref, title = wechatPendingCommand, w.ID, "执行一条命令"
		body = "助理想执行一条命令，需要你允许：\n" + truncRunes(cmd, 200)
		if reason = strings.TrimSpace(reason); reason != "" {
			body += "\n" + reason
		}
		body += "\n" + wechatReplyHint("执行")
		body = s.withLink(body, "在平台查看", path)
	default:
		return "", false, nil
	}
	now := s.d.Now()
	open, err := s.wechatOpenPendingTx(ctx, tx, b, now)
	if err != nil {
		return "", false, err
	}
	if _, err := tx.Exec(ctx, wechatConfirmQ("pending_insert"), s.d.NewID(), b.ID, b.UserID, kind, ref, task.ID, truncRunes(title, 80), now); err != nil {
		return "", false, fmt.Errorf("登记微信待确认: %w", err)
	}
	var no int
	if err := tx.QueryRow(ctx, wechatConfirmQ("pending_no"), b.ID, kind, task.ID, ref).Scan(&no); err != nil {
		return "", false, fmt.Errorf("读取待确认编号: %w", err)
	}
	total := len(open)
	if !slicesContainsRef(open, kind, task.ID, ref) {
		total++
	}
	if total >= 2 {
		body = fmt.Sprintf("【第 %d 项待确认】\n%s\n现在有 %d 项待确认：回复\"同意 %d\"只处理这一项，回复\"全部同意\"处理全部。", no, body, total, no)
	}
	return body, true, nil
}

func slicesContainsRef(list []wechatPending, kind string, task uuid.UUID, ref string) bool {
	for _, p := range list {
		if p.Kind == kind && p.TaskID == task && p.Ref == ref {
			return true
		}
	}
	return false
}

// wechatConfirmationSummaryTx 返回确认的标题与微信摘要（做什么、对象、内容要点、回复说明、链接）。
func (s *Service) wechatConfirmationSummaryTx(ctx context.Context, tx pgx.Tx, conf *PendingConfirmation, path string) (string, string) {
	if conf.Kind == ConfirmationKindBatch {
		a, err := parseBatchArgs(conf.Args)
		if err != nil {
			return "一批操作", s.withLink("助理需要你确认一批操作", "在平台查看", path)
		}
		lines := []string{"助理要" + a.Title}
		names := make([]string, 0, 3)
		for i, it := range a.Items {
			if i < 3 {
				names = append(names, it.Target)
			}
		}
		who := strings.Join(names, "、")
		if len(a.Items) > 3 {
			who += fmt.Sprintf(" 等 %d 人", len(a.Items))
		}
		label := "对象"
		if a.action() == "发送" {
			label = "发给"
		}
		lines = append(lines, label+"："+who)
		main := mainBatchContent(a.Items)
		long := len(a.Items) > 3
		if main != "" {
			c := strings.Join(strings.Fields(main), " ")
			if r := []rune(c); len(r) > 60 {
				c, long = string(r[:60])+"…", true
			}
			lines = append(lines, "内容："+c)
		}
		differ := 0
		for _, it := range a.Items {
			if it.Content != main {
				differ++
			}
		}
		if differ > 0 {
			lines = append(lines, fmt.Sprintf("（其中 %d 项的内容不同）", differ))
			long = true
		}
		if a.Identity != "" {
			lines = append(lines, a.Identity)
		}
		if a.Note != "" {
			lines = append(lines, a.Note) // 如钉钉本人身份发出不能撤回（ADR-408）
		}
		lines = append(lines, wechatReplyHint(a.action()))
		hint := "在平台查看"
		if long {
			hint = "在平台查看完整内容"
		}
		return a.Title, s.withLink(strings.Join(lines, "\n"), hint, path)
	}
	phrase := s.confirmationPhraseTx(ctx, tx, conf.CapabilityID, conf.Preview)
	lines := []string{"助理需要你确认：" + phrase}
	if p := batchTitleFromPreview(conf.Preview); p != "" {
		lines = append(lines, truncRunes(wechatPlainText(p), 200))
	} else if args := s.confirmationArgLines(conf); len(args) > 0 {
		lines = append(lines, args...)
	}
	lines = append(lines, wechatReplyHint("执行"))
	return phrase, s.withLink(strings.Join(lines, "\n"), "在平台查看", path)
}

// confirmationArgLines 把冻结参数说成 "字段：值"（最多 4 个；显示名取输入 Schema 的 title；内部与加密参数不列）。
func (s *Service) confirmationArgLines(conf *PendingConfirmation) []string {
	var args map[string]any
	if json.Unmarshal(conf.Args, &args) != nil || len(args) == 0 {
		return nil
	}
	titles := map[string]string{}
	if s.d.Catalog != nil {
		if info, ok := s.d.Catalog.CapabilityInfo(conf.CapabilityID); ok && len(info.Input) > 0 {
			var sch struct {
				Properties map[string]struct {
					Title    string `json:"title"`
					Internal bool   `json:"x-zeokeel-internal"`
				} `json:"properties"`
			}
			if json.Unmarshal(info.Input, &sch) == nil {
				for k, p := range sch.Properties {
					if p.Internal {
						titles[k] = "-"
					} else if p.Title != "" {
						titles[k] = p.Title
					}
				}
			}
		}
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		if k == "idempotency_key" || titles[k] == "-" || len(out) >= 4 {
			continue
		}
		v := args[k]
		str, isStr := v.(string)
		if isStr && strings.HasPrefix(str, SealedArgPrefix) {
			continue
		}
		if !isStr {
			b, _ := json.Marshal(v)
			str = string(b)
		}
		name := titles[k]
		if name == "" {
			name = k
		}
		out = append(out, name+"："+truncRunes(str, 60))
	}
	return out
}

// wechatOpenPendingTx 关闭已在别处处理或已过期的项（记原因），返回仍待决定的项（编号升序）。
func (s *Service) wechatOpenPendingTx(ctx context.Context, tx pgx.Tx, b *wechatBinding, now time.Time) ([]wechatPending, error) {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM platform.agent_wechat_binding WHERE id = $1 FOR UPDATE`, b.ID); err != nil {
		return nil, fmt.Errorf("锁定微信绑定: %w", err)
	}
	rows, err := tx.Query(ctx, wechatConfirmQ("pending_open"), b.ID)
	if err != nil {
		return nil, fmt.Errorf("读取微信待确认: %w", err)
	}
	var all []wechatPending
	for rows.Next() {
		var p wechatPending
		var created time.Time
		if err := rows.Scan(&p.ID, &p.No, &p.Kind, &p.Ref, &p.TaskID, &p.Title, &created); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	open := make([]wechatPending, 0, len(all))
	for _, p := range all {
		reason, err := s.wechatPendingClosedTx(ctx, tx, p, now)
		if err != nil {
			return nil, err
		}
		if reason == "" {
			open = append(open, p)
			continue
		}
		if _, err := tx.Exec(ctx, wechatConfirmQ("pending_close"), p.ID, now, reason); err != nil {
			return nil, fmt.Errorf("关闭微信待确认: %w", err)
		}
	}
	return open, nil
}

// wechatPendingClosedTx 判断一项是否已不再等待：返回关闭原因（expired / platform / wechat），仍在等待时返回空串。
func (s *Service) wechatPendingClosedTx(ctx context.Context, tx pgx.Tx, p wechatPending, now time.Time) (string, error) {
	if p.Kind == wechatPendingConfirmation {
		id, _ := uuid.Parse(p.Ref)
		var status, via string
		var exp time.Time
		err := tx.QueryRow(ctx, wechatConfirmQ("confirmation_state"), id).Scan(&status, &exp, &via)
		if errors.Is(err, pgx.ErrNoRows) {
			return "expired", nil
		}
		if err != nil {
			return "", fmt.Errorf("读取确认状态: %w", err)
		}
		switch {
		case status == string(ConfirmationPending) && now.Before(exp):
			return "", nil
		case status == string(ConfirmationPending) || status == string(ConfirmationExpired):
			return "expired", nil
		case via == DecidedViaWechat:
			return "wechat", nil
		}
		return "platform", nil
	}
	var state string
	var raw []byte
	err := tx.QueryRow(ctx, wechatConfirmQ("task_waiting"), p.TaskID).Scan(&state, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return "expired", nil
	}
	if err != nil {
		return "", fmt.Errorf("读取任务状态: %w", err)
	}
	var w WaitingFor
	_ = json.Unmarshal(raw, &w)
	if state == string(TaskWaitingUser) && w.ID == p.Ref {
		if now.Before(w.ExpiresAt) {
			return "", nil
		}
		return "expired", nil
	}
	if state == string(TaskBlocked) {
		return "expired", nil
	}
	return "platform", nil
}

// wechatPlan 是对一条入站消息的确认处理计划：在入站事务里决定，事务提交后执行（决定会执行能力，有自己的事务）。
type wechatPlan struct {
	reply       string          // 只需回复的说明（编号不存在、已过期、已处理）
	targets     []wechatPending // 要决定的项
	approve     bool
	all         bool
	instruction string // 非空：作废 targets[0]，把文字作为新指示交给助理
}

// wechatClosedText 是对已关闭项回复 "同意 / 取消" 时的说明。
func wechatClosedText(reason string, no int) string {
	which := "这项"
	if no > 0 {
		which = fmt.Sprintf("第 %d 项", no)
	}
	switch reason {
	case "expired":
		return which + "已过期，助理没有执行。需要的话直接告诉助理重新做。"
	case "platform":
		return which + "已在平台处理过了。"
	}
	return which + "已经处理过了。"
}

// wechatConfirmPlanTx 在入站事务里判断这条消息是否是对待确认项的回复；不是时返回 nil（继续按提问回答 / 新任务处理）。
func (s *Service) wechatConfirmPlanTx(ctx context.Context, tx pgx.Tx, b *wechatBinding, text string, now time.Time) (*wechatPlan, error) {
	open, err := s.wechatOpenPendingTx(ctx, tx, b, now)
	if err != nil {
		return nil, err
	}
	d, isDecision := parseWechatDecision(text)
	if !isDecision {
		if len(open) == 0 {
			return nil, nil
		}
		return &wechatPlan{targets: open[len(open)-1:], instruction: text}, nil
	}
	recentClosed := func(no int) (string, bool, error) {
		var n int
		var title, reason string
		err := tx.QueryRow(ctx, wechatConfirmQ("pending_recent_closed"), b.ID, now.Add(-wechatRecentClosed), no).Scan(&n, &title, &reason)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		if err != nil {
			return "", false, fmt.Errorf("读取已处理的待确认: %w", err)
		}
		return reason, true, nil
	}
	if len(open) == 0 {
		reason, ok, err := recentClosed(0)
		if err != nil || !ok {
			return nil, err // 没有任何待确认：按普通消息交给助理
		}
		return &wechatPlan{reply: wechatClosedText(reason, 0)}, nil
	}
	switch {
	case d.All:
		return &wechatPlan{targets: open, approve: d.Approve, all: true}, nil
	case d.No > 0:
		for _, p := range open {
			if p.No == d.No {
				return &wechatPlan{targets: []wechatPending{p}, approve: d.Approve}, nil
			}
		}
		if reason, ok, err := recentClosed(d.No); err != nil {
			return nil, err
		} else if ok {
			return &wechatPlan{reply: wechatClosedText(reason, d.No)}, nil
		}
		lines := []string{fmt.Sprintf("没有第 %d 项待确认。现在待确认的是：", d.No)}
		for _, p := range open {
			lines = append(lines, fmt.Sprintf("%d. %s", p.No, p.Title))
		}
		return &wechatPlan{reply: strings.Join(lines, "\n")}, nil
	}
	return &wechatPlan{targets: open[len(open)-1:], approve: d.Approve}, nil
}

// applyWechatPlan 执行计划并回复；返回交给助理继续处理的任务（用于 "正在输入"）。
func (s *Service) applyWechatPlan(ctx context.Context, b *wechatBinding, key string, plan *wechatPlan) (*uuid.UUID, error) {
	var lines []string
	var working *uuid.UUID
	decided := 0
	for _, p := range plan.targets {
		text, ok, err := s.applyWechatPending(ctx, b, p, plan)
		if err != nil {
			return nil, err
		}
		if ok {
			decided++
			tid := p.TaskID
			working = &tid
		}
		if text != "" {
			lines = append(lines, text)
		}
	}
	if plan.all && decided > 0 {
		verb := "同意"
		if !plan.approve {
			verb = "取消"
		}
		head := fmt.Sprintf("好的，%d 项都已%s。", decided, verb)
		if decided < len(plan.targets) {
			head = fmt.Sprintf("好的，已%s %d 项。", verb, decided)
		}
		var rest []string
		for _, l := range lines {
			if !strings.HasPrefix(l, "好的") {
				rest = append(rest, l)
			}
		}
		lines = append([]string{head}, rest...)
	}
	if plan.reply != "" {
		lines = append(lines, plan.reply)
	}
	if len(lines) == 0 {
		return working, nil
	}
	return working, s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return s.wechatEnqueueTx(ctx, tx, b, "cf:"+b.ID.String()+":"+key, "system", strings.Join(lines, "\n"), nil)
	})
}

// applyWechatPending 决定一项；返回给员工的一行回执与是否已决定。
func (s *Service) applyWechatPending(ctx context.Context, b *wechatBinding, p wechatPending, plan *wechatPlan) (string, bool, error) {
	close := func(reason string) error {
		return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, wechatConfirmQ("pending_close"), p.ID, s.d.Now(), reason)
			return err
		})
	}
	if p.Kind == wechatPendingCommand {
		answer := agentBashApproveNo
		if plan.approve && plan.instruction == "" {
			answer = agentBashApproveYes
		}
		m := map[string]string{p.Ref: answer}
		if plan.instruction != "" {
			m["reply"] = plan.instruction
		}
		raw, _ := json.Marshal(m)
		uid := b.UserID
		if _, err := s.AnswerAgentUserQuestion(ctx, p.TaskID, raw, &uid); err != nil {
			if ce := contract.AsError(err); ce != nil && (ce.Code == contract.CodeConflict || ce.Code == contract.CodeNotFound) {
				_ = close("platform")
				return wechatClosedText("platform", 0), false, nil
			}
			return "", false, err
		}
		if err := close("wechat"); err != nil {
			return "", false, err
		}
		if err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
			return s.wechatAudit(ctx, tx, b.UserID, "platform.assistant.wechat.command_decide", map[string]any{
				"taskId": p.TaskID, "approve": answer == agentBashApproveYes, "instruction": plan.instruction != "",
			})
		}); err != nil {
			return "", false, err
		}
		switch {
		case plan.instruction != "":
			return "", true, nil
		case answer == agentBashApproveYes:
			return "好的，已允许执行这条命令。", true, nil
		}
		return "好的，这条命令不执行了。", true, nil
	}
	id, _ := uuid.Parse(p.Ref)
	conf, err := s.GetConfirmation(ctx, id)
	if err != nil {
		return "", false, err
	}
	if conf == nil || conf.UserID != b.UserID {
		_ = close("expired")
		return wechatClosedText("expired", 0), false, nil
	}
	approve := plan.approve && plan.instruction == ""
	if approve && conf.RequiresReauth {
		return s.withLink(fmt.Sprintf("第 %d 项需要在平台验证身份后确认", p.No), "打开确认", "/confirm/"+conf.ID.String()), false, nil
	}
	d := confirmDecision{Approve: approve, Instruction: plan.instruction, Via: DecidedViaWechat, AuthTime: s.d.Now()}
	status := decisionStatus(d)
	err = s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.markDecidedTx(ctx, tx, conf.ID, status, DecidedViaWechat); err != nil {
			return err
		}
		decision := "reject"
		switch {
		case d.Instruction != "":
			decision = "modify"
		case approve:
			decision = "approve"
		}
		return s.wechatAudit(ctx, tx, b.UserID, "platform.confirmation.decide", map[string]any{"id": conf.ID, "decision": decision, "via": DecidedViaWechat})
	})
	if err != nil {
		if ce := contract.AsError(err); ce != nil && ce.Code == contract.CodeConflict {
			reason := "platform"
			if !s.d.Now().Before(conf.ExpiresAt) {
				reason = "expired"
			}
			_ = close(reason)
			return wechatClosedText(reason, 0), false, nil
		}
		return "", false, err
	}
	if err := close("wechat"); err != nil {
		return "", false, err
	}
	s.afterDecision(ctx, conf, d)
	switch {
	case d.Instruction != "":
		return "", true, nil
	case !approve:
		return "好的，已取消：" + p.Title + "。", true, nil
	case conf.Kind == ConfirmationKindBatch:
		if plan.all {
			return "好的，已同意：" + p.Title + "。", true, nil
		}
		return "", true, nil // 批量执行结束后另发结果
	}
	return "好的，已同意：" + p.Title + "。", true, nil
}

// wechatBatchResult 把微信里同意的批量确认的执行结果发回微信。
func (s *Service) wechatBatchResult(ctx context.Context, conf *PendingConfirmation, a batchArgs, st *BatchStatus) {
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		b, err := scanWechatBinding(tx.QueryRow(ctx, wechatQ("binding_active_of_user"), conf.UserID))
		if err != nil || b == nil {
			return err
		}
		act := a.action()
		text := fmt.Sprintf("已%s %d 条。", act, st.Succeeded)
		if st.Failed > 0 {
			miss := "没" + act + "成功"
			if act == "发送" {
				miss = "没发出去"
			}
			lines := []string{fmt.Sprintf("已%s %d 条，%d 条%s：", act, st.Succeeded, st.Failed, miss)}
			n := 0
			for _, r := range st.Items {
				if r.Status != BatchItemFailed {
					continue
				}
				if n++; n > 5 {
					lines = append(lines, fmt.Sprintf("……共 %d 条", st.Failed))
					break
				}
				lines = append(lines, "• "+r.Target+"："+r.Error)
			}
			path := "/confirm/" + conf.ID.String()
			if taskID, ok := agentTaskIDFromClientID(conf.ClientID); ok {
				if t, err := s.loadTaskTx(ctx, tx, taskID, false); err == nil {
					path = wechatConvPath(t.ConversationID, &taskID)
				}
			}
			text = s.withLink(strings.Join(lines, "\n"), "在平台可以重试失败的", path)
		}
		return s.wechatEnqueueTx(ctx, tx, b, "batch:"+conf.ID.String()+":"+s.d.Now().UTC().Format(time.RFC3339Nano), "system", text, nil)
	})
	if err != nil {
		s.d.Logger.Warn("批量确认结果发回微信失败", "confirmationId", conf.ID.String(), "error", err)
	}
}
