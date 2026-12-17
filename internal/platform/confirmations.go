package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// identKeys 是确认结果中保存的标识性字段（第 4.5.5 节：result 只含标识性字段；第 10.7 节）。
var identKeys = []string{"id", "row_version", "rowVersion", "status", "jobId", "approvalInstanceId", "key", "sent", "updated", "handoverSuggested"}

// identProjection 从执行结果中取出标识性字段，不保存记录内容。
func identProjection(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`null`)
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return json.RawMessage(`null`)
	}
	out := map[string]any{}
	for _, k := range identKeys {
		if x, ok := m[k]; ok {
			out[k] = x
		}
	}
	// 顶层以 Id 结尾的字符串字段也是标识（如 dsl.publish 的 migrationId、oauth 客户端的 clientId）。
	for k, x := range m {
		if str, ok := x.(string); ok && len(k) > 2 && strings.HasSuffix(k, "Id") {
			out[k] = str
		}
	}
	b, _ = json.Marshal(out)
	return b
}

func errorJSON(err error) json.RawMessage {
	ce := contract.AsError(err)
	b, _ := json.Marshal(map[string]any{"code": ce.Code, "message": ce.Message})
	return b
}

const confirmStatusEnum = `{"type":"string","enum":["pending","approved","executed","failed","rejected","expired"]}`

func (s *Service) confirmationSpecs() []contract.CapabilitySpec {
	idIn := prop("id", uuidType)
	errS := `{"type":"object","properties":{"code":{"type":"string"},"message":{"type":"string"}},"required":["code"]}`
	get := querySpec("platform.confirmation.get", "查询确认结果",
		"查询人工确认的状态与执行结果（用于轮询）。只有发起请求的同一用户、同一客户端可以读取；在应用端点上只返回该应用能力的确认。",
		idIn, outSchema(`"id":{"type":"string","format":"uuid"},"capabilityId":{"type":"string"},"status":`+confirmStatusEnum+`,`+
			`"createdAt":`+dateTime+`,"expiresAt":`+dateTime+`,"decidedAt":`+nullDateStr+`,"result":{},"error":`+errS,
			"id", "capabilityId", "status", "expiresAt"),
		s.confirmationGet, ex("轮询确认结果", `{"id":"`+exConfGet+`"}`, ""))
	get.Input = json.RawMessage(objSchema(idIn, "id"))
	get.Tier = contract.TierCore
	get.Scopes = []string{"platform:read", "app:*:read"} // 平台端点与每个应用端点都提供（第 8.2 节）

	view := querySpec("platform.confirmation.view", "确认页详情",
		"确认页加载待确认操作的详情：能力名称、所属应用、发起的客户端、风险、冻结的参数、预览与有效期。只有发起人本人可以在浏览器会话中查看。",
		idIn, outSchema(`"id":{"type":"string","format":"uuid"},"capabilityId":{"type":"string"},"title":{"type":"string"},"app":{"type":"string"},`+
			`"clientId":{"type":"string"},"clientName":{"type":"string"},"risk":{"type":"string","enum":["low","medium","high","critical"]},`+
			`"args":{"type":"object"},"inputSchema":{},"preview":{"type":"string"},"status":`+confirmStatusEnum+`,"createdAt":`+dateTime+`,"expiresAt":`+dateTime+`,`+
			`"requiresReauth":{"type":"boolean"},"reauthRequired":{"type":"boolean"},`+
			`"kind":{"type":"string","enum":["single","batch"]},"decidedVia":{"type":"string","enum":["ui","wechat","rule"]},"batch":{"type":"object"},"result":{},"error":`+errS,
			"id", "capabilityId", "title", "risk", "args", "status", "expiresAt", "requiresReauth", "reauthRequired"),
		s.confirmationView, ex("打开确认页", `{"id":"`+exConfView+`"}`, ""))
	view.Input = json.RawMessage(objSchema(idIn, "id"))
	uiOnly(&view)

	decide := mutationSpec("platform.confirmation.decide", "确认或拒绝",
		"发起人在确认页上确认执行或拒绝。确认后以冻结的身份与参数立即执行，返回执行结果；需要重新认证的操作要求最近 5 分钟内认证过。"+
			"助理发起的确认还可以选择 modify：不执行，并把 instruction（怎么改）交给助理重新准备。批量确认同意后在后台逐项执行（返回 approved，查看详情可得进度）；"+
			"rememberRule 为 true 时记住 \"这次对话里，再发给这些人不用问我\"。",
		contract.RiskLow, true, idIn+","+prop("decision", `{"type":"string","enum":["approve","reject","modify"]}`)+","+
			prop("instruction", `{"type":"string","maxLength":2000,"description":"decision = modify 时必填：员工希望怎么改"}`)+","+
			prop("rememberRule", `{"type":"boolean","description":"批量确认：这次对话里同一批对象不再询问"}`),
		outSchema(`"id":{"type":"string","format":"uuid"},"status":`+confirmStatusEnum+`,"result":{},"error":`+errS, "id", "status"),
		[]string{"id", "decision"}, s.confirmationDecide,
		ex("确认执行", `{"id":"`+exConfDecide+`","decision":"approve"}`, ""),
		ex("拒绝", `{"id":"`+exConfReject+`","decision":"reject"}`, `{"id":"`+exConfReject+`","status":"rejected"}`))
	uiOnly(&decide)

	retry := mutationSpec("platform.confirmation.retry_failed", "重试失败的项",
		"批量确认执行结束后，按确认时冻结的内容只重试失败的项（后台执行，返回 approved，查看详情可得进度）。只有发起人本人可以重试。",
		contract.RiskLow, false, idIn, outSchema(`"id":{"type":"string","format":"uuid"},"status":`+confirmStatusEnum+`,"retrying":{"type":"integer","minimum":1}`, "id", "status"),
		[]string{"id"}, s.confirmationRetryFailed, ex("重试失败的项", `{"id":"`+exConfRetry+`"}`, ""))
	uiOnly(&retry)
	return []contract.CapabilitySpec{get, view, decide, retry}
}

// uiOnly：只在界面暴露（第 10.12 节）。非界面通道（含 ChannelAssistant）由 registry 第 ① 步视为不存在；
// Authorize 同样返回 not_found 作为防御。
func uiOnly(sp *contract.CapabilitySpec) {
	sp.Tier = contract.TierHidden
	sp.Expose = contract.Exposure{UI: true}
	sp.Authorize = func(_ context.Context, p *contract.Principal, _ json.RawMessage) error {
		if p == nil || p.Channel != contract.ChannelUI {
			return contract.Errorf(contract.CodeNotFound, "能力不存在")
		}
		return nil
	}
}

// confirmationVisible 实现 confirmation.get 的端点范围（第 8.2 节）：
// 外部通道（MCP、API）调用者没有任何 platform:* scope 时（应用端点或应用范围的令牌），只能读取其拥有 app:<key>:* scope 的应用的能力的确认。
func confirmationVisible(p *contract.Principal, capabilityID string) bool {
	if !p.Channel.External() {
		return true
	}
	app := appOfCapability(capabilityID)
	for _, sc := range p.Scopes {
		if strings.HasPrefix(sc, "platform:") {
			return true
		}
		if parts := strings.Split(sc, ":"); len(parts) == 3 && parts[0] == "app" && parts[1] == app && app != "" {
			return true
		}
	}
	return false
}

func (s *Service) confirmationGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	id, err := decodeID(c)
	if err != nil {
		return nil, err
	}
	conf, err := s.GetConfirmation(ctx, id)
	if err != nil {
		return nil, err
	}
	p := c.Principal
	// 本人：user_id 与 client_id 都与冻结值相同；否则按不存在处理，不泄露确认是否存在
	if conf == nil || conf.UserID != p.UserID || conf.ClientID != p.ClientID || !confirmationVisible(p, conf.CapabilityID) ||
		(p.Channel.External() && conf.Env != p.Env) { // 外部通道只返回本环境的确认（第 10.10.2 节）
		return nil, notFound("确认")
	}
	out := map[string]any{
		"id": conf.ID, "capabilityId": conf.CapabilityID, "status": conf.EffectiveStatus(s.d.Now()),
		"createdAt": conf.CreatedAt, "expiresAt": conf.ExpiresAt, "decidedAt": conf.DecidedAt,
	}
	addOutcome(out, conf)
	return result(out), nil
}

func addOutcome(out map[string]any, conf *PendingConfirmation) {
	if len(conf.Result) == 0 {
		return
	}
	switch conf.Status {
	case ConfirmationExecuted:
		out["result"] = conf.Result
	case ConfirmationFailed:
		out["error"] = conf.Result
	}
}

// loadOwnConfirmation 读取确认并校验浏览器会话用户 = 冻结的 user_id（第 10.6.3 节第 3 步，否则 403）。
func (s *Service) loadOwnConfirmation(ctx context.Context, c *contract.Call) (*PendingConfirmation, error) {
	id, err := decodeID(c)
	if err != nil {
		return nil, err
	}
	conf, err := s.GetConfirmation(ctx, id)
	if err != nil {
		return nil, err
	}
	if conf == nil {
		return nil, notFound("确认")
	}
	if conf.UserID != c.Principal.UserID {
		return nil, contract.Errorf(contract.CodeForbidden, "只有发起该操作的用户本人可以确认")
	}
	return conf, nil
}

func (s *Service) reauthRequired(conf *PendingConfirmation, p *contract.Principal) bool {
	return conf.RequiresReauth && s.d.Now().Sub(p.AuthTime) > s.d.ReauthWindow
}

// builtinClientName 返回内置发起方的显示名称；ok 为 false 时按 OAuth 客户端名称查询。
// Agent 任务（个人助理，ChannelAgent）发起的确认显示 "助理"：员工在对话里交代的事，
// 发起方不是 "平台界面" 或浏览器（ADR-217）。
func builtinClientName(clientID string, ch contract.Channel) (string, bool) {
	if ch == contract.ChannelAgent {
		return "助理", true
	}
	switch clientID {
	case contract.ClientWebConsole:
		return "平台界面", true
	case contract.ClientAssistant:
		return "AI 配置助手", true
	}
	if strings.HasPrefix(clientID, "workflow:") {
		return "流程", true
	}
	return "", false
}

// clientName 返回发起客户端的显示名称。
func clientName(ctx context.Context, tx pgx.Tx, clientID string, ch contract.Channel) (string, error) {
	if name, ok := builtinClientName(clientID, ch); ok {
		return name, nil
	}
	var name string
	err := tx.QueryRow(ctx, `SELECT name FROM platform.oauth_client WHERE id = $1`, clientID).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return clientID, nil
	}
	return name, err
}

func (s *Service) confirmationView(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	conf, err := s.loadOwnConfirmation(ctx, c)
	if err != nil {
		return nil, err
	}
	var name string
	if err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		name, err = clientName(ctx, tx, conf.ClientID, conf.Channel)
		return err
	}); err != nil {
		return nil, err
	}
	var args map[string]any
	_ = json.Unmarshal(conf.Args, &args)
	delete(args, "idempotency_key")
	for k, v := range args { // 加密保存的一次性输入不展示
		if str, ok := v.(string); ok && strings.HasPrefix(str, SealedArgPrefix) {
			args[k] = "***"
		}
	}
	if args == nil {
		args = map[string]any{}
	}
	out := map[string]any{
		"id": conf.ID, "capabilityId": conf.CapabilityID, "title": conf.CapabilityID, "app": appOfCapability(conf.CapabilityID),
		"clientId": conf.ClientID, "clientName": name, "risk": conf.Risk.String(), "args": args,
		"status": conf.EffectiveStatus(s.d.Now()), "createdAt": conf.CreatedAt, "expiresAt": conf.ExpiresAt,
		"requiresReauth": conf.RequiresReauth, "reauthRequired": s.reauthRequired(conf, c.Principal),
	}
	out["kind"] = ConfirmationKindSingle
	if conf.DecidedVia != "" {
		out["decidedVia"] = conf.DecidedVia
	}
	if conf.Kind == ConfirmationKindBatch { // 批量确认（ADR-387）：标题、名单、正文与逐项结果；不展示执行参数
		title, b, err := batchView(conf)
		if err != nil {
			return nil, err
		}
		out["kind"], out["title"], out["batch"], out["args"], out["app"] = ConfirmationKindBatch, title, b, map[string]any{}, ""
		addOutcome(out, conf)
		return result(out), nil
	}
	if conf.Preview != "" {
		out["preview"] = conf.Preview
	}
	if s.d.Catalog != nil {
		if info, ok := s.d.Catalog.CapabilityInfo(conf.CapabilityID); ok {
			out["title"], out["app"] = info.Title, info.App
			if len(info.Input) > 0 {
				out["inputSchema"] = info.Input
			}
		}
	}
	return result(out), nil
}

// confirmDecision 是一次确认决定（界面或微信，ADR-389）。
type confirmDecision struct {
	Approve      bool
	Instruction  string // 非空：modify（不执行，把要求交给助理）
	RememberRule bool   // 批量确认：记住会话内免确认
	Via          string // ui | wechat
	AuthTime     time.Time
}

func (s *Service) confirmationDecide(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Decision     string `json:"decision"`
		Instruction  string `json:"instruction"`
		RememberRule bool   `json:"rememberRule"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	conf, err := s.loadOwnConfirmation(ctx, c)
	if err != nil {
		return nil, err
	}
	d := confirmDecision{Approve: in.Decision == "approve", RememberRule: in.RememberRule, Via: DecidedViaUI, AuthTime: c.Principal.AuthTime}
	if in.Decision == "modify" {
		d.Instruction = strings.TrimSpace(in.Instruction)
		if d.Instruction == "" {
			return nil, validation("instruction", reasonRequired, "请说明要怎么改")
		}
		if _, isAgent := agentTaskIDFromClientID(conf.ClientID); !isAgent {
			return nil, validation("decision", reasonInvalid, "只有助理发起的操作可以要求修改")
		}
	}
	if d.Approve && s.reauthRequired(conf, c.Principal) {
		e := contract.Errorf(contract.CodeForbidden, "该操作需要重新认证后再确认")
		e.Hint = "请先完成重新认证（最近 5 分钟内）"
		e.Details = map[string]any{"reauthRequired": true}
		return nil, e
	}
	status := decisionStatus(d)
	// 第 10.6.3 节第 4.1 步：状态转换保证单次执行
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if err := s.markDecidedTx(ctx, tx, conf.ID, status, d.Via); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"id": conf.ID, "status": status}}, nil
	})
	if err != nil || res.Replayed {
		return res, err
	}
	out := s.afterDecision(ctx, conf, d)
	return result(out), nil
}

func decisionStatus(d confirmDecision) ConfirmationStatus {
	if d.Approve {
		return ConfirmationApproved
	}
	return ConfirmationRejected
}

// markDecidedTx 把仍为 pending 且未过期的确认置为决定后的状态并记录决定来源；否则 conflict（重复点击、另一处已处理、已过期）。
func (s *Service) markDecidedTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, status ConfirmationStatus, via string) error {
	tag, err := tx.Exec(ctx, batchQ("mark_decided"), id, string(status), s.d.Now(), via)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return contract.Errorf(contract.CodeConflict, "该确认已被处理或已过期")
	}
	return nil
}

// afterDecision 在状态转换提交后执行决定：拒绝 / 修改回灌助理；同意时单项立即执行，批量在后台逐项执行。返回 decide 的响应。
func (s *Service) afterDecision(ctx context.Context, conf *PendingConfirmation, d confirmDecision) map[string]any {
	if !d.Approve {
		// 用户拒绝：把拒绝结果回灌 Agent 任务（H4-2）；任务回到 running 由模型向用户解释/换方式，而非直接 blocked。
		// 修改：同样不执行，把员工的要求交给助理（ADR-387）。
		r := AgentConfirmationDeniedResult()
		if d.Instruction != "" {
			r = AgentConfirmationModifiedResult(d.Instruction)
		}
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		s.resumeAgentConfirmation(rctx, conf, r, true)
		cancel()
		return map[string]any{"id": conf.ID, "status": ConfirmationRejected}
	}
	if conf.Kind == ConfirmationKindBatch {
		if d.RememberRule {
			if a, err := parseBatchArgs(conf.Args); err == nil {
				if err := s.rememberBatchRule(ctx, conf, a); err != nil {
					s.d.Logger.Warn("保存会话内免确认规则失败", "confirmationId", conf.ID.String(), "error", err)
				}
			}
		}
		s.startBatch(ctx, conf, d.Via, nil, true)
		return map[string]any{"id": conf.ID, "status": ConfirmationApproved}
	}
	// 第 4.2–4.3 步：以冻结的 Principal 执行（跳过确认闸门），结果写入 result
	final, stored, once, agentResult, releaseExec := s.executeConfirmed(ctx, conf, &contract.Principal{AuthTime: d.AuthTime})
	if releaseExec != nil {
		defer releaseExec()
	}
	// agent_result 仅对 Agent 确认保存（完整结果/错误，供回灌与失败补偿）；pending_confirmation.result 仍只存 identProjection。
	var agentArg any
	if _, isAgent := agentTaskIDFromClientID(conf.ClientID); isAgent {
		agentArg = []byte(agentResult)
	}
	if err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.pending_confirmation SET status = $2, result = $3, agent_result = $4 WHERE id = $1 AND status = 'approved'`,
			conf.ID, string(final), []byte(stored), agentArg)
		return err
	}); err != nil {
		s.d.Logger.Warn("写入确认结果失败（由清理任务收敛）", "confirmationId", conf.ID.String(), "error", err)
	}
	// 执行成功或失败：把本次工具结果回灌 Agent 任务（H4-2）；任务回 running 从检查点继续。
	// 非 Agent 确认/任务已取消/超时/已恢复时 resume 为 no-op。
	// Agent 回灌使用完整执行结果（已剔除只返回一次的敏感字段）；pending_confirmation.result 仍只存 identProjection。
	resumeResult := agentResult
	if final != ConfirmationExecuted && !json.Valid(resumeResult) {
		resumeResult = AgentConfirmationDeniedResult()
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	s.resumeAgentConfirmation(rctx, conf, resumeResult, final != ConfirmationExecuted)
	cancel()
	out := map[string]any{"id": conf.ID, "status": final}
	if final == ConfirmationExecuted {
		out["result"] = withOnce(stored, once)
	} else {
		out["error"] = stored
	}
	return out
}

// withOnce 把只返回一次的密钥字段并入（不保存的）响应结果。
func withOnce(stored json.RawMessage, once map[string]any) json.RawMessage {
	if len(once) == 0 {
		return stored
	}
	m := map[string]any{}
	_ = json.Unmarshal(stored, &m)
	if m == nil {
		m = map[string]any{}
	}
	for k, v := range once {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	return b
}

// secretFields 取出结果中 SecretOutput 列出的字段（只用于本次响应）。
func (s *Service) secretFields(capabilityID string, v any) map[string]any {
	if s.d.Catalog == nil {
		return nil
	}
	info, ok := s.d.Catalog.CapabilityInfo(capabilityID)
	if !ok || len(info.SecretOutput) == 0 {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return nil
	}
	out := map[string]any{}
	for _, f := range info.SecretOutput {
		if x, ok := m[f]; ok {
			out[f] = x
		}
	}
	return out
}

// executeConfirmed 返回状态、写入 result 的内容（标识性字段或错误）、只在本次响应中出现的密钥字段、
// 给 Agent 任务回灌的完整结果（剔除敏感字段；审计 H4-2），以及执行占位释放函数（Agent 确认非 nil，调用方在回灌后 defer 释放；H4-3）。
func (s *Service) executeConfirmed(ctx context.Context, conf *PendingConfirmation, decider *contract.Principal) (ConfirmationStatus, json.RawMessage, map[string]any, json.RawMessage, func()) {
	if s.d.Confirmed == nil {
		e := errorJSON(contract.Errorf(contract.CodeUnavailable, "确认执行服务未启用"))
		return ConfirmationFailed, e, nil, e, nil
	}
	// Agent 任务：在任务行锁内校验等待状态/TTL 并写入执行占位（审计 H4-1/H4-3）；占位期间取消/超时迁移被拒绝。
	var releaseExec func()
	if taskID, ok := agentTaskIDFromClientID(conf.ClientID); ok {
		rel, rerr := s.reserveAgentExecution(ctx, taskID, conf.ID.String(), newAgentExecutionToken("confirmation", conf.ID.String(), s.d.Now()))
		if rerr != nil {
			e := errorJSON(rerr)
			return ConfirmationFailed, e, nil, e, nil
		}
		releaseExec = rel
	}
	frozen := &contract.Principal{
		UserID: conf.UserID, ClientID: conf.ClientID, Scopes: append([]string(nil), conf.Scopes...), Channel: conf.Channel, Env: conf.Env,
		AuthTime: decider.AuthTime, AllowedCaps: append([]string(nil), conf.AllowedCaps...), AgentOrigin: conf.AgentOrigin,
	}
	invokeCtx := ctx
	cancelInvoke := func() {}
	if agentExecutionTimeout > 0 {
		invokeCtx, cancelInvoke = context.WithTimeout(ctx, agentExecutionTimeout)
	}
	defer cancelInvoke()
	res, err := s.d.Confirmed.InvokeConfirmed(invokeCtx, frozen, conf.CapabilityID, conf.Args, conf.ID)
	if err != nil {
		s.d.Logger.Warn("确认后执行失败", "confirmation_id", conf.ID, "capability", conf.CapabilityID, "error", err)
		e := errorJSON(err)
		return ConfirmationFailed, e, nil, e, releaseExec
	}
	var v any
	if res != nil {
		v = res.Value
	}
	once := s.secretFields(conf.CapabilityID, v)
	stored := identProjection(v)
	if len(once) > 0 { // 密钥字段即使形似标识（…Id）也不写入 result
		var m map[string]any
		_ = json.Unmarshal(stored, &m)
		for k := range once {
			delete(m, k)
		}
		stored, _ = json.Marshal(m)
	}
	// 给 Agent 的完整结果：保留 rows/items 等业务数据，但剔除只返回一次的敏感字段；无法编码时退回 stored。
	agentResult := stored
	if v != nil {
		if m, ok := v.(map[string]any); ok {
			if len(once) > 0 {
				cp := make(map[string]any, len(m))
				for k, val := range m {
					if _, secret := once[k]; secret {
						continue
					}
					cp[k] = val
				}
				if b, jerr := json.Marshal(cp); jerr == nil {
					agentResult = rawJSON(b)
				}
			} else if b, jerr := json.Marshal(m); jerr == nil {
				agentResult = rawJSON(b)
			}
		}
	}
	return ConfirmationExecuted, stored, once, agentResult, releaseExec
}

// CleanupStats 是一次确认清理的统计。
type CleanupStats struct {
	Expired   int64 // pending → expired
	Recovered int64 // approved 超时但幂等表已 done → executed
	Failed    int64 // approved 超时 → failed
	Deleted   int64 // 超过 24 小时的终态记录
}

// interruptedMessage 是进程崩溃导致执行中断时写入的失败原因（第 10.6.3 节第 4.4 步）。
const interruptedMessage = "执行中断，请重新发起"

// CleanupConfirmations 是确认的清理任务（第 10.6.3 节第 4.4、6 步，第 4.5.5 节）：
// 过期的 pending 置为 expired；approved 超过 5 分钟仍未结束的按幂等表恢复为 executed 或置为 failed；
// 终态记录保留 24 小时后删除。由 worker 的定时任务调用。
func (s *Service) CleanupConfirmations(ctx context.Context) (CleanupStats, error) {
	var st CleanupStats
	var stale []*PendingConfirmation
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE platform.pending_confirmation SET status = 'expired' WHERE status = 'pending' AND expires_at <= now()`)
		if err != nil {
			return err
		}
		st.Expired = tag.RowsAffected()
		// 批量确认按最近一项的进展判定陈旧（逐项执行可能超过 5 分钟，ADR-387）。
		rows, err := tx.Query(ctx, `SELECT `+confirmationCols+` FROM platform.pending_confirmation
WHERE status = 'approved' AND decided_at < now() - interval '5 minutes'
  AND (kind <> 'batch' OR coalesce(progress_at, decided_at) < now() - interval '5 minutes')`)
		if err != nil {
			return err
		}
		stale, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (*PendingConfirmation, error) { return scanConfirmation(r) })
		return err
	})
	if err != nil {
		return st, fmt.Errorf("清理确认: %w", err)
	}
	for _, c := range stale {
		// 若关联 Agent 任务仍持有新鲜执行占位（长执行/确认回灌进行中），不抢先判定失败：留给下次清理（审计第十轮高 1 的竞态保护）。
		if s.confirmationExecutingFresh(ctx, c.ID) {
			continue
		}
		if c.Kind == ConfirmationKindBatch {
			final, err := s.finishInterruptedBatch(ctx, c)
			if err != nil {
				return st, fmt.Errorf("结束中断的批量确认 %s: %w", c.ID, err)
			}
			if final == ConfirmationExecuted {
				st.Recovered++
			} else {
				st.Failed++
			}
			continue
		}
		status, res, err := s.recoverConfirmation(ctx, c)
		if err != nil {
			return st, err
		}
		// agent_result 供 Agent 确认回灌/失败补偿使用（executed 用恢复结果；failed 用错误 JSON；非 Agent 保持 NULL）。
		var agentArg any
		if _, isAgent := agentTaskIDFromClientID(c.ClientID); isAgent {
			agentArg = []byte(res)
		}
		if err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `UPDATE platform.pending_confirmation SET status = $2, result = $3, agent_result = COALESCE($4::jsonb, agent_result) WHERE id = $1 AND status = 'approved'`,
				c.ID, string(status), []byte(res), agentArg)
			if err == nil && tag.RowsAffected() == 1 {
				if status == ConfirmationExecuted {
					st.Recovered++
				} else {
					st.Failed++
				}
			}
			return err
		}); err != nil {
			return st, fmt.Errorf("恢复确认 %s: %w", c.ID, err)
		}
	}
	err = s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM platform.pending_confirmation
WHERE (status IN ('executed', 'failed', 'rejected') AND decided_at < now() - interval '24 hours')
   OR (status = 'expired' AND expires_at < now() - interval '24 hours')`)
		st.Deleted = tag.RowsAffected()
		return err
	})
	if err != nil {
		return st, fmt.Errorf("删除过期确认: %w", err)
	}
	return st, nil
}

// confirmationExecutingFresh 报告确认关联的 Agent 任务是否仍持有新鲜执行占位（执行/回灌进行中）；用于清理跳过竞态。
func (s *Service) confirmationExecutingFresh(ctx context.Context, confID uuid.UUID) bool {
	var used []byte
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT used FROM platform.agent_task WHERE state = 'waiting_approval' AND waiting_for->>'id' = $1 LIMIT 1`, confID.String()).Scan(&used)
	})
	if err != nil {
		return false
	}
	ex := parseAgentExecuting(rawJSON(bytes.TrimSpace(used)))
	return ex != "" && agentExecutionFresh(ex, s.d.Now())
}

// recoverConfirmation 按确认执行时使用的幂等键查幂等表：已 done 则 executed，否则 failed。
func (s *Service) recoverConfirmation(ctx context.Context, c *PendingConfirmation) (ConfirmationStatus, json.RawMessage, error) {
	var frozen struct {
		Key string `json:"idempotency_key"`
	}
	_ = json.Unmarshal(c.Args, &frozen)
	key := frozen.Key
	if key == "" {
		key = "confirm:" + c.ID.String()
	}
	row, err := s.GetIdempotency(ctx, confirmationApp(c),
		IdempotencyKey{PrincipalID: c.UserID, ClientID: c.ClientID, CapabilityID: c.CapabilityID, Key: key})
	if err != nil && !appMissingDeep(err) {
		return "", nil, err
	}
	if row != nil && row.Status == IdempotencyDone {
		res := row.Result
		if len(res) == 0 {
			res = json.RawMessage(`null`)
		}
		return ConfirmationExecuted, res, nil
	}
	b, _ := json.Marshal(map[string]any{"code": contract.CodeInternal, "message": interruptedMessage})
	return ConfirmationFailed, b, nil
}

// appMissingDeep 在错误链中查找应用不存在的数据库错误。
func appMissingDeep(err error) bool {
	for e := err; e != nil; e = errors.Unwrap(e) {
		if appMissing(e) {
			return true
		}
	}
	return false
}

// CleanupIdempotency 删除 24 小时前的幂等行（第 10.7 节：保留 24 小时，每小时清理）：platform.idempotency 与各 active 应用的幂等表。
func (s *Service) CleanupIdempotency(ctx context.Context) error {
	if err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM platform.idempotency WHERE created_at < now() - interval '24 hours'`)
		return err
	}); err != nil {
		return fmt.Errorf("清理平台幂等行: %w", err)
	}
	apps, err := s.activeAppKeys(ctx)
	if err != nil {
		return err
	}
	// v2：存在测试环境的应用另清理 app_<key>_test_sys.idempotency（第 6.20.3 节）。
	tests, err := s.appKeysWhere(ctx, `status = 'active' AND test_env_status IN ('ready', 'syncing', 'blocked', 'failed')`)
	if err != nil {
		return err
	}
	for _, k := range tests {
		apps = append(apps, store.AppRef(k, contract.EnvTest))
	}
	for _, app := range apps {
		err := s.idemTx(ctx, app, uuid.Nil, false, func(ctx context.Context, tx pgx.Tx, table string) error {
			_, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE created_at < now() - interval '24 hours'`)
			return err
		})
		if err != nil && !appMissingDeep(err) {
			return fmt.Errorf("清理应用 %s 的幂等行: %w", app, err)
		}
	}
	return nil
}

// confirmationApp 返回确认所属能力的幂等表所在应用引用（测试环境为 "<key>@test"；平台能力为空）。
func confirmationApp(c *PendingConfirmation) string {
	app := appOfCapability(c.CapabilityID)
	if app == "" {
		return ""
	}
	return store.AppRef(app, c.Env)
}
