package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 对外发送闸门 connector_send（第 23.5.4 节，ADR-405～408）。
//
//	助理 connector_send({connector, items:[{argv, note}]})
//	  → 逐项按分类表确认是对外动作（只读 / 对内写提示改用 connector_run；屏蔽的说明原因）
//	  → 逐项加 --dry-run 在员工沙箱里预演；按 commands.yaml 的 target / content 取出目标与内容
//	  → 目标 ID 换成名称（飞书查人 / 查群；钉钉按预演输出；企业微信对照同一会话的 sessions list）
//	  → 任何一项没通过：整批不提交，逐项返回给助理修正（员工只确认一次，不出半张卡）
//	  → 汇总成一张批量确认（r7confirm：CreateBatchConfirmation），对话里已有覆盖这些目标的会话内免确认规则时直接执行
//	  → 员工确认后由本执行器按冻结的 argv 逐条执行（追加 confirm_flag），内容与冻结时不一致的不执行
//
// 冻结内容在批量确认的 args 里（args_hash 复核整批）；本执行器另外逐项复核：从冻结的 argv 重新取出的内容（含正文文件、附件指纹）
// 必须与确认卡上展示的完全一致，否则该项不执行。

// connectorSendExecutor 是批量确认执行器名（pending_confirmation.capability_id = platform.batch.connector_send）。
const connectorSendExecutor = "connector_send"

const (
	connectorSendMaxItems   = 100
	connectorSendMaxNote    = 200
	connectorSendMaxText    = 4000     // 确认卡上一项内容的最大字数（正文文件超出部分省略）
	connectorSendMaxFile    = 32 << 20 // 附件指纹最多读 32 MB
	connectorSendDryRunFlag = "--dry-run"
	connectorSendRulePrefix = connectorSendExecutor + "|"
)

const agentConnectorSendSchema = `{"type":"object","properties":{` +
	`"connector":{"type":"string","minLength":1,"maxLength":64,"description":"连接器名称（见【连接器】小节）"},` +
	`"items":{"type":"array","minItems":1,"maxItems":100,"description":"这一批要做的对外动作，每项一条命令；发给多人就放多项，员工只确认一次","items":{"type":"object","properties":{` +
	`"argv":{"type":"array","minItems":1,"maxItems":128,"items":{"type":"string","maxLength":16000},"description":"命令参数（不含程序名），写成真正执行的样子，不要加 --dry-run、--yes"},` +
	`"note":{"type":"string","maxLength":200,"description":"一句中文说明这一项（如：通知张三评审改期）"}},` +
	`"required":["argv"],"additionalProperties":false}}},` +
	`"required":["connector","items"],"additionalProperties":false}`

// connectorSendSpec 是 commands.yaml 里一条对外规则的闸门配置。
type connectorSendSpec struct {
	TargetFlags  []string
	ContentFlags []string
	Resolve      string
	IdentityFlag string
	ConfirmFlag  string
}

func connectorSendSpecOf(r *ConnectorCommandRule) connectorSendSpec {
	if r == nil {
		return connectorSendSpec{}
	}
	sub := func(key string) ([]string, string) {
		m, ok := r.Extra[key].(map[string]any)
		if !ok {
			return nil, ""
		}
		var flags []string
		if raw, ok := m["flags"].([]any); ok {
			for _, x := range raw {
				if s, ok := x.(string); ok && s != "" {
					flags = append(flags, s)
				}
			}
		}
		res, _ := m["resolve"].(string)
		return flags, strings.TrimSpace(res)
	}
	sp := connectorSendSpec{IdentityFlag: connectorRuleString(r, "identity_flag"), ConfirmFlag: connectorRuleString(r, "confirm_flag")}
	sp.TargetFlags, sp.Resolve = sub("target")
	sp.ContentFlags, _ = sub("content")
	if sp.ConfirmFlag == "null" {
		sp.ConfirmFlag = ""
	}
	return sp
}

type connectorFlagPair struct{ Flag, Value string }

// connectorFlagPairs 按 argv 顺序取出这些参数的值（--x 值 或 --x=值，可重复）；缺值的参数忽略。
func connectorFlagPairs(argv, flags []string) []connectorFlagPair {
	var out []connectorFlagPair
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		for _, f := range flags {
			if a == f {
				if i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "--") {
					out = append(out, connectorFlagPair{f, argv[i+1]})
					i++
				}
				break
			}
			if v, ok := strings.CutPrefix(a, f+"="); ok {
				out = append(out, connectorFlagPair{f, v})
				break
			}
		}
	}
	return out
}

func connectorFlagValues(argv, flags []string) []string {
	var out []string
	for _, p := range connectorFlagPairs(argv, flags) {
		out = append(out, p.Value)
	}
	return out
}

// connectorStripFlag 去掉 argv 里的某个开关参数（--x 与 --x=…）。
func connectorStripFlag(argv []string, flag string) []string {
	out := make([]string, 0, len(argv))
	for _, a := range argv {
		if a == flag || strings.HasPrefix(a, flag+"=") {
			continue
		}
		out = append(out, a)
	}
	return out
}

// ---- --json 参数（企业微信）：目标与内容写在 JSON 里 ----

var (
	connectorJSONTargetKeys  = []string{"chat_id", "chatid", "userid", "userids", "user_id", "to", "cc", "bcc", "receivers"}
	connectorJSONContentKeys = []string{"subject", "title", "content", "text", "body"}
)

func decodeJSONValue(raw string) (any, bool) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return nil, false
	}
	return v, true
}

// orderedKeys 先按 prio 顺序，再按字母序，保证结果稳定。
func orderedKeys(m map[string]any, prio []string) []string {
	keys := make([]string, 0, len(m))
	for _, k := range prio {
		if _, ok := m[k]; ok {
			keys = append(keys, k)
		}
	}
	rest := make([]string, 0, len(m))
	for k := range m {
		if !slices.Contains(prio, k) {
			rest = append(rest, k)
		}
	}
	slices.Sort(rest)
	return append(keys, rest...)
}

func jsonStringLeaves(v any, out *[]string) {
	switch x := v.(type) {
	case string:
		if strings.TrimSpace(x) != "" {
			*out = append(*out, x)
		}
	case []any:
		for _, e := range x {
			jsonStringLeaves(e, out)
		}
	case map[string]any:
		for _, k := range orderedKeys(x, nil) {
			jsonStringLeaves(x[k], out)
		}
	}
}

func jsonTargets(v any, out *[]string) {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			jsonTargets(e, out)
		}
	case map[string]any:
		for _, k := range orderedKeys(x, connectorJSONTargetKeys) {
			if slices.Contains(connectorJSONTargetKeys, k) {
				jsonStringLeaves(x[k], out)
			} else {
				jsonTargets(x[k], out)
			}
		}
	}
}

func jsonContent(v any, out *[]string) {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			jsonContent(e, out)
		}
	case map[string]any:
		for _, k := range orderedKeys(x, connectorJSONContentKeys) {
			if s, ok := x[k].(string); ok && slices.Contains(connectorJSONContentKeys, k) {
				if strings.TrimSpace(s) == "" {
					continue
				}
				if k == "subject" || k == "title" {
					s = "主题：" + s
				}
				*out = append(*out, s)
				continue
			}
			jsonContent(x[k], out)
		}
	}
}

// connectorSendTargets 从 argv 取出目标的原始值（ID、邮箱、姓名）；--json 里的按键名取。
func connectorSendTargets(sp connectorSendSpec, argv []string) []string {
	var out []string
	for _, p := range connectorFlagPairs(argv, sp.TargetFlags) {
		if p.Flag == "--json" {
			if v, ok := decodeJSONValue(p.Value); ok {
				jsonTargets(v, &out)
			}
			continue
		}
		if strings.TrimSpace(p.Value) != "" {
			out = append(out, p.Value)
		}
	}
	return out
}

// connectorSendBody 是一项的展示内容与附件指纹（执行前复核）。
type connectorSendBody struct {
	Text  string
	Files map[string]string // 参数里的路径 → SHA-256
}

var (
	connectorTextFileFlags = []string{"--body-file", "--content-file", "--text-file", "--markdown-file"}
	// bounded: 只读常量表，初始化后不再写入。
	connectorAttachFileFlags = map[string]string{"--file": "附件：", "--attach": "附件：", "--attachment": "附件：", "--image": "图片：", "--video": "视频：", "--audio": "语音："}
	// bounded: 只读常量表，初始化后不再写入。
	connectorLabeledFlags = map[string]string{"--subject": "主题：", "--summary": "主题：", "--title": "主题：", "--start": "开始：", "--end": "结束："}
)

// connectorSendContent 取出一项的内容：主题、正文、附件分行；正文文件读出来展示，附件只列文件名；文件都记指纹。
// 没有内容参数时展示命令本身（员工看得到要执行什么）。read 按参数里的路径读文件（为空时不能读文件）。
func connectorSendContent(sp connectorSendSpec, argv []string, read func(p string) (string, error)) (connectorSendBody, error) {
	out := connectorSendBody{}
	var parts []string
	readFile := func(p string) (string, error) {
		if read == nil {
			return "", fmt.Errorf("读不到文件 %s", p)
		}
		s, err := read(p)
		if err != nil {
			return "", err
		}
		if out.Files == nil {
			out.Files = map[string]string{}
		}
		out.Files[p] = sha256Hex([]byte(s))
		return s, nil
	}
	for _, p := range connectorFlagPairs(argv, sp.ContentFlags) {
		switch {
		case p.Flag == "--json":
			if v, ok := decodeJSONValue(p.Value); ok {
				jsonContent(v, &parts)
			}
		case slices.Contains(connectorTextFileFlags, p.Flag):
			s, err := readFile(p.Value)
			if err != nil {
				return out, err
			}
			parts = append(parts, strings.TrimRight(s, "\n"))
		case connectorAttachFileFlags[p.Flag] != "":
			if _, err := readFile(p.Value); err != nil {
				return out, err
			}
			parts = append(parts, connectorAttachFileFlags[p.Flag]+path.Base(p.Value))
		default:
			if strings.TrimSpace(p.Value) == "" {
				continue
			}
			parts = append(parts, connectorLabeledFlags[p.Flag]+p.Value)
		}
	}
	if len(parts) == 0 {
		out.Text = "将执行：" + strings.Join(argv, " ")
	} else {
		out.Text = strings.Join(parts, "\n")
	}
	if r := []rune(out.Text); len(r) > connectorSendMaxText {
		out.Text = string(r[:connectorSendMaxText]) + "…（后面还有内容，在平台查看文件）"
	}
	return out, nil
}

// ---- 确认卡的标题、动作词、身份 ----

var (
	connectorMessageTitles = []string{"发消息", "回复消息", "发私聊消息", "发群消息", "在话题里发消息", "回复话题"}
	connectorMailTitles    = []string{"发邮件", "回复邮件", "回复全部", "转发邮件"}
)

func allIn(list, set []string) bool {
	for _, s := range list {
		if !slices.Contains(set, s) {
			return false
		}
	}
	return len(list) > 0
}

// connectorSendTitle 生成确认卡标题与动作词："通过飞书发送 12 条消息" / "发送"。
func connectorSendTitle(conn string, titles []string) (string, string) {
	n := len(titles)
	switch {
	case allIn(titles, connectorMessageTitles):
		return fmt.Sprintf("通过%s发送 %d 条消息", conn, n), "发送"
	case allIn(titles, connectorMailTitles):
		return fmt.Sprintf("通过%s发送 %d 封邮件", conn, n), "发送"
	}
	same := n > 0 && titles[0] != ""
	for _, t := range titles {
		if t != titles[0] {
			same = false
		}
	}
	if same {
		if n == 1 {
			return "通过" + conn + titles[0], "执行"
		}
		return fmt.Sprintf("通过%s%s（%d 项）", conn, titles[0], n), "执行"
	}
	return fmt.Sprintf("通过%s执行 %d 项对外操作", conn, n), "执行"
}

func connectorBotName(name, title string) string {
	switch name {
	case "lark":
		return "你关联的飞书应用"
	case "wecom":
		return "你授权的企业微信机器人"
	case "dingtalk":
		return "钉钉机器人"
	}
	return title + "应用"
}

// connectorSendIdentity 生成身份一行与卡片底部提示（钉钉本人身份发出的消息不能撤回）。
func connectorSendIdentity(name, title, action string, idents []string) (string, string) {
	user, bot := slices.Contains(idents, "user"), slices.ContainsFunc(idents, func(s string) bool { return s != "user" })
	var id, note string
	switch {
	case user && bot:
		id = "部分以你本人、部分以" + connectorBotName(name, title) + "的名义" + action
	case user:
		id = "以你本人的名义" + action
	default:
		id = "以" + connectorBotName(name, title) + "的名义" + action
	}
	if name == "dingtalk" && user {
		note = "钉钉以你本人身份发出的消息不能撤回，请确认无误再发送"
	}
	return id, note
}

// connectorDefaultIdentity：没有写 --as 时的身份。飞书个人授权时是本人；钉钉默认本人；企业微信是员工扫码授权的机器人（ADR-493）。
func connectorDefaultIdentity(name, mode string) string {
	switch name {
	case "lark":
		if mode == ConnectorModePersonal {
			return "user"
		}
		return "bot"
	case "wecom":
		return "bot"
	}
	return "user"
}

// ---- 会话内免确认（ADR-407）：键 = 连接器 + 目标集合；之后发给子集直接执行 ----

func uniqSorted(xs []string) []string {
	out := slices.Clone(xs)
	slices.Sort(out)
	return slices.Compact(out)
}

func connectorSendRuleKey(name string, targets []string) string {
	return connectorSendRulePrefix + name + "|" + strings.Join(uniqSorted(targets), "\n")
}

func connectorSendRuleCovers(key, name string, targets []string) bool {
	rest, ok := strings.CutPrefix(key, connectorSendRulePrefix+name+"|")
	if !ok || len(targets) == 0 {
		return false
	}
	allowed := strings.Split(rest, "\n")
	for _, t := range targets {
		if !slices.Contains(allowed, t) {
			return false
		}
	}
	return true
}

// connectorSendMatchRule 在对话的免确认规则里找覆盖这些目标的一条，返回它的键与名称。
func connectorSendMatchRule(raw []byte, name string, targets []string) (string, string) {
	var rules []batchRule
	if len(raw) == 0 || json.Unmarshal(raw, &rules) != nil {
		return "", ""
	}
	for _, r := range rules {
		if connectorSendRuleCovers(r.Key, name, targets) {
			return r.Key, r.Label
		}
	}
	return "", ""
}

// ---- 名称反查 ----

var connectorNameKeys = []string{"name", "chat_name", "chatName", "user_name", "userName", "nickName", "nickname", "nick", "realName", "displayName", "groupName", "conversationName", "title"}

// firstJSONName 按层次找第一个名称字段（越浅越优先）。
func firstJSONName(raw string) string {
	v, ok := decodeJSONValue(firstJSONObject(raw))
	if !ok {
		return ""
	}
	queue := []any{v}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		switch x := cur.(type) {
		case map[string]any:
			for _, k := range connectorNameKeys {
				if s, ok := x[k].(string); ok && strings.TrimSpace(s) != "" {
					return s
				}
			}
			for _, k := range orderedKeys(x, nil) {
				queue = append(queue, x[k])
			}
		case []any:
			queue = append(queue, x...)
		}
	}
	return ""
}

// jsonNamesAll 取出全部名称字段（去重、保持顺序），用于钉钉预演输出里解析出的收件人。
func jsonNamesAll(raw string) []string {
	v, ok := decodeJSONValue(firstJSONObject(raw))
	if !ok {
		return nil
	}
	var out []string
	var walk func(any)
	walk = func(cur any) {
		switch x := cur.(type) {
		case map[string]any:
			for _, k := range connectorNameKeys {
				if s, ok := x[k].(string); ok && strings.TrimSpace(s) != "" && !slices.Contains(out, s) {
					out = append(out, s)
					break
				}
			}
			for _, k := range orderedKeys(x, nil) {
				walk(x[k])
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(v)
	return out
}

// wecomSessionNames 解析企业微信 sessions list（JSON 或分页的 NDJSON）：会话 ID → 名称。
func wecomSessionNames(raw string) map[string]string {
	out := map[string]string{}
	var walk func(any)
	walk = func(cur any) {
		switch x := cur.(type) {
		case map[string]any:
			id, _ := x["chat_id"].(string)
			if id == "" {
				id, _ = x["chatid"].(string)
			}
			if id != "" {
				for _, k := range []string{"chat_name", "chatname", "name"} {
					if s, ok := x[k].(string); ok && s != "" {
						out[id] = s
						break
					}
				}
			}
			for _, k := range orderedKeys(x, nil) {
				walk(x[k])
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	for _, line := range strings.Split(raw, "\n") {
		if v, ok := decodeJSONValue(strings.TrimSpace(line)); ok {
			walk(v)
		}
	}
	return out
}

// ================= 工具与执行器 =================

// connectorGate 实现 connector_send（agentConnectorSender）与批量确认执行器（BatchExecutor）。
type connectorGate struct{ s *Service }

// EnableConnectorSend 开启对外发送闸门（cmd/zeokeel 装配时调用）：下发 connector_send，并登记批量确认执行器。
func (s *Service) EnableConnectorSend() {
	g := &connectorGate{s: s}
	s.setConnectorSender(g)
	s.RegisterBatchExecutor(connectorSendExecutor, g)
}

// ConnectorSendEnabled 报告对外发送闸门是否已开启（装配自检用）。
func (s *Service) ConnectorSendEnabled() bool {
	return s.connectorSender() != nil && s.batchExecutor(connectorSendExecutor) != nil
}

func (g *connectorGate) Def() AgentToolDef {
	return AgentToolDef{Name: AgentToolConnectorSend, Title: "通过连接器对外发送",
		Description: "把一批对外动作（发消息、发邮件、邀请参会人、审批等别人会收到或受影响的命令）一次提交：平台逐项预演、把目标换成姓名或群名，" +
			"汇总成一张确认卡请员工确认一次，确认后由平台逐条执行并返回逐项结果。同一批要发的内容放在一起提交，不要逐条提交。" +
			"预演没通过的项会逐项返回原因，修正后把整批重新提交。",
		InputSchema: json.RawMessage(agentConnectorSendSchema)}
}

type connectorSendInput struct {
	Connector string `json:"connector"`
	Items     []struct {
		Argv []string `json:"argv"`
		Note string   `json:"note"`
	} `json:"items"`
}

// connectorSendPayload 是冻结在批量确认里的执行参数（不展示）。
type connectorSendPayload struct {
	Connector   string            `json:"connector"`
	Argv        []string          `json:"argv"`
	ConfirmFlag string            `json:"confirmFlag,omitempty"`
	Targets     []string          `json:"targets,omitempty"`
	Files       map[string]string `json:"files,omitempty"`
	Audit       map[string]any    `json:"audit"`
}

// sendPrepared 是预演通过的一项。
type sendPrepared struct {
	item     BatchItem
	title    string
	identity string
	targets  []string
}

func (g *connectorGate) Send(ctx context.Context, task *Task, call agentToolCall) agentConnectorOutcome {
	s := g.s
	var in connectorSendInput
	if call.InputError != "" || json.Unmarshal(call.Input, &in) != nil || strings.TrimSpace(in.Connector) == "" || len(in.Items) == 0 {
		return agentConnectorErr("invalid_input", "connector、items 必填，items 每项是 {argv, note}", nil)
	}
	if len(in.Items) > connectorSendMaxItems {
		return agentConnectorErr("invalid_input", fmt.Sprintf("一批最多 %d 项，请分成几批提交", connectorSendMaxItems), nil)
	}
	name := in.Connector
	exec, err := s.ConnectorExec(ctx, task.UserID, task.ConversationID, name)
	if err != nil {
		return s.agentConnectorUnavailable(ctx, task, name, err)
	}
	title := exec.Manifest.Title
	card := agentConnectorCard(name, title, ConnectorStatusAvailable)
	card["kind"] = ConnectorKindOutbound
	read := g.workspaceReader(ctx, task)
	cache := map[string]string{}
	var prepared []sendPrepared
	results := make([]map[string]any, len(in.Items))
	bad := 0
	fail := func(i int, msg string) {
		results[i] = map[string]any{"index": i + 1, "ok": false, "error": msg}
		bad++
	}
	for i, it := range in.Items {
		if err := ValidateConnectorArgv(it.Argv); err != nil {
			fail(i, err.Error())
			continue
		}
		argv := connectorStripFlag(it.Argv, connectorSendDryRunFlag)
		note := truncateAgentRunes(strings.TrimSpace(it.Note), connectorSendMaxNote)
		v := ClassifyConnectorCommand(exec.Commands, argv)
		switch v.Kind {
		case ConnectorKindBlocked:
			fail(i, v.Reason+"。不要换别的命令绕过，请向员工说明")
			continue
		case ConnectorKindRead:
			fail(i, "这是查看类命令，不需要员工确认：请改用 connector_run 执行，不要放进 connector_send")
			continue
		case ConnectorKindSelfWrite:
			fail(i, "这条命令只改员工自己的东西，不需要员工确认：请改用 connector_run 执行，不要放进 connector_send")
			continue
		}
		sp := connectorSendSpecOf(v.Rule)
		sp.ConfirmFlag = v.ConfirmFlag
		// 预演：不执行，只校验参数与目标（钉钉在这里解析姓名 / 群名，零命中、多候选会失败）。
		// 命令行没有 --dry-run 的连接器不预演（ADR-498）：带上它会报错甚至被当作普通参数执行。
		res := &AgentShellResult{}
		verdict := ConnectorRunVerdict{Status: ConnectorRunOK}
		if nd, ok := s.connectorDriver(name).(ConnectorWithoutDryRun); !ok || !nd.WithoutDryRun() {
			var err error
			res, err = s.execConnectorCommand(ctx, task, exec, append(slices.Clone(argv), connectorSendDryRunFlag))
			if err != nil {
				msg := "暂时没能在沙箱里预演" + title + "命令，请稍后再试"
				if ce := contract.AsError(err); ce != nil && ce.Message != "" {
					msg = ce.Message
				}
				return agentConnectorErr("connector_exec_failed", msg, map[string]any{"connector": card})
			}
			verdict = classifyConnectorResult(s.connectorDriver(name), exec.Mode, res)
		}
		switch verdict.Status {
		case ConnectorRunExpired:
			s.advanceConnectorAccount(ctx, task.UserID, name, exec, verdict)
			if exec.Mode == ConnectorModePersonal {
				return s.agentConnectorNeedAuth(ctx, task, name, title, ConnectorStatusExpired, connectorError(ConnectorReasonExpired, title))
			}
			fail(i, orDefault(verdict.Message, title+"的授权已失效"))
			continue
		case ConnectorRunUnreachable:
			s.advanceConnectorAccount(ctx, task.UserID, name, exec, verdict)
			return agentConnectorErr(ConnectorReasonUnreachable, orDefault(verdict.Message, "暂时连不上"+title)+"，这一批没有提交，请稍后再试", map[string]any{"connector": card})
		case ConnectorRunFailed:
			fail(i, "预演没通过："+orDefault(verdict.Message, connectorOutputHint(res)))
			continue
		}
		body, err := connectorSendContent(sp, argv, read)
		if err != nil {
			fail(i, err.Error())
			continue
		}
		targets := connectorSendTargets(sp, argv)
		display, err := g.resolveTargets(ctx, task, exec, sp, targets, res.Stdout, cache)
		if err != nil {
			fail(i, err.Error())
			continue
		}
		if display == "" {
			display = orDefault(note, orDefault(v.Title, "对外操作"))
		}
		ident := connectorDefaultIdentity(name, exec.Mode)
		if sp.IdentityFlag != "" {
			if vs := connectorFlagValues(argv, []string{sp.IdentityFlag}); len(vs) > 0 {
				ident = vs[len(vs)-1]
			}
		}
		payload, _ := json.Marshal(connectorSendPayload{Connector: name, Argv: argv, ConfirmFlag: sp.ConfirmFlag, Targets: targets, Files: body.Files,
			Audit: map[string]any{"connector": name, "command": ConnectorCommandText(argv)}})
		prepared = append(prepared, sendPrepared{item: BatchItem{Target: display, Content: body.Text, Payload: payload}, title: v.Title, identity: ident, targets: targets})
		results[i] = map[string]any{"index": i + 1, "ok": true, "target": display}
	}
	if bad > 0 {
		raw, _ := json.Marshal(map[string]any{
			"error": map[string]any{"code": "send_precheck_failed", "message": fmt.Sprintf(
				"这一批有 %d 项预演没通过，整批都没有提交给员工确认。请按每项的原因修正（收件人不对就先用 connector_run 查清楚；确实发不了的去掉并告诉员工），然后把整批重新提交。", bad)},
			"items": results,
		})
		card["precheckFailed"] = bad
		return agentConnectorOutcome{Raw: raw, IsError: true, Extra: map[string]any{"connector": card}}
	}
	return g.submit(ctx, task, exec, card, prepared)
}

// submit 汇总成一张批量确认；已有覆盖这些目标的会话内免确认规则时直接执行。
func (g *connectorGate) submit(ctx context.Context, task *Task, exec *ConnectorExec, card map[string]any, prepared []sendPrepared) agentConnectorOutcome {
	s := g.s
	name, title := exec.Manifest.Name, exec.Manifest.Title
	titles := make([]string, len(prepared))
	idents := make([]string, len(prepared))
	items := make([]BatchItem, len(prepared))
	var all []string
	ruleOK := exec.AllowSessionRule
	for i, p := range prepared {
		titles[i], idents[i], items[i] = p.title, p.identity, p.item
		if len(p.targets) == 0 {
			ruleOK = false // 看不出对象的命令（表外命令、直接调用接口）不套用 "发给这些人不用问"
		}
		all = append(all, p.targets...)
	}
	batchTitle, action := connectorSendTitle(title, titles)
	identity, note := connectorSendIdentity(name, title, action, idents)
	in := BatchConfirmationInput{UserID: task.UserID, TaskID: task.ID, Executor: connectorSendExecutor, Title: batchTitle, Action: action,
		Identity: identity, Note: note, Items: items, AutoApprove: s.agentAutoApprove(ctx, task)}
	if ruleOK {
		in.RuleKey, in.RuleLabel = connectorSendRuleKey(name, all), connectorSendRuleLabel(title, items)
		if task.ConversationID != uuid.Nil {
			var raw []byte
			_ = s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
				err := tx.QueryRow(ctx, batchQ("conversation_batch_rules"), task.ConversationID, task.UserID).Scan(&raw)
				if errors.Is(err, pgx.ErrNoRows) {
					return nil
				}
				return err
			})
			if k, l := connectorSendMatchRule(raw, name, all); k != "" {
				in.RuleKey, in.RuleLabel = k, l
			}
		}
	}
	created, err := s.CreateBatchConfirmation(ctx, in)
	if err != nil {
		msg := "没能提交确认，请稍后再试"
		if ce := contract.AsError(err); ce != nil && ce.Message != "" {
			msg = ce.Message
		}
		return agentConnectorErr("send_failed", msg, map[string]any{"connector": card})
	}
	card["title"] = title
	if created.Ruled {
		st := created.Status
		var m map[string]any
		_ = json.Unmarshal(batchAgentResult(st), &m)
		m["ruled"] = true
		m["message"] = "员工在本次对话里设置过发给这些对象不用再问，平台没有再请员工确认，已直接" + action + "。"
		raw, _ := json.Marshal(m)
		card["batch"] = map[string]any{"confirmationId": created.ConfirmationID.String(), "title": batchTitle, "ruled": true,
			"total": st.Total, "succeeded": st.Succeeded, "failed": st.Failed}
		return agentConnectorOutcome{Raw: raw, IsError: st.Succeeded == 0, SideEffect: true, Extra: map[string]any{"connector": card}}
	}
	id := created.ConfirmationID.String()
	raw, _ := json.Marshal(map[string]any{"status": "waiting_confirmation", "confirmationId": id})
	card["batch"] = map[string]any{"confirmationId": id, "title": batchTitle, "total": len(items)}
	return agentConnectorOutcome{Raw: raw, SideEffect: true, Wait: &WaitingFor{Type: WaitingConfirmation, ID: id},
		Extra: map[string]any{"connector": card, "pending": "confirmation", "confirmationId": id}}
}

// connectorSendRuleLabel 是规则的展示名："飞书 · 张三、李四、王五 等 12 人"。
func connectorSendRuleLabel(title string, items []BatchItem) string {
	var names []string
	for _, it := range items {
		if !slices.Contains(names, it.Target) {
			names = append(names, it.Target)
		}
	}
	label := title + " · " + strings.Join(names[:min(3, len(names))], "、")
	if len(names) > 3 {
		label += fmt.Sprintf(" 等 %d 个对象", len(names))
	}
	return label
}

// connectorOutputHint 在驱动没给出说明时取输出里的一段作为原因。
func connectorOutputHint(res *AgentShellResult) string {
	s := strings.TrimSpace(res.Stderr)
	if s == "" {
		s = strings.TrimSpace(res.Stdout)
	}
	if s == "" {
		return "命令返回了错误，请检查参数"
	}
	return truncateAgentRunes(s, 300)
}

// resolveTargets 把目标换成名称（第 23.5.4 节）：飞书查人 / 查群；钉钉按预演输出；企业微信对照同一会话的 sessions list。
func (g *connectorGate) resolveTargets(ctx context.Context, task *Task, exec *ConnectorExec, sp connectorSendSpec, targets []string, dryOut string, cache map[string]string) (string, error) {
	title := exec.Manifest.Title
	lookup := func(key string, argv []string) (string, string, bool) {
		if v, ok := cache[key]; ok {
			return v, "", true
		}
		res, err := g.s.execConnectorCommand(ctx, task, exec, argv)
		if err != nil {
			return "", "暂时查不到", false
		}
		v := classifyConnectorResult(g.s.connectorDriver(exec.Manifest.Name), exec.Mode, res)
		if v.Status != ConnectorRunOK {
			return "", orDefault(v.Message, connectorOutputHint(res)), false
		}
		cache[key] = res.Stdout
		return res.Stdout, "", true
	}
	var names []string
	switch sp.Resolve {
	case "lark_id":
		for _, t := range targets {
			argv := []string{"contact", "+get-user", "--user-id", t}
			what := "这个人"
			if strings.HasPrefix(t, "oc_") {
				argv, what = []string{"im", "chats", "get", "--chat-id", t}, "这个群"
			}
			out, msg, ok := lookup("lark:"+t, argv)
			if !ok {
				return "", fmt.Errorf("在%s里找不到%s（%s）：%s。请先用 connector_run 查到正确的人或群", title, what, t, msg)
			}
			n := firstJSONName(out)
			if n == "" {
				n = t
			}
			names = append(names, n)
		}
	case "lark_message":
		for _, t := range targets {
			out, msg, ok := lookup("larkmsg:"+t, []string{"im", "+messages-mget", "--message-ids", t})
			if !ok {
				return "", fmt.Errorf("找不到要回复的消息（%s）：%s", t, msg)
			}
			n := firstJSONName(out)
			if n == "" {
				names = append(names, "一条消息")
			} else {
				names = append(names, "回复 "+n+" 的消息")
			}
		}
	case "dws_dry_run":
		names = jsonNamesAll(dryOut)
		if len(names) == 0 {
			names = targets
		}
	case "wecom_sessions":
		out, msg, ok := lookup("wecom:sessions", []string{"message", "aibot", "sessions", "list"})
		if !ok {
			return "", fmt.Errorf("查不到企业微信机器人最近的会话：%s", msg)
		}
		m := wecomSessionNames(out)
		for _, t := range targets {
			n, ok := m[t]
			if !ok {
				return "", fmt.Errorf("会话 %s 不在企业微信机器人最近的会话里（企业微信只能发给授权人或最近和机器人有消息往来的人和群）：先用 connector_run 执行 message aibot sessions list 找到会话，再提交", t)
			}
			names = append(names, n)
		}
	default:
		names = targets
	}
	return strings.Join(names, "、"), nil
}

// workspaceReader 按命令里的路径读员工工作区里的文件（相对路径按 bash 当前目录，即本对话草稿区）。
func (g *connectorGate) workspaceReader(ctx context.Context, task *Task) func(string) (string, error) {
	return func(p string) (string, error) {
		ws, ok, err := g.s.assistantWorkspaceFor(ctx, task.UserID, false)
		if err != nil || !ok {
			return "", fmt.Errorf("读不到文件 %s：工作区不可用", p)
		}
		sp := strings.TrimSpace(p)
		if !strings.HasPrefix(sp, "/") {
			sp = path.Join(agentDisplayPath(agentScratchRel(agentScratchKey(task))), sp)
		}
		rel, err := agentWorkspaceRel(sp)
		if err != nil || rel == "." {
			return "", fmt.Errorf("文件 %s 不在工作区里：附件、正文文件要放在工作区（%s）内", p, agentSandboxWorkspace)
		}
		root, err := openWorkspaceRoot(ws)
		if err != nil {
			return "", fmt.Errorf("读不到文件 %s", p)
		}
		defer root.Close()
		f, err := root.Open(rel)
		if err != nil {
			return "", fmt.Errorf("找不到文件 %s", p)
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, connectorSendMaxFile+1))
		if err != nil {
			return "", fmt.Errorf("读不到文件 %s", p)
		}
		if len(b) > connectorSendMaxFile {
			return "", fmt.Errorf("文件 %s 太大（超过 32 MB）", p)
		}
		return string(b), nil
	}
}

// ExecuteBatchItem 按冻结的 argv 执行一项（员工已确认，或命中会话内免确认）。返回的错误消息即该项失败原因（员工可见）。
func (g *connectorGate) ExecuteBatchItem(ctx context.Context, run BatchRun, item BatchItem) error {
	s := g.s
	var p connectorSendPayload
	if err := json.Unmarshal(item.Payload, &p); err != nil || p.Connector == "" || len(p.Argv) == 0 {
		return errors.New("执行参数缺失，没有执行")
	}
	task, err := s.GetTask(ctx, run.TaskID)
	if err != nil || task == nil {
		return errors.New("找不到发起这项操作的对话，没有执行")
	}
	exec, err := s.ConnectorExec(ctx, run.UserID, task.ConversationID, p.Connector)
	if err != nil {
		if ce := contract.AsError(err); ce != nil && ce.Message != "" {
			return errors.New(ce.Message)
		}
		return errors.New("暂时用不了这个连接器")
	}
	title := exec.Manifest.Title
	v := ClassifyConnectorCommand(exec.Commands, p.Argv)
	if v.Kind == ConnectorKindBlocked {
		return errors.New(v.Reason)
	}
	// 逐项复核：从冻结的 argv 重新取出的内容（含正文文件与附件）必须与确认卡上的一致
	body, err := connectorSendContent(connectorSendSpecOf(v.Rule), p.Argv, g.workspaceReader(ctx, task))
	if err != nil || body.Text != item.Content || !maps.Equal(body.Files, p.Files) {
		return errors.New("内容与确认时不一致，没有执行")
	}
	argv := slices.Clone(p.Argv)
	if p.ConfirmFlag != "" && !connectorHasFlag(argv, p.ConfirmFlag) {
		argv = append(argv, p.ConfirmFlag) // 厂商工具自己的确认由平台在员工确认后追加（第 23.5.3 节）
	}
	res, err := s.execConnectorCommand(ctx, task, exec, argv)
	if err != nil {
		s.recordConnectorSend(ctx, task, p.Connector, title, v, item.Target, false)
		if ce := contract.AsError(err); ce != nil && ce.Message != "" {
			return errors.New(ce.Message)
		}
		return errors.New("暂时没能执行，请稍后重试")
	}
	verdict := classifyConnectorResult(s.connectorDriver(p.Connector), exec.Mode, res)
	ok := verdict.Status == ConnectorRunOK
	s.recordConnectorSend(ctx, task, p.Connector, title, v, item.Target, ok)
	s.advanceConnectorAccount(ctx, run.UserID, p.Connector, exec, verdict)
	switch verdict.Status {
	case ConnectorRunOK:
		return nil
	case ConnectorRunExpired:
		return errors.New(title + "的授权已过期，请到「连接器」重新授权后点「重试失败的」")
	case ConnectorRunUnreachable:
		return errors.New(orDefault(verdict.Message, "暂时连不上"+title) + "，可以稍后点「重试失败的」")
	}
	return errors.New(orDefault(verdict.Message, connectorOutputHint(res)))
}

// recordConnectorSend 记一条使用记录（"通过飞书发消息给张三"），连接器目录的对外发送次数据此统计。
func (s *Service) recordConnectorSend(ctx context.Context, task *Task, name, title string, v ConnectorVerdict, target string, ok bool) {
	action := orDefault(v.Title, "对外操作")
	tid := task.ID
	sum := "通过" + title + action + "：" + target
	if err := s.RecordConnectorCall(ctx, ConnectorCall{UserID: task.UserID, Connector: name, Kind: ConnectorKindOutbound, Summary: sum, OK: ok, TaskID: &tid}); err != nil && s.d.Logger != nil {
		s.d.Logger.WarnContext(ctx, "写连接器使用记录失败", "task", task.ID, "connector", name, "err", err)
	}
}
