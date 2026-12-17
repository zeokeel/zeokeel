package platform

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// 三个命令行连接器的驱动（第 23.5.2 节，ADR-402）：凭据注入、平台内授权、执行结果判定。
// 由 cmd/zeokeel 按连接器名登记（RegisterConnectorDriver）。厂商输出格式以调研与源码为准，标"未核实"的在真实联调时确认。

// ConnectorAuthOrgDisabled：组织没有开通（钉钉「CLI 访问管理」）；员工自己不能完成，需要找管理员。
const ConnectorAuthOrgDisabled = "org_disabled"

// ConnectorReasonOrgDisabled 是开始授权时就发现组织未开通的错误原因（contract.Error.details.reason）。
const ConnectorReasonOrgDisabled = "connector_org_disabled"

func connectorOrgDisabledError(title, msg string) *contract.Error {
	e := contract.Errorf(contract.CodeForbidden, "%s", msg)
	e.Details = map[string]any{"reason": ConnectorReasonOrgDisabled, "connector": title}
	return e
}

// connectorWorkspaceMarker 是"凭据由命令行工具保存在员工工作区专用目录"时写进 connector_account 的标记（不是令牌）。
const connectorWorkspaceMarker = `{"store":"workspace"}`

var connectorURLRe = regexp.MustCompile(`https?://[^\s"'<>]+`)

// ---------------- 飞书 lark-cli ----------------

// LarkConnectorDriver：企业凭据（bot）或员工个人授权（user，设备码）。
// 个人授权的登录状态与刷新令牌由 lark-cli 保存在 HOME（指向员工工作区的专用目录），由它自己续期（ADR-402）。
type LarkConnectorDriver struct{ s *Service }

// NewLarkConnectorDriver 创建飞书驱动。
func NewLarkConnectorDriver(s *Service) *LarkConnectorDriver { return &LarkConnectorDriver{s: s} }

var _ ConnectorAuthDriver = (*LarkConnectorDriver)(nil)
var _ ConnectorResultClassifier = (*LarkConnectorDriver)(nil)

func larkAppEnv(app *EnterpriseAppSecret) []string {
	if app == nil || app.AppID == "" {
		return nil
	}
	env := []string{"LARKSUITE_CLI_APP_ID=" + app.AppID, "LARKSUITE_CLI_APP_SECRET=" + app.Secret}
	if app.Domain == "lark" {
		env = append(env, "LARKSUITE_CLI_BRAND=lark")
	}
	return env
}

// Env 实现 ConnectorDriver。
func (d *LarkConnectorDriver) Env(_ context.Context, in ConnectorEnvInput) ([]string, error) {
	env := larkAppEnv(in.App)
	if in.Mode == ConnectorModePersonal {
		env = append(env, "LARKSUITE_CLI_DEFAULT_AS=user")
	} else {
		env = append(env, "LARKSUITE_CLI_DEFAULT_AS=bot")
	}
	if in.StateDir != "" {
		env = append(env, "HOME="+in.StateDir)
	}
	return env, nil
}

func (d *LarkConnectorDriver) authEnv(ctx context.Context, in ConnectorAuthInput) []string {
	env := append(larkAppEnv(in.App), "LARKSUITE_CLI_DEFAULT_AS=user")
	if dir := d.s.connectorStateDir(ctx, in.UserID, in.Manifest.Name); dir != "" {
		env = append(env, "HOME="+dir)
	}
	return env
}

// StartAuth：`auth login --no-wait --json --recommend` 取得链接与 device_code，再在后台 `auth login --device-code` 等员工授权。
func (d *LarkConnectorDriver) StartAuth(ctx context.Context, in ConnectorAuthInput) (*ConnectorAuthPrompt, error) {
	env := d.authEnv(ctx, in)
	res, err := d.s.runConnectorAuthSync(ctx, in, []string{"auth", "login", "--no-wait", "--json", "--recommend"}, env, 30*time.Second)
	if err != nil {
		return nil, err
	}
	var out struct {
		URL        string `json:"verification_url"`
		DeviceCode string `json:"device_code"`
		ExpiresIn  int    `json:"expires_in"`
		UserCode   string `json:"user_code"`
	}
	if res.ExitCode != 0 || json.Unmarshal([]byte(firstJSONObject(res.Stdout)), &out) != nil || out.URL == "" || out.DeviceCode == "" {
		return nil, larkLoginStartError(in.Manifest.Title, res)
	}
	ttl := time.Duration(out.ExpiresIn) * time.Second
	if ttl <= 0 || ttl > 15*time.Minute {
		ttl = 10 * time.Minute
	}
	job, err := d.s.startConnectorLogin(ctx, in, []string{"auth", "login", "--device-code", out.DeviceCode, "--json"}, env, ttl)
	if err != nil {
		return nil, err
	}
	return &ConnectorAuthPrompt{State: job.State, Kind: "device", URL: out.URL, UserCode: out.UserCode, ExpiresAt: job.Expires}, nil
}

func larkLoginStartError(title string, res *AgentShellResult) error {
	all := res.Stdout + "\n" + res.Stderr
	if containsAny(all, "app_id", "app secret", "invalid app", "应用") && res.ExitCode == 3 {
		return contract.Errorf(contract.CodeUnavailable, "公司%s应用的配置不完整，暂时不能用个人账号授权，请联系管理员", title)
	}
	if res.ExitCode == 4 || containsAny(all, "network", "dial tcp", "timeout") {
		return connectorError(ConnectorReasonUnreachable, title)
	}
	return contract.Errorf(contract.CodeUnavailable, "暂时没能拿到%s的授权链接，请稍后重试", title)
}

// PollAuth：后台登录命令结束即有结果（成功 0；拒绝 / 过期为退出码 3，以输出区分）。
func (d *LarkConnectorDriver) PollAuth(ctx context.Context, in ConnectorAuthInput, state string) (*ConnectorAuthOutcome, error) {
	return pollConnectorLogin(d.s, in, state, func(exit int, out string) *ConnectorAuthOutcome {
		switch {
		case exit == 0:
			return &ConnectorAuthOutcome{Status: ConnectorAuthDone, Token: connectorWorkspaceMarker}
		case containsAny(out, "access_denied", "denied", "拒绝"):
			return &ConnectorAuthOutcome{Status: ConnectorAuthDenied, Message: "你在飞书里拒绝了授权"}
		case containsAny(out, "expired_token", "expired", "timed out", "过期", "超时"):
			return &ConnectorAuthOutcome{Status: ConnectorAuthExpired}
		}
		return &ConnectorAuthOutcome{Status: ConnectorAuthFailed, Message: "授权没有成功，请重试"}
	})
}

// CancelAuth 结束后台登录。
func (d *LarkConnectorDriver) CancelAuth(_ context.Context, in ConnectorAuthInput, state string) error {
	d.s.conn.logins.drop(in.UserID, in.Manifest.Name, state)
	return nil
}

// ClassifyResult：飞书退出码 0 成功、3 授权、4 网络、10 需要确认；错误信封在 stderr（`{"ok":false,"error":{…}}`）。
func (d *LarkConnectorDriver) ClassifyResult(mode string, exit int, stdout, stderr string) ConnectorRunVerdict {
	msg := larkErrorMessage(stderr)
	switch exit {
	case 0:
		return ConnectorRunVerdict{Status: ConnectorRunOK}
	case 3:
		if mode == ConnectorModePersonal {
			return ConnectorRunVerdict{Status: ConnectorRunExpired, Message: "飞书授权已过期"}
		}
		return ConnectorRunVerdict{Status: ConnectorRunFailed, Message: "公司飞书应用没有这项权限或凭据已失效，请告诉员工联系管理员：" + msg}
	case 4:
		return ConnectorRunVerdict{Status: ConnectorRunUnreachable, Message: "暂时连不上飞书"}
	case 10:
		return ConnectorRunVerdict{Status: ConnectorRunFailed, Message: "飞书把这条命令标为高风险，需要员工确认；请改用 connector_send 提交"}
	}
	return ConnectorRunVerdict{Status: ConnectorRunFailed, Message: msg}
}

func larkErrorMessage(stderr string) string {
	var env struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
			Hint    string `json:"hint"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(firstJSONObject(stderr)), &env) == nil && env.Error.Message != "" {
		m := env.Error.Message
		if env.Error.Hint != "" {
			m += "（" + env.Error.Hint + "）"
		}
		return m
	}
	return truncateAgentRunes(strings.TrimSpace(stderr), 300)
}

// ---------------- 钉钉 dws ----------------

// DingTalkConnectorDriver：只有员工个人授权（设备码）。DWS_CONFIG_DIR 与 DWS_KEYCHAIN_DIR 同设在员工工作区专用目录才隔离。
type DingTalkConnectorDriver struct{ s *Service }

// NewDingTalkConnectorDriver 创建钉钉驱动。
func NewDingTalkConnectorDriver(s *Service) *DingTalkConnectorDriver {
	return &DingTalkConnectorDriver{s: s}
}

var _ ConnectorAuthDriver = (*DingTalkConnectorDriver)(nil)
var _ ConnectorResultClassifier = (*DingTalkConnectorDriver)(nil)

func dwsEnv(stateDir string) []string {
	if stateDir == "" {
		return nil
	}
	return []string{"DWS_CONFIG_DIR=" + stateDir + "/config", "DWS_KEYCHAIN_DIR=" + stateDir + "/keychain", "DWS_AGENT_PRODUCT=" + brand.DWSAgentProduct}
}

// Env 实现 ConnectorDriver。
func (d *DingTalkConnectorDriver) Env(_ context.Context, in ConnectorEnvInput) ([]string, error) {
	return dwsEnv(in.StateDir), nil
}

// dws 设备码登录的输出字段未核实（R3）：从输出里找第一个链接与可能的用户码；组织未开通、拒绝、过期按关键词识别。
var dwsUserCodeRe = regexp.MustCompile(`(?i)(?:user[_ ]?code|验证码|授权码)["'\s:：=]+([A-Z0-9][A-Z0-9-]{3,15})`)

func dwsOrgDisabled(out string) bool {
	return containsAny(out, "CLI 访问", "cli access", "未开通", "未开启", "not enabled", "not been enabled", "apply to your admin", "申请开通")
}

// dwsOrgDisabledMsg 给员工看（不出现技术词）；管理员通知里再给出具体开关位置（connector_notify.go）。
const dwsOrgDisabledMsg = "公司钉钉还没有开通助理访问，需要钉钉管理员开通"

// StartAuth：后台执行 `auth login --device`，从输出中取授权链接。
func (d *DingTalkConnectorDriver) StartAuth(ctx context.Context, in ConnectorAuthInput) (*ConnectorAuthPrompt, error) {
	stateDir := d.s.connectorStateDir(ctx, in.UserID, in.Manifest.Name)
	job, err := d.s.startConnectorLogin(ctx, in, []string{"auth", "login", "--device"}, dwsEnv(stateDir), 10*time.Minute)
	if err != nil {
		return nil, err
	}
	out, ok := waitConnectorLoginPrompt(ctx, job, func(out string) bool { return connectorURLRe.MatchString(out) })
	if !ok {
		d.s.conn.logins.drop(in.UserID, in.Manifest.Name, job.State)
		if dwsOrgDisabled(out) {
			return nil, connectorOrgDisabledError(in.Manifest.Title, dwsOrgDisabledMsg)
		}
		if containsAny(out, "network", "dial tcp", "timeout", "connection refused") {
			return nil, connectorError(ConnectorReasonUnreachable, in.Manifest.Title)
		}
		return nil, contract.Errorf(contract.CodeUnavailable, "暂时没能拿到%s的授权链接，请稍后重试", in.Manifest.Title)
	}
	p := &ConnectorAuthPrompt{State: job.State, Kind: "device", URL: strings.TrimRight(connectorURLRe.FindString(out), ".,;)）。"), ExpiresAt: job.Expires}
	if m := dwsUserCodeRe.FindStringSubmatch(out); m != nil {
		p.UserCode = m[1]
	}
	return p, nil
}

// PollAuth：登录命令结束即有结果；组织未开通单独返回 org_disabled（弹窗给出"通知管理员"）。
func (d *DingTalkConnectorDriver) PollAuth(ctx context.Context, in ConnectorAuthInput, state string) (*ConnectorAuthOutcome, error) {
	return pollConnectorLogin(d.s, in, state, func(exit int, out string) *ConnectorAuthOutcome {
		switch {
		case exit == 0 && !dwsOrgDisabled(out):
			return &ConnectorAuthOutcome{Status: ConnectorAuthDone, Token: connectorWorkspaceMarker}
		case dwsOrgDisabled(out):
			return &ConnectorAuthOutcome{Status: ConnectorAuthOrgDisabled, Message: dwsOrgDisabledMsg}
		case containsAny(out, "access_denied", "denied", "拒绝", "rejected"):
			return &ConnectorAuthOutcome{Status: ConnectorAuthDenied, Message: "你在钉钉里拒绝了授权"}
		case containsAny(out, "expired", "timed out", "过期", "超时"):
			return &ConnectorAuthOutcome{Status: ConnectorAuthExpired}
		}
		return &ConnectorAuthOutcome{Status: ConnectorAuthFailed, Message: "授权没有成功，请重试"}
	})
}

// CancelAuth 结束后台登录。
func (d *DingTalkConnectorDriver) CancelAuth(_ context.Context, in ConnectorAuthInput, state string) error {
	d.s.conn.logins.drop(in.UserID, in.Manifest.Name, state)
	return nil
}

// ClassifyResult：dws 退出码 0 成功、1 接口失败、2 授权、3 参数、4 PAT 拦截、5 内部、6 端点解析；错误 JSON 带 reason / hint。
func (d *DingTalkConnectorDriver) ClassifyResult(_ string, exit int, stdout, stderr string) ConnectorRunVerdict {
	var env struct {
		Error *struct {
			Reason  string `json:"reason"`
			Message string `json:"message"`
			Hint    string `json:"hint"`
		} `json:"error"`
		Reason  string `json:"reason"`
		Message string `json:"message"`
		Hint    string `json:"hint"`
	}
	raw := firstJSONObject(stdout)
	if raw == "" {
		raw = firstJSONObject(stderr)
	}
	_ = json.Unmarshal([]byte(raw), &env)
	reason, msg := env.Reason, env.Message
	if env.Error != nil {
		reason, msg = orDefault(env.Error.Reason, reason), orDefault(env.Error.Message, msg)
		if env.Error.Hint != "" {
			msg += "（" + env.Error.Hint + "）"
		}
	} else if env.Hint != "" {
		msg += "（" + env.Hint + "）"
	}
	if msg == "" {
		msg = truncateAgentRunes(strings.TrimSpace(stderr), 300)
	}
	switch {
	case exit == 0:
		return ConnectorRunVerdict{Status: ConnectorRunOK}
	case exit == 2:
		return ConnectorRunVerdict{Status: ConnectorRunExpired, Message: "钉钉授权已过期"}
	case exit == 6:
		return ConnectorRunVerdict{Status: ConnectorRunUnreachable, Message: "暂时连不上钉钉"}
	case reason == "confirmation_required":
		return ConnectorRunVerdict{Status: ConnectorRunFailed, Message: "钉钉要求这条命令先经员工确认；请改用 connector_send 提交"}
	}
	return ConnectorRunVerdict{Status: ConnectorRunFailed, Message: msg}
}

// ---------------- 企业微信 wecom-cli ----------------

// WeComBotTokenSource 用企业微信智能机器人的 BotID / Secret 换取命令行访问令牌（cmd/zeokeel 用 imapi 实现）。
type WeComBotTokenSource interface {
	BotCLIToken(ctx context.Context, botID, secret string) (string, error)
}

// WeComConnectorDriver：只有企业凭据（智能机器人）。平台换取令牌后以 WECOM_CLI_ACCESS_TOKEN 注入，Secret 不进沙箱（ADR-402）；
// 注入的令牌不会被命令行自动刷新：平台缓存令牌，判定为凭据失效（853004）时丢弃缓存，下次重新换取。
type WeComConnectorDriver struct {
	tokens WeComBotTokenSource
	ttl    time.Duration
	now    func() time.Time

	mu    sync.Mutex
	cache map[string]wecomToken
}

type wecomToken struct {
	token string
	at    time.Time
}

// NewWeComConnectorDriver 创建企业微信驱动；令牌在平台缓存 ttl（≤0 取 1 小时）。
func NewWeComConnectorDriver(tokens WeComBotTokenSource, ttl time.Duration) *WeComConnectorDriver {
	if ttl <= 0 {
		ttl = time.Hour
	}
	return &WeComConnectorDriver{tokens: tokens, ttl: ttl, now: time.Now, cache: map[string]wecomToken{}}
}

var _ ConnectorResultClassifier = (*WeComConnectorDriver)(nil)

// Env 实现 ConnectorDriver。
func (d *WeComConnectorDriver) Env(ctx context.Context, in ConnectorEnvInput) ([]string, error) {
	if in.App == nil || in.App.BotID == "" || in.App.BotSecret == "" {
		return nil, connectorError(ConnectorReasonNotEnabled, in.Manifest.Title)
	}
	if d.tokens == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "企业微信连接器暂不可用（平台没有配置令牌服务）")
	}
	tok, err := d.token(ctx, in.App.BotID, in.App.BotSecret)
	if err != nil {
		return nil, connectorError(ConnectorReasonUnreachable, in.Manifest.Title)
	}
	env := []string{"WECOM_CLI_ACCESS_TOKEN=" + tok}
	if in.StateDir != "" {
		env = append(env, "WECOM_CLI_CONFIG_DIR="+in.StateDir)
	}
	return env, nil
}

func (d *WeComConnectorDriver) token(ctx context.Context, botID, secret string) (string, error) {
	d.mu.Lock()
	if t, ok := d.cache[botID]; ok && d.now().Sub(t.at) < d.ttl {
		d.mu.Unlock()
		return t.token, nil
	}
	d.mu.Unlock()
	tok, err := d.tokens.BotCLIToken(ctx, botID, secret)
	if err != nil {
		return "", err
	}
	d.mu.Lock()
	d.cache[botID] = wecomToken{token: tok, at: d.now()}
	d.mu.Unlock()
	return tok, nil
}

func (d *WeComConnectorDriver) dropTokens() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cache = map[string]wecomToken{}
}

// ClassifyResult：企业微信错误也写在 stdout（`{"error":{"type","code","message"}}`），退出码 0 / 1 / 2；
// 853004 是令牌过期；8931xx 是传输错误（连不上）。
func (d *WeComConnectorDriver) ClassifyResult(_ string, exit int, stdout, stderr string) ConnectorRunVerdict {
	var env struct {
		Error *struct {
			Type    string          `json:"type"`
			Code    json.RawMessage `json:"code"`
			Message string          `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal([]byte(firstJSONObject(stdout)), &env)
	if env.Error == nil {
		if exit == 0 {
			return ConnectorRunVerdict{Status: ConnectorRunOK}
		}
		return ConnectorRunVerdict{Status: ConnectorRunFailed, Message: truncateAgentRunes(strings.TrimSpace(stdout+"\n"+stderr), 300)}
	}
	code, _ := strconv.Atoi(strings.Trim(string(env.Error.Code), `"`))
	switch {
	case code == 853004 || env.Error.Type == "AuthError":
		d.dropTokens()
		return ConnectorRunVerdict{Status: ConnectorRunFailed, Message: "企业微信机器人的凭据已失效，平台已重新获取，请再试一次；仍然失败时请员工联系管理员检查企业微信智能机器人的配置"}
	case code >= 893100 && code <= 893199:
		return ConnectorRunVerdict{Status: ConnectorRunUnreachable, Message: "暂时连不上企业微信"}
	}
	return ConnectorRunVerdict{Status: ConnectorRunFailed, Message: env.Error.Message}
}

// ---------------- 公共 ----------------

// pollConnectorLogin：登录还在进行 → pending（过了有效期 → expired）；已结束 → 由 judge 按退出码与输出判定。
func pollConnectorLogin(s *Service, in ConnectorAuthInput, state string, judge func(exit int, out string) *ConnectorAuthOutcome) (*ConnectorAuthOutcome, error) {
	job := s.conn.logins.get(in.UserID, in.Manifest.Name, state)
	if job == nil {
		return &ConnectorAuthOutcome{Status: ConnectorAuthExpired, Message: "这次授权已结束，请重新获取"}, nil
	}
	done, exit, execErr := job.Finished()
	if !done {
		if s.d.Now().After(job.Expires.Add(30 * time.Second)) {
			s.conn.logins.drop(in.UserID, in.Manifest.Name, state)
			return &ConnectorAuthOutcome{Status: ConnectorAuthExpired}, nil
		}
		return &ConnectorAuthOutcome{Status: ConnectorAuthPending}, nil
	}
	out := job.Output()
	s.conn.logins.drop(in.UserID, in.Manifest.Name, state)
	if execErr != nil && exit < 0 {
		return &ConnectorAuthOutcome{Status: ConnectorAuthFailed, Message: "授权没有成功，请重试"}, nil
	}
	return judge(exit, out), nil
}

// firstJSONObject 取文本里第一个完整的 JSON 对象（厂商工具可能在 JSON 前后输出提示行）。
func firstJSONObject(s string) string {
	s = strings.TrimSpace(s)
	if json.Valid([]byte(s)) {
		return s
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '{' {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(s[i:]))
		var raw json.RawMessage
		if dec.Decode(&raw) == nil {
			return string(raw)
		}
	}
	return ""
}
