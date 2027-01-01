package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 内部工具 propose_changes 与 ask_user（第 14.3.1 节）：由助手适配层执行，不经能力注册表。

const proposeChangesDesc = `提出对应用 DSL 的资源级变更（不保存）。changes 中每项为一个资源：op=upsert 时 yaml 为该资源的完整 YAML（新增或整体替换），` +
	`op=delete 时删除该资源，op=patch 时按 JSON Pointer 只改资源中的几处（ops：set / add / remove / rename，保留其余文本与注释；大资源优先用它，` +
	`ifHash 填 dsl_read 返回的 hash）。renames 把资源或对象字段改名（target 写 Kind/name 或 Object/<对象>#<字段>），平台找出并改写全部引用处。平台把变更叠加到当前草稿（无草稿时为发布版本）上形成候选，执行完整校验与迁移计划，结果作为工具结果返回。` +
	`变更较大（例如整套应用）时分多次调用、每次提交一部分资源：同一轮内的多次调用在同一候选上叠加，累积为一个提议；` +
	`中间批次中引用尚未提交的资源列在 pending（待定，不计为错误），最后一批设 final: true（之后待定引用即为错误）。` +
	`errors 中的错误按 hint / right / context 修改出错的资源（可与下一批一起提交）；修改出错的资源计为一轮自动修复。用户会在界面上逐项接受这些变更。`

var proposeChangesSchema = `{"type":"object","properties":{` +
	`"summary":{"type":"string","maxLength":2000,"description":"本次变更的中文说明"},` +
	`"final":{"type":"boolean","description":"本批是本轮最后一批（全部变更已提交）；分批提交的中间批次省略或为 false"},` +
	`"changes":{"type":"array","minItems":1,"maxItems":100,"items":{"type":"object","properties":{` +
	`"op":{"type":"string","enum":["upsert","delete","patch"]},` +
	`"kind":{"type":"string","enum":["Application","Object","Role","Workflow","Approval","Action","Script","Form","View","Navigation","Prompt","Connector","Posting","Conversion","Inbound","PublicForm","PrintTemplate"]},` +
	`"name":{"type":"string","description":"metadata.name"},` +
	`"yaml":{"type":"string","description":"op=upsert 时为资源的完整 YAML"},` +
	`"ifHash":{"type":"string","description":"op=patch 时可选：dsl_read 返回的资源 hash，资源已被别人改过时返回冲突"},` +
	`"ops":{"type":"array","minItems":1,"maxItems":200,"description":"op=patch 时的操作","items":{"type":"object","properties":{` +
	`"op":{"type":"string","enum":["set","add","remove","rename"]},"path":{"type":"string","description":"JSON Pointer，相对资源根"},"value":{}},"required":["op","path"]}}},` +
	`"required":["op","kind","name"]}},` +
	`"renames":{"type":"array","maxItems":20,"description":"改名重构：平台按检查器找出并改写全部引用处，稳定 ID 不变","items":{"type":"object","properties":{` +
	`"target":{"type":"string"},"to":{"type":"string"}},"required":["target","to"]}}},"required":["summary"]}`

const askUserDesc = `需求信息不足时向用户提出结构化问题（每次至多 3 个问题、每题至多 8 个选项）。调用后本轮结束，等待用户回答；` +
	`能做出合理假设时不要提问。`

const askUserSchema = `{"type":"object","properties":{"questions":{"type":"array","minItems":1,"maxItems":3,"items":{"type":"object","properties":{` +
	`"id":{"type":"string"},"text":{"type":"string"},"options":{"type":"array","maxItems":8,"items":{"type":"string"}},` +
	`"multiple":{"type":"boolean","description":"可多选"},"allowOther":{"type":"boolean","description":"允许填写其他答案"}},` +
	`"required":["id","text"]}}},"required":["questions"]}`

// 提问的限额（第 14.3.1 节）。
const (
	MaxQuestions       = 3
	MaxQuestionOptions = 8
)

// candidate 是一轮中由 propose_changes 叠加的候选（相对基线：upsert 的资源文本与删除的资源）。
type candidate struct {
	order     []string          // upsert 的资源键（"<Kind>/<name>"），按首次出现顺序
	upserts   map[string]string // 资源键 → 资源文本（校验后替换为规范化文本）
	removes   []string          // 删除的资源键
	added     map[string]bool   // 最近一次校验中为新增的资源键（不在基线中）
	summary   string
	fixRounds int // 本轮的自动修复轮数：修改了上一次校验中出错资源的提交次数
	batches   int // 已校验的 propose_changes 次数（分批提交的批次）
	// 最近一次校验的结果（带修正指引）：errs 为错误，pending 为分批提交中引用尚未提交的资源（待定），errRes 为出错的资源。
	lastErrs    []fixError
	lastPending []fixError
	errRes      map[string]bool
	// 本次提交中待平台执行的按路径修改与改名（ADR-511）；校验成功后被改的资源换成全文叠加到 upserts，二者清空。
	patches []patchInput
	renames []renameInput
}

type patchInput struct {
	Resource string          `json:"resource"`
	IfHash   string          `json:"ifHash,omitempty"`
	Ops      json.RawMessage `json:"ops"`
}

type renameInput struct {
	Target string `json:"target"`
	To     string `json:"to"`
}

func newCandidate() *candidate {
	return &candidate{upserts: map[string]string{}, added: map[string]bool{}, errRes: map[string]bool{}}
}

type changeInput struct {
	Op     string          `json:"op"`
	Kind   string          `json:"kind"`
	Name   string          `json:"name"`
	YAML   string          `json:"yaml"`
	IfHash string          `json:"ifHash"`
	Ops    json.RawMessage `json:"ops"`
}

func (c *candidate) apply(changes []changeInput) {
	for _, ch := range changes {
		k := ch.Kind + "/" + ch.Name
		if ch.Op == "patch" {
			p := patchInput{Resource: k, IfHash: ch.IfHash, Ops: ch.Ops}
			if _, ok := c.upserts[k]; ok {
				p.IfHash = "" // 资源已在候选中换成全文，dsl_read 的哈希是基线的
			}
			c.patches = append(c.patches, p)
			continue
		}
		c.removes = without(c.removes, k)
		if ch.Op == "upsert" {
			if _, ok := c.upserts[k]; !ok {
				c.order = append(c.order, k)
			}
			c.upserts[k] = ch.YAML
			continue
		}
		_, had := c.upserts[k]
		delete(c.upserts, k)
		c.order = without(c.order, k)
		if !(had && c.added[k]) { // 本轮新增的资源直接撤回；基线中的资源才需要删除
			c.removes = append(c.removes, k)
		}
	}
}

func without(list []string, s string) []string {
	out := list[:0:0]
	for _, x := range list {
		if x != s {
			out = append(out, x)
		}
	}
	return out
}

// args 返回 dsl.draft.validate / plan 的候选输入。
func (c *candidate) args() json.RawMessage {
	srcs := make([]string, 0, len(c.order))
	for _, k := range c.order {
		srcs = append(srcs, c.upserts[k])
	}
	in := map[string]any{"sources": srcs, "remove": append([]string{}, c.removes...)}
	if len(c.patches) > 0 {
		in["patches"] = c.patches
	}
	if len(c.renames) > 0 {
		in["renames"] = c.renames
	}
	b, _ := json.Marshal(in)
	return b
}

// candidateOut 是 dsl.draft.validate 输出中的 candidate（第 5.17 节 v2）。
type candidateOut struct {
	BaseContentHash string `json:"baseContentHash"`
	ContentHash     string `json:"contentHash"`
	Changes         []struct {
		Change    string   `json:"change"`
		Kind      string   `json:"kind"`
		Name      string   `json:"name"`
		ID        string   `json:"id"`
		Title     string   `json:"title"`
		Before    *string  `json:"before"`
		After     *string  `json:"after"`
		AfterHash string   `json:"afterHash"`
		Requires  []string `json:"requires"`
	} `json:"changes"`
}

func validateCandidateQuestions(qs []Question) *contract.Error {
	if len(qs) == 0 || len(qs) > MaxQuestions {
		return contract.Errorf(contract.CodeInvalidInput, "questions 应为 1–%d 个问题", MaxQuestions)
	}
	seen := map[string]bool{}
	for _, q := range qs {
		switch {
		case strings.TrimSpace(q.ID) == "" || strings.TrimSpace(q.Text) == "":
			return contract.Errorf(contract.CodeInvalidInput, "每个问题都需要 id 与 text")
		case seen[q.ID]:
			return contract.Errorf(contract.CodeInvalidInput, "问题 id %q 重复", q.ID)
		case len(q.Options) > MaxQuestionOptions:
			return contract.Errorf(contract.CodeInvalidInput, "每个问题至多 %d 个选项", MaxQuestionOptions)
		}
		seen[q.ID] = true
	}
	return nil
}

// runInternal 执行内部工具；返回交给模型的工具结果。
func (t *turn) runInternal(ctx context.Context, u Block) Block {
	args := emptyObject(string(u.Input))
	idx := t.addPart(Part{Type: PartToolCall, ID: u.ID, Tool: u.Name, Args: args})
	t.emit(ctx, EventToolCall, map[string]any{"id": u.ID, "tool": u.Name, "args": args})
	var (
		res any
		e   *contract.Error
	)
	switch u.Name {
	case ToolProposeChanges:
		res, e = t.proposeChanges(ctx, args)
	case ToolAskUser:
		res, e = t.askUser(args)
	case ToolCapabilityDescribe:
		res, e = t.capIdx.describe(args)
	case ToolTemplateGet:
		res, e = t.templateGet(ctx, args)
	}
	p := &t.out.Message.Parts[idx]
	if e != nil {
		f := false
		p.OK, p.Error = &f, e
		t.out.ToolCalls = append(t.out.ToolCalls, ToolCallSummary{Tool: u.Name, Code: string(e.Code)})
		t.emit(ctx, EventToolResult, map[string]any{"id": u.ID, "ok": false, "error": e})
		return errorResult(u, e)
	}
	content, _ := json.Marshal(res)
	okv := true
	p.OK = &okv
	t.out.ToolCalls = append(t.out.ToolCalls, ToolCallSummary{Tool: u.Name, OK: true})
	ev := map[string]any{"id": u.ID, "ok": true}
	if len(content) <= t.s.opts.Limits.MaxToolResultBytes {
		p.Result = content
		ev["result"] = json.RawMessage(content)
	}
	t.emit(ctx, EventToolResult, ev)
	return Block{Type: BlockToolResult, ToolUseID: u.ID, Content: string(content)}
}

func (t *turn) askUser(args json.RawMessage) (any, *contract.Error) {
	var in struct {
		Questions []Question `json:"questions"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "ask_user 参数无效：%v", err)
	}
	if e := validateCandidateQuestions(in.Questions); e != nil {
		return nil, e
	}
	t.questions = in.Questions
	return map[string]any{"asked": true, "note": "问题已展示给用户，本轮结束，等待用户回答。"}, nil
}

// proposeChanges 叠加变更、校验候选、生成计划并形成提议（第 14.3 节第 ③–⑦ 步）。分批提交的中间批次不消耗修复轮次，
// 引用尚未提交的资源视为待定；修改上一次校验中出错的资源计为一轮自动修复（第 14.3.2 节、ADR-034）。
func (t *turn) proposeChanges(ctx context.Context, args json.RawMessage) (any, *contract.Error) {
	var in struct {
		Summary string        `json:"summary"`
		Final   bool          `json:"final"`
		Changes []changeInput `json:"changes"`
		Renames []renameInput `json:"renames"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "propose_changes 参数无效：%v", err)
	}
	if len(in.Changes) == 0 && len(in.Renames) == 0 {
		return nil, contract.Errorf(contract.CodeInvalidInput, "changes 与 renames 不能都为空")
	}
	for i, r := range in.Renames {
		if strings.TrimSpace(r.Target) == "" || strings.TrimSpace(r.To) == "" {
			return nil, contract.Errorf(contract.CodeInvalidInput, "renames[%d] 缺少 target 或 to", i)
		}
	}
	for i, ch := range in.Changes {
		switch {
		case ch.Op != "upsert" && ch.Op != "delete" && ch.Op != "patch":
			return nil, contract.Errorf(contract.CodeInvalidInput, "changes[%d].op 应为 upsert、delete 或 patch", i)
		case ch.Op == "patch" && (len(ch.Ops) == 0 || string(ch.Ops) == "null" || string(ch.Ops) == "[]"):
			return nil, contract.Errorf(contract.CodeInvalidInput, "changes[%d] 为 patch，必须给出 ops", i)
		case ch.Kind == "" || ch.Name == "":
			return nil, contract.Errorf(contract.CodeInvalidInput, "changes[%d] 缺少 kind 或 name", i)
		case ch.Op == "upsert" && strings.TrimSpace(ch.YAML) == "":
			return nil, contract.Errorf(contract.CodeInvalidInput, "changes[%d] 为 upsert，必须给出资源的完整 yaml", i)
		}
	}
	c := t.cand
	var fixing []string // 本次提交中修改的出错资源
	for _, ch := range in.Changes {
		if k := ch.Kind + "/" + ch.Name; c.errRes[k] {
			fixing = append(fixing, k)
		}
	}
	if len(fixing) > 0 && c.fixRounds >= t.maxFix {
		e := contract.Errorf(contract.CodeConflict, "本轮已达到自动修复上限（%d 轮），不能再修改出错的资源 %s", t.maxFix, strings.Join(fixing, "、"))
		e.Hint = "不涉及这些资源的其余批次仍可提交；全部提交后用一两句话向用户说明未解决的问题，用户可以选择 \"继续修复\" 或 \"仍然接受\""
		return nil, e
	}
	validateID, ok := t.capability("dsl.draft.validate")
	if !ok {
		return nil, contract.Errorf(contract.CodeForbidden, "当前用户无权校验 DSL 草稿，无法生成提议")
	}
	c.apply(in.Changes)
	c.renames = in.Renames
	if strings.TrimSpace(in.Summary) != "" {
		c.summary = in.Summary
	}
	res, err := t.s.opts.Invoker.Invoke(ctx, t.p, validateID, c.args())
	if err != nil {
		c.patches, c.renames = nil, nil // 按路径修改或改名本身出错（路径不存在、哈希冲突等）：不留在候选中
		return nil, contract.AsError(err)
	}
	content, _ := json.Marshal(res.Value)
	diags := diagnosticsOf(content)
	var v struct {
		Candidate *candidateOut `json:"candidate"`
	}
	_ = json.Unmarshal(content, &v)
	if v.Candidate == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "dsl.draft.validate 没有返回候选（平台版本过旧？）")
	}
	if len(fixing) > 0 {
		c.fixRounds++
		t.emit(ctx, EventFixRound, map[string]int{"round": c.fixRounds, "errors": len(c.lastErrs)})
	}
	// 候选中的资源替换为规范化文本：稳定 ID 在后续修复轮次与计划中保持不变（第 14.3.2 节 "在同一候选上叠加"）
	c.added = map[string]bool{}
	materialize := len(c.patches) > 0 || len(c.renames) > 0
	for _, ch := range v.Candidate.Changes {
		k := ch.Kind + "/" + ch.Name
		if _, ok := c.upserts[k]; ok && ch.After != nil {
			c.upserts[k] = *ch.After
		} else if materialize && ch.After != nil && ch.Change != "removed" {
			// 按路径修改或改名改动的资源：换成全文叠加，之后的批次与计划不再重复执行这些操作。
			c.upserts[k] = *ch.After
			c.order = append(c.order, k)
		}
		if ch.Change == "added" {
			c.added[k] = true
		}
	}
	c.patches, c.renames = nil, nil
	c.batches++
	cur := t.resources()
	errs, pending := annotate(fullDiagnostics(content), cur, signatures(c.lastErrs), in.Final)
	c.lastErrs, c.lastPending, c.errRes = errs, pending, map[string]bool{}
	for _, e := range errs {
		if e.Resource != "" {
			c.errRes[e.Resource] = true
		}
	}
	t.emit(ctx, EventBatch, map[string]any{"batch": c.batches, "final": in.Final, "errors": len(errs), "pending": len(pending)})
	result := map[string]any{"valid": len(diags.Errors) == 0, "batch": c.batches, "final": in.Final, "errors": errs, "pending": pending,
		"warnings": diags.Warnings, "changes": changeSummary(v.Candidate)}
	var missing []AppGap
	if t.newApp {
		missing = CompleteAppGaps(cur)
		if len(missing) > 0 {
			result["incomplete"] = CompleteAppProblems(cur)
		}
	}
	result["instruction"] = t.batchInstruction(in.Final, errs, pending, missing)
	var plan json.RawMessage
	if len(diags.Errors) == 0 {
		if planID, ok := t.capability("dsl.draft.plan"); ok {
			pres, err := t.s.opts.Invoker.Invoke(ctx, t.p, planID, c.args())
			if err != nil {
				result["planError"] = contract.AsError(err)
			} else {
				plan, _ = json.Marshal(pres.Value)
				// 只把业务语言摘要交给模型（不含 SQL / DDL、表名，ADR-040）；完整计划在提议中供界面的技术详情使用。
				var ps struct {
					Risk       string `json:"risk"`
					Summary    string `json:"summary"`
					Executable bool   `json:"executable"`
					Plan       struct {
						Blocked []string `json:"blocked,omitempty"`
					} `json:"plan"`
				}
				_ = json.Unmarshal(plan, &ps)
				result["plan"] = map[string]any{"risk": ps.Risk, "summary": ps.Summary, "executable": ps.Executable, "blocked": ps.Plan.Blocked}
			}
		}
	}
	t.proposal = t.buildProposal(v.Candidate, diags, plan)
	return result, nil
}

// batchInstruction 是交给模型的下一步说明。
func (t *turn) batchInstruction(final bool, errs, pending []fixError, missing []AppGap) string {
	c := t.cand
	var b strings.Builder
	repeated := false
	for _, e := range errs {
		repeated = repeated || e.Repeated
	}
	switch {
	case len(errs) > 0 && c.fixRounds < t.maxFix:
		fmt.Fprintf(&b, "候选有 %d 个错误：请按每项的 hint / right / context 修改出错的资源（给出完整 YAML）再调用 propose_changes，"+
			"可与下一批资源一起提交；修改出错的资源计为一轮自动修复（自动修复第 %d/%d 轮）。", len(errs), c.fixRounds+1, t.maxFix)
		if repeated {
			b.WriteString("标有 repeated 的错误与上一次校验完全相同：上一轮没有改到出错的位置，请按 escalation 修改。")
		}
	case len(errs) > 0:
		fmt.Fprintf(&b, "已达到自动修复上限（%d 轮），仍有 %d 个错误：不要再修改这些出错的资源；如还有未提交的资源请继续提交"+
			"（最后一批设 final: true），之后用一两句话向用户说明未解决的问题。提议仍会展示给用户。", t.maxFix, len(errs))
	case len(pending) > 0:
		fmt.Fprintf(&b, "本批没有错误；%d 项引用了尚未提交的资源，视为待定（不计修复轮次），在后续批次中提交这些资源即可。", len(pending))
	default:
		b.WriteString("本批已通过校验。")
	}
	if len(errs) == 0 || c.fixRounds < t.maxFix {
		switch {
		case len(missing) > 0 && final:
			fmt.Fprintf(&b, "你设了 final: true，但新建应用尚不完整，本轮还不能结束。尚缺（按指引补齐，再提交一批并设 final: true）：%s",
				completeAppGuidance(missing))
		case len(missing) > 0:
			fmt.Fprintf(&b, "新建应用尚缺（后续批次中补齐，最后一批设 final: true）：%s", completeAppGuidance(missing))
		case !final:
			b.WriteString("如还有未提交的资源请继续提交，最后一批设 final: true；全部提交后用简短的中文说明本次变更。")
		}
	}
	return b.String()
}

func changeSummary(c *candidateOut) []map[string]string {
	out := make([]map[string]string, 0, len(c.Changes))
	for _, ch := range c.Changes {
		out = append(out, map[string]string{"kind": ch.Kind, "name": ch.Name, "change": ch.Change})
	}
	return out
}

func (t *turn) buildProposal(c *candidateOut, diags Validation, plan json.RawMessage) *Proposal {
	if len(plan) == 0 {
		plan = json.RawMessage("null")
	}
	ids := map[string]bool{}
	for _, ch := range c.Changes {
		ids[ch.Kind+"/"+ch.Name] = true
	}
	items := make([]ProposalItem, 0, len(c.Changes))
	for _, ch := range c.Changes {
		it := ProposalItem{ID: ch.Kind + "/" + ch.Name, Kind: ch.Kind, Name: ch.Name, ResourceID: ch.ID, Title: ch.Title,
			Group: GroupOf(ch.Kind), Change: ch.Change, Before: ch.Before, After: ch.After, AfterHash: ch.AfterHash, Requires: []string{}}
		if it.Title == "" {
			it.Title = ch.Name
		}
		for _, r := range ch.Requires {
			if ids[r] && r != it.ID {
				it.Requires = append(it.Requires, r)
			}
		}
		items = append(items, it)
	}
	return &Proposal{Summary: t.cand.summary, BaseContentHash: c.BaseContentHash, CandidateHash: c.ContentHash, Items: items,
		Validation: diags, Plan: plan, FixRounds: t.cand.fixRounds, PublishCapability: t.app + ".dsl.publish"}
}

// capability 返回工具集中的应用能力 ID（rest 为去掉 "<app>." 的部分）。
func (t *turn) capability(rest string) (string, bool) {
	return t.tools.Resolve(ToolName(t.app, t.app+"."+rest))
}

// Answer 是对上一轮问题的回答（<app>.assistant.chat 的 answers，第 14.5.1 节）。
type Answer struct {
	QuestionID string   `json:"questionId"`
	Choices    []string `json:"choices"`
	Other      string   `json:"other,omitempty"`
}

// answersText 把回答转为用户消息文本：问题文本取自会话中最近一次提问（找不到时用问题 ID）。
func answersText(answers []Answer, asked []Question) string {
	text := map[string]string{}
	for _, q := range asked {
		text[q.ID] = q.Text
	}
	var b strings.Builder
	b.WriteString("对上述问题的回答：")
	for _, a := range answers {
		q := text[a.QuestionID]
		if q == "" {
			q = a.QuestionID
		}
		ans := strings.Join(a.Choices, "、")
		if a.Other != "" {
			if ans != "" {
				ans += "；"
			}
			ans += "其他：" + a.Other
		}
		fmt.Fprintf(&b, "\n- %s %s", q, ans)
	}
	return b.String()
}

// lastQuestions 返回会话中最近一轮的问题（从保存的整轮回复中取）。
func lastQuestions(msgs []StoredMessage) []Question {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Result == nil {
			continue
		}
		var r struct {
			Message *UIMessage `json:"message"`
		}
		if json.Unmarshal(msgs[i].Result, &r) != nil || r.Message == nil {
			continue
		}
		for _, p := range r.Message.Parts {
			if p.Type == PartQuestion {
				return p.Questions
			}
		}
		return nil
	}
	return nil
}

func validMessageLen(s string, max int) bool { return utf8.RuneCountInString(s) <= max }
