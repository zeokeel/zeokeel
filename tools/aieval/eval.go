package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/assistant"
)

// defaultAnswer 是模型的问题没有对应预置回答时使用的回答（相当于用户让 AI 自行决定）。
const defaultAnswer = "按你的建议"

// blankInitial 是空白初始 DSL；新建的草稿应用本身就是空白应用，无需保存。
const blankInitial = "base/blank.yaml"

// Result 是一个用例的评测结果。
type Result struct {
	Case       string          `json:"case"`
	Template   string          `json:"template,omitempty"`
	App        string          `json:"app"`
	Model      string          `json:"model,omitempty"`
	Pass       bool            `json:"pass"`
	Reasons    []string        `json:"reasons,omitempty"`
	Category   string          `json:"category,omitempty"` // 失败分类（人工分析后填写）
	Questions  int             `json:"questions"`          // 追问轮数
	Asked      []string        `json:"asked,omitempty"`    // 追问的问题文本
	FixRounds  int             `json:"fixRounds"`          // 自动修复轮数（提议的 fixRounds）
	Duration   time.Duration   `json:"duration"`           // 对话耗时（全部 chat 调用之和）
	Total      time.Duration   `json:"total"`              // 含建应用、接受、丢弃的总耗时
	Usage      assistant.Usage `json:"usage"`
	Retries    int             `json:"retries"`
	Items      int             `json:"items"`
	Errors     []string        `json:"errors,omitempty"` // 提议的校验 error
	Warnings   int             `json:"warnings"`
	DraftValid *bool           `json:"draftValid,omitempty"` // 全部接受后草稿是否有效
	Discarded  bool            `json:"discarded"`
	// Pending 是等待用户本人确认的操作（返回 confirmation_required 的调用）：驱动只记录链接，不批准。
	Pending []Pending `json:"pending,omitempty"`
	// Stop 表示无法继续评测（例如构建中应用数达到 app.max_unlaunched_per_user 上限）。
	Stop  bool     `json:"stop,omitempty"`
	Notes []string `json:"notes,omitempty"`
	Text  string   `json:"text,omitempty"` // 助手最后一轮的文本回复
	Tools []string `json:"tools,omitempty"`
	// Synonyms 是以同义名判定的期望对象（期望名 → 实际名，见 Synonyms）；为空表示全部按精确名判定。
	Synonyms map[string]string `json:"synonyms,omitempty"`
	DSL      string            `json:"-"` // 候选 DSL（另存为 <case>.dsl.yaml）
	Proposal json.RawMessage   `json:"proposal,omitempty"`
}

// Runner 逐个执行用例。
type Runner struct {
	Client    *Client
	OutDir    string
	Poll      time.Duration // 轮询应用状态的间隔
	RetryWait time.Duration // 模型侧出错后重试前的等待
	Suffix    func() string // 应用 key 的随机后缀
	Timeout   time.Duration // 单轮对话超时（0 为 15 分钟）
	Synonyms  Synonyms      // 对象同义名表（可为空）
}

func (r *Runner) fail(res *Result, format string, args ...any) {
	res.Reasons = append(res.Reasons, fmt.Sprintf(format, args...))
}

// RunCase 执行一个用例：建草稿应用 → 对话（≤ 1 轮追问）→ 评估提议 → 全部接受 → 丢弃应用。
func (r *Runner) RunCase(ctx context.Context, idx int, c *assistant.CreateCase) *Result {
	start := time.Now()
	res := &Result{Case: c.Name, Template: c.Template, App: fmt.Sprintf("ev%d%s", idx, r.Suffix())}
	defer func() {
		res.Pass = len(res.Reasons) == 0
		res.Total = time.Since(start)
		if err := r.writeArtifacts(res); err != nil {
			res.Notes = append(res.Notes, "保存产物失败："+err.Error())
		}
	}()
	created := false
	defer func() {
		if !created {
			return
		}
		// 丢弃不受调用方取消影响。
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		pending, err := r.discard(dctx, res.App)
		switch {
		case err != nil:
			res.Notes = append(res.Notes, "丢弃应用失败："+err.Error())
		case pending != nil:
			res.Pending = append(res.Pending, *pending)
		default:
			res.Discarded = true
		}
	}()

	pending, err := r.Client.CallMutation(ctx, "platform.app.create", map[string]any{
		"key": res.App, "name": "评测 " + c.Name, "description": c.Request, "stage": "draft", "origin": "ai"})
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) && ae.Code == "conflict" && strings.Contains(ae.Message, "构建中") {
			res.Stop = true // 达到 app.max_unlaunched_per_user：需要用户确认丢弃之前的评测应用后再继续
		}
		r.fail(res, "创建应用失败：%v", err)
		return res
	}
	if pending != nil {
		// 不批准：待用户本人确认后应用才会创建，本用例无法继续。
		res.Pending = append(res.Pending, *pending)
		res.Stop = true
		r.fail(res, "创建应用需要人工确认（%s），评测驱动不代为批准", pending.ConfirmURL)
		return res
	}
	created = true
	if err := r.waitReady(ctx, res); err != nil {
		r.fail(res, "等待应用就绪失败：%v", err)
		return res
	}
	if c.Initial != blankInitial {
		if err := r.Client.CallOK(ctx, res.App+".dsl.draft.save", map[string]any{"resources": nonApplicationDocs(c.InitialSource)}, nil); err != nil {
			r.fail(res, "保存初始 DSL 失败：%v", err)
			return res
		}
	}
	var draft struct {
		Source string `json:"source"`
	}
	// 没有草稿时（stage: draft 的空白应用只有发布版本）以发布版本为初始 DSL。
	if err := r.Client.CallOK(ctx, res.App+".dsl.draft.get", map[string]any{}, &draft); err != nil {
		var ae *APIError
		if !errors.As(err, &ae) || ae.Code != "not_found" {
			r.fail(res, "读取草稿失败：%v", err)
			return res
		}
		if err := r.Client.CallOK(ctx, res.App+".dsl.get", map[string]any{}, &draft); err != nil {
			r.fail(res, "读取发布版本失败：%v", err)
			return res
		}
	}

	turn := r.chat(ctx, res, map[string]any{"message": c.Request})
	if turn.Err == nil && len(turn.Questions) > 0 {
		res.Questions = 1
		for _, q := range turn.Questions {
			res.Asked = append(res.Asked, q.Text)
		}
		if len(c.Answers) == 0 {
			res.Notes = append(res.Notes, "用例没有预置回答，以默认回答作答")
		}
		turn = r.chat(ctx, res, map[string]any{"conversationId": turn.ConversationID, "message": "",
			"answers": mapAnswers(turn.Questions, c.Answers)})
		if turn.Err == nil && len(turn.Questions) > 0 {
			res.Questions = 2
			for _, q := range turn.Questions {
				res.Asked = append(res.Asked, q.Text)
			}
			r.fail(res, "作答后模型第 2 次追问（只允许 1 轮）")
			return res
		}
	}
	res.Text, res.Tools = turn.Text, turn.Tools
	if turn.Err != nil {
		r.fail(res, "对话出错：%v", turn.Err)
		return res
	}
	if turn.Proposal == nil {
		res.FixRounds = turn.FixRoundEvents
		r.fail(res, "没有提议（模型以文本结束，stopReason=%s）", turn.StopReason)
		return res
	}
	p := turn.Proposal
	res.Proposal, res.FixRounds, res.Items, res.Warnings = turn.ProposalRaw, p.FixRounds, len(p.Items), len(p.Validation.Warnings)
	for _, e := range p.Validation.Errors {
		res.Errors = append(res.Errors, formatDiag(e))
	}
	dsl, bound, fails := evaluateProposal(draft.Source, p, c, r.Synonyms[c.Name])
	res.DSL, res.Synonyms = dsl, bound
	res.Reasons = append(res.Reasons, fails...)
	r.accept(ctx, res, p)
	return res
}

// chat 执行一轮对话；模型侧限流、超时、不可用时等待后重试 1 次。
func (r *Runner) chat(ctx context.Context, res *Result, args map[string]any) *Turn {
	timeout := r.Timeout
	if timeout == 0 {
		timeout = 15 * time.Minute
	}
	var t *Turn
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			res.Retries++
			res.Notes = append(res.Notes, fmt.Sprintf("第 %d 次对话出错后重试：%v", attempt, t.Err))
			if err := sleepCtx(ctx, r.RetryWait); err != nil {
				return &Turn{Err: &APIError{Code: "canceled", Message: err.Error()}}
			}
		}
		cctx, cancel := context.WithTimeout(ctx, timeout)
		started := time.Now()
		var err error
		t, err = r.Client.Chat(cctx, res.App, args)
		res.Duration += time.Since(started)
		cancel()
		if err != nil {
			t = &Turn{Err: &APIError{Code: "transport", Message: err.Error()}}
			if errors.Is(ctx.Err(), context.Canceled) {
				return t
			}
		}
		res.Usage.InputTokens += t.Usage.InputTokens
		res.Usage.OutputTokens += t.Usage.OutputTokens
		if !t.Err.transient() {
			return t
		}
	}
	return t
}

// waitReady 等待应用变为 active 且助手能力已注册。
func (r *Runner) waitReady(ctx context.Context, res *Result) error {
	deadline := time.Now().Add(5 * time.Minute)
	for {
		var app struct {
			Status string `json:"status"`
		}
		err := r.Client.CallOK(ctx, "platform.app.get", map[string]any{"key": res.App}, &app)
		if err == nil && app.Status == "active" {
			var st struct {
				Configured bool   `json:"configured"`
				Model      string `json:"model"`
			}
			if err := r.Client.CallOK(ctx, res.App+".assistant.status", map[string]any{}, &st); err == nil {
				if !st.Configured {
					return errors.New("助手未配置")
				}
				res.Model = st.Model
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("超时（状态 %q，%v）", app.Status, err)
		}
		if err := sleepCtx(ctx, r.Poll); err != nil {
			return err
		}
	}
}

// accept 与向导 "全部接受" 相同：以全部项的 after / remove 调用 draft.save（ifContentHash = baseContentHash），记录草稿是否有效。
func (r *Runner) accept(ctx context.Context, res *Result, p *assistant.Proposal) {
	resources := []string{}
	var remove []string
	for _, it := range p.Items {
		if it.Change == "removed" {
			remove = append(remove, it.Kind+"/"+it.Name)
			continue
		}
		if it.After != nil {
			resources = append(resources, *it.After)
		}
	}
	args := map[string]any{"resources": resources, "ifContentHash": p.BaseContentHash}
	if len(remove) > 0 {
		args["remove"] = remove
	}
	var out struct {
		Valid       bool `json:"valid"`
		Diagnostics []struct {
			Severity string `json:"severity"`
			Kind     string `json:"kind"`
			Name     string `json:"name"`
			Line     int    `json:"line"`
			Message  string `json:"message"`
		} `json:"diagnostics"`
	}
	if err := r.Client.CallOK(ctx, res.App+".dsl.draft.save", args, &out); err != nil {
		r.fail(res, "全部接受（draft.save）失败：%v", err)
		return
	}
	res.DraftValid = &out.Valid
	if out.Valid {
		return
	}
	var errs []string
	for _, d := range out.Diagnostics {
		if d.Severity == "error" {
			errs = append(errs, fmt.Sprintf("%s/%s 第 %d 行：%s", d.Kind, d.Name, d.Line, d.Message))
		}
	}
	if len(res.Errors) == 0 {
		r.fail(res, "提议无 error，但全部接受后草稿无效：%s", strings.Join(errs, "；"))
	}
}

// discard 丢弃应用（platform.app.discard，ADR-029 起无需人工确认）并等待删除完成；
// 若平台仍要求确认（旧版本），按通用规则返回待确认信息，不批准。
func (r *Runner) discard(ctx context.Context, key string) (*Pending, error) {
	pending, err := r.Client.CallMutation(ctx, "platform.app.discard", map[string]any{"key": key})
	if err != nil || pending != nil {
		return pending, err
	}
	deadline := time.Now().Add(4 * time.Minute)
	for {
		// 删除任务完成后 app.get 返回 status = deleted（或 not_found）。
		var app struct {
			Status string `json:"status"`
		}
		code, raw, err := r.Client.Call(ctx, "platform.app.get", map[string]any{"key": key})
		if err == nil && (code == http.StatusNotFound || code == http.StatusOK && json.Unmarshal(raw, &app) == nil && app.Status == "deleted") {
			return nil, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("等待应用 %s 删除超时", key)
		}
		if err := sleepCtx(ctx, r.Poll); err != nil {
			return nil, err
		}
	}
}

// mapAnswers 把用例的预置回答对应到模型实际提出的问题：同 ID 直接使用，其余按顺序分配；
// 预置选项不在问题的选项中时作为 other 文本；没有可用预置回答的问题以 defaultAnswer 作答。
func mapAnswers(asked []assistant.Question, preset []assistant.Answer) []assistant.Answer {
	used := make([]bool, len(preset))
	pick := make([]int, len(asked))
	for i, q := range asked {
		pick[i] = -1
		for j, a := range preset {
			if !used[j] && a.QuestionID == q.ID {
				pick[i], used[j] = j, true
				break
			}
		}
	}
	next := 0
	for i := range asked {
		if pick[i] >= 0 {
			continue
		}
		for next < len(preset) && used[next] {
			next++
		}
		if next < len(preset) {
			pick[i], used[next] = next, true
		}
	}
	out := make([]assistant.Answer, len(asked))
	for i, q := range asked {
		ans := assistant.Answer{QuestionID: q.ID, Choices: []string{}}
		var want []string
		if pick[i] >= 0 {
			want = preset[pick[i]].Choices
			ans.Other = preset[pick[i]].Other
		}
		var other []string
		for _, ch := range want {
			if slices.Contains(q.Options, ch) {
				ans.Choices = append(ans.Choices, ch)
			} else {
				other = append(other, ch)
			}
		}
		if len(other) > 0 {
			ans.Other = strings.TrimPrefix(ans.Other+"；"+strings.Join(other, "、"), "；")
		}
		if len(ans.Choices) == 0 && ans.Other == "" {
			ans.Other = defaultAnswer
		}
		out[i] = ans
	}
	return out
}

func formatDiag(e assistant.ValidationError) string {
	s := e.Message
	if e.Line > 0 {
		s = fmt.Sprintf("第 %d 行：%s", e.Line, s)
	}
	if e.Resource != "" {
		s = e.Resource + " " + s
	}
	return s
}

// evaluateProposal 在初始 DSL 上应用提议的全部项，返回候选 DSL 全文、同义名绑定（见 bindSynonyms）与失败原因
// （校验 error、断言失败）。
func evaluateProposal(base string, p *assistant.Proposal, c *assistant.CreateCase, syn map[string][]string) (string, map[string]string, []string) {
	var fails []string
	if n := len(p.Validation.Errors); n > 0 {
		var ds []string
		for _, e := range p.Validation.Errors {
			ds = append(ds, formatDiag(e))
		}
		fails = append(fails, fmt.Sprintf("提议有 %d 个校验 error：%s", n, strings.Join(ds, "；")))
	}
	changed := map[string]bool{}
	var afters []string
	var removed []assistant.ResourceRef
	for _, it := range p.Items {
		changed[it.Kind+"/"+it.Name] = true
		switch {
		case it.Change == "removed":
			removed = append(removed, assistant.ResourceRef{Kind: it.Kind, Name: it.Name})
		case it.After != nil:
			afters = append(afters, strings.TrimSpace(*it.After)+"\n")
		}
	}
	// 候选 DSL 全文：未改动的初始资源 + 各项的 after。
	var docs []string
	for _, d := range splitDocs(base) {
		if r, err := assistant.ParseDSL(d); err == nil && len(r) == 1 {
			skip := false
			for k := range r {
				skip = changed[k]
			}
			if skip {
				continue
			}
		}
		docs = append(docs, d)
	}
	dsl := strings.Join(append(docs, afters...), "---\n")

	initial, err := assistant.ParseDSL(base)
	if err != nil {
		return dsl, nil, append(fails, "解析初始 DSL 失败："+err.Error())
	}
	cand, err := initial.Apply(strings.Join(afters, "---\n"), removed)
	if err != nil {
		return dsl, nil, append(fails, "应用提议失败："+err.Error())
	}
	as, bound := bindSynonyms(cand, c.Expect.Assertions, syn)
	return dsl, bound, append(fails, assistant.CheckAssertions(cand, as)...)
}

// splitDocs 按 YAML 文档分隔符拆分多文档 DSL，去掉空文档。
func splitDocs(src string) []string {
	var out []string
	for _, d := range strings.Split("\n"+src, "\n---") {
		d = strings.TrimSpace(strings.TrimPrefix(d, "\n"))
		if d != "" {
			out = append(out, d+"\n")
		}
	}
	return out
}

// nonApplicationDocs 返回初始 DSL 中除 Application 以外的资源（应用的 Application 由平台创建）。
func nonApplicationDocs(src string) []string {
	out := []string{}
	for _, d := range splitDocs(src) {
		if r, err := assistant.ParseDSL(d); err == nil {
			isApp := false
			for k := range r {
				isApp = strings.HasPrefix(k, "Application/")
			}
			if isApp {
				continue
			}
		}
		out = append(out, d)
	}
	return out
}

// writeArtifacts 保存每个用例的结果 JSON 与候选 DSL。
func (r *Runner) writeArtifacts(res *Result) error {
	if r.OutDir == "" {
		return nil
	}
	if err := os.MkdirAll(r.OutDir, 0o755); err != nil {
		return fmt.Errorf("创建输出目录: %w", err)
	}
	b, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return fmt.Errorf("编码结果: %w", err)
	}
	if err := os.WriteFile(filepath.Join(r.OutDir, res.Case+".json"), b, 0o644); err != nil {
		return fmt.Errorf("保存结果: %w", err)
	}
	if res.DSL == "" {
		return nil
	}
	if err := os.WriteFile(filepath.Join(r.OutDir, res.Case+".dsl.yaml"), []byte(res.DSL), 0o644); err != nil {
		return fmt.Errorf("保存候选 DSL: %w", err)
	}
	return nil
}
