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
type LarkConnectorDriver struct {
	s       *Service
	mu      sync.Mutex
	linking map[string]bool // 处于第一步（关联应用）的授权 state
}

// NewLarkConnectorDriver 创建飞书驱动。
func NewLarkConnectorDriver(s *Service) *LarkConnectorDriver {
	return &LarkConnectorDriver{s: s, linking: map[string]bool{}}
}

var _ ConnectorAuthDriver = (*LarkConnectorDriver)(nil)
var _ ConnectorResultClassifier = (*LarkConnectorDriver)(nil)

// Env 实现 ConnectorDriver：员工用自己关联的飞书应用与账号（ADR-493），不注入任何公司凭据；
// lark-cli 的配置与登录状态都在 HOME（员工工作区的专用目录）。
func (d *LarkConnectorDriver) Env(_ context.Context, in ConnectorEnvInput) ([]string, error) {
	return larkEnv(in.StateDir), nil
}

func larkEnv(stateDir string) []string {
	env := []string{"LARKSUITE_CLI_DEFAULT_AS=user"}
	if stateDir != "" {
		env = append(env, "HOME="+stateDir)
	}
	return env
}

func (d *LarkConnectorDriver) authEnv(ctx context.Context, in ConnectorAuthInput) []string {
	return larkEnv(d.s.connectorStateDir(ctx, in.UserID, in.Manifest.Name))
}

// larkConfigLinkRe 匹配 `config init --new` 单独一行打印的应用配置页面（飞书 / Lark 开放平台）。
var larkConfigLinkRe = regexp.MustCompile(`(?m)^\s*(https://[^\s"'<>]*(?:feishu\.cn|larksuite\.com)[^\s"'<>]*)\s*$`)

// StartAuth：先看 lark-cli 是否已关联应用（`auth status --json`）。没有时第一步 `config init --new`：
// 员工在飞书页面新建或选择自己的应用；完成后 PollAuth 自动进入第二步登录（ADR-493，参照官方 CLI 的流程）。
// 已关联时直接登录：`auth login --no-wait --json --recommend` 取得链接与 device_code，再在后台 `auth login --device-code` 等员工授权。
func (d *LarkConnectorDriver) StartAuth(ctx context.Context, in ConnectorAuthInput) (*ConnectorAuthPrompt, error) {
	env := d.authEnv(ctx, in)
	st, err := d.s.runConnectorAuthSync(ctx, in, []string{"auth", "status", "--json"}, env, 30*time.Second)
	if err != nil {
		return nil, err
	}
	if st.ExitCode != 0 && containsAny(st.Stdout+"\n"+st.Stderr, "not_configured") {
		return d.startLinkApp(ctx, in, env)
	}
	return d.startSignIn(ctx, in, env)
}

func (d *LarkConnectorDriver) startLinkApp(ctx context.Context, in ConnectorAuthInput, env []string) (*ConnectorAuthPrompt, error) {
	job, err := d.s.startConnectorLogin(ctx, in, []string{"config", "init", "--new"}, env, 10*time.Minute)
	if err != nil {
		return nil, err
	}
	out, ok := waitConnectorLoginPrompt(ctx, job, larkConfigLinkRe.MatchString)
	if !ok {
		d.s.conn.logins.drop(in.UserID, in.Manifest.Name, job.State)
		if containsAny(out, "network", "dial tcp", "timeout") {
			return nil, connectorError(ConnectorReasonUnreachable, in.Manifest.Title)
		}
		return nil, contract.Errorf(contract.CodeUnavailable, "暂时没能打开%s的应用设置页面，请稍后重试", in.Manifest.Title)
	}
	d.mu.Lock()
	if d.linking == nil {
		d.linking = map[string]bool{}
	}
	d.linking[job.State] = true
	d.mu.Unlock()
	return &ConnectorAuthPrompt{State: job.State, Kind: "link", Step: "link_app", URL: larkConfigLinkRe.FindStringSubmatch(out)[1], ExpiresAt: job.Expires}, nil
}

func (d *LarkConnectorDriver) startSignIn(ctx context.Context, in ConnectorAuthInput, env []string) (*ConnectorAuthPrompt, error) {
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
	return &ConnectorAuthPrompt{State: job.State, Kind: "device", Step: "sign_in", URL: out.URL, UserCode: out.UserCode, ExpiresAt: job.Expires}, nil
}

func larkLoginStartError(title string, res *AgentShellResult) error {
	all := res.Stdout + "\n" + res.Stderr
	if containsAny(all, "app_id", "app secret", "invalid app", "应用") && res.ExitCode == 3 {
		return contract.Errorf(contract.CodeUnavailable, "你关联的%s应用配置不完整，请在%s开放平台检查应用后重试", title, title)
	}
	if res.ExitCode == 4 || containsAny(all, "network", "dial tcp", "timeout") {
		return connectorError(ConnectorReasonUnreachable, title)
	}
	return contract.Errorf(contract.CodeUnavailable, "暂时没能拿到%s的授权链接，请稍后重试", title)
}

// PollAuth：后台命令结束即有结果。第一步（关联应用）成功后立即开始第二步登录，返回 pending 与新的提示；
// 登录成功 0；拒绝 / 过期为退出码 3，以输出区分。
func (d *LarkConnectorDriver) PollAuth(ctx context.Context, in ConnectorAuthInput, state string) (*ConnectorAuthOutcome, error) {
	d.mu.Lock()
	linking := d.linking[state]
	d.mu.Unlock()
	if linking {
		o, err := pollConnectorLogin(d.s, in, state, func(exit int, out string) *ConnectorAuthOutcome {
			if exit == 0 {
				return &ConnectorAuthOutcome{Status: ConnectorAuthDone}
			}
			return &ConnectorAuthOutcome{Status: ConnectorAuthFailed, Message: "没有完成" + in.Manifest.Title + "应用的关联，请重试"}
		})
		if err != nil || o.Status == ConnectorAuthPending {
			return o, err
		}
		d.mu.Lock()
		delete(d.linking, state)
		d.mu.Unlock()
		if o.Status != ConnectorAuthDone {
			return o, nil
		}
		p, err := d.startSignIn(ctx, in, d.authEnv(ctx, in))
		if err != nil {
			msg := "应用已关联，但暂时没能开始登录，请重新授权"
			if ce := contract.AsError(err); ce != nil {
				msg = ce.Message
			}
			return &ConnectorAuthOutcome{Status: ConnectorAuthFailed, Message: msg}, nil
		}
		return &ConnectorAuthOutcome{Status: ConnectorAuthPending, Next: p}, nil
	}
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
	d.mu.Lock()
	delete(d.linking, state)
	d.mu.Unlock()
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
		return ConnectorRunVerdict{Status: ConnectorRunFailed, Message: "你关联的飞书应用没有这项权限，请员工在飞书开放平台为应用开通权限后重试：" + msg}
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

// WeComConnectorDriver：员工自己扫码授权（`auth init --noninteractive --no-browser`，ADR-493），
// wecom-cli 把授权保存在 WECOM_CLI_CONFIG_DIR（员工工作区的专用目录），平台不注入任何公司凭据。
type WeComConnectorDriver struct{ s *Service }

// NewWeComConnectorDriver 创建企业微信驱动。
func NewWeComConnectorDriver(s *Service) *WeComConnectorDriver { return &WeComConnectorDriver{s: s} }

var _ ConnectorAuthDriver = (*WeComConnectorDriver)(nil)
var _ ConnectorResultClassifier = (*WeComConnectorDriver)(nil)

func wecomEnv(stateDir string) []string {
	if stateDir == "" {
		return nil
	}
	return []string{"WECOM_CLI_CONFIG_DIR=" + stateDir, "HOME=" + stateDir}
}

// Env 实现 ConnectorDriver。
func (d *WeComConnectorDriver) Env(_ context.Context, in ConnectorEnvInput) ([]string, error) {
	return wecomEnv(in.StateDir), nil
}

// wecomAuthLinkRe 匹配 `auth init` 单独一行打印的扫码链接（只接受 work.weixin.qq.com 上的 HTTPS 地址）。
var wecomAuthLinkRe = regexp.MustCompile(`(?m)^\s*(https://work\.weixin\.qq\.com/[^\s"'<>]*)\s*$`)

// StartAuth：后台执行 `auth init --noninteractive --no-browser`，取得扫码链接；员工用企业微信扫码确认后命令结束。
func (d *WeComConnectorDriver) StartAuth(ctx context.Context, in ConnectorAuthInput) (*ConnectorAuthPrompt, error) {
	env := wecomEnv(d.s.connectorStateDir(ctx, in.UserID, in.Manifest.Name))
	job, err := d.s.startConnectorLogin(ctx, in, []string{"auth", "init", "--noninteractive", "--no-browser"}, env, 10*time.Minute)
	if err != nil {
		return nil, err
	}
	out, ok := waitConnectorLoginPrompt(ctx, job, wecomAuthLinkRe.MatchString)
	if !ok {
		d.s.conn.logins.drop(in.UserID, in.Manifest.Name, job.State)
		if containsAny(out, "network", "dial tcp", "timeout", "unreachable") {
			return nil, connectorError(ConnectorReasonUnreachable, in.Manifest.Title)
		}
		return nil, contract.Errorf(contract.CodeUnavailable, "暂时没能拿到%s的扫码链接，请稍后重试", in.Manifest.Title)
	}
	return &ConnectorAuthPrompt{State: job.State, Kind: "qrcode", URL: wecomAuthLinkRe.FindStringSubmatch(out)[1], ExpiresAt: job.Expires}, nil
}

// PollAuth：扫码命令结束即有结果。
func (d *WeComConnectorDriver) PollAuth(_ context.Context, in ConnectorAuthInput, state string) (*ConnectorAuthOutcome, error) {
	return pollConnectorLogin(d.s, in, state, func(exit int, out string) *ConnectorAuthOutcome {
		switch {
		case exit == 0:
			return &ConnectorAuthOutcome{Status: ConnectorAuthDone, Token: connectorWorkspaceMarker}
		case containsAny(out, "denied", "拒绝", "cancel"):
			return &ConnectorAuthOutcome{Status: ConnectorAuthDenied, Message: "你在企业微信里取消了授权"}
		case containsAny(out, "expired", "timed out", "timeout", "过期", "超时"):
			return &ConnectorAuthOutcome{Status: ConnectorAuthExpired}
		}
		return &ConnectorAuthOutcome{Status: ConnectorAuthFailed, Message: "授权没有成功，请重试"}
	})
}

// CancelAuth 结束后台扫码。
func (d *WeComConnectorDriver) CancelAuth(_ context.Context, in ConnectorAuthInput, state string) error {
	d.s.conn.logins.drop(in.UserID, in.Manifest.Name, state)
	return nil
}

// ClassifyResult：企业微信错误也写在 stdout（`{"error":{"type","code","message"}}`），退出码 0 / 1 / 2；
// 853004 是授权过期（转"需要重新授权"）；8931xx 是传输错误（连不上）。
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
		return ConnectorRunVerdict{Status: ConnectorRunExpired, Message: "企业微信的授权已失效，需要员工重新扫码授权"}
	case code >= 893100 && code <= 893199:
		return ConnectorRunVerdict{Status: ConnectorRunUnreachable, Message: "暂时连不上企业微信"}
	}
	return ConnectorRunVerdict{Status: ConnectorRunFailed, Message: env.Error.Message}
}

// ---------------- 腾讯会议 tmeet ----------------

// TencentMeetingConnectorDriver：员工用自己的腾讯会议账号授权（`auth login --no-browser` 打印授权链接，ADR-498），
// tmeet 把加密后的凭据保存在 TMEET_CLI_CONFIG_DIR / TMEET_CLI_DATA_DIR（员工工作区的专用目录）。
type TencentMeetingConnectorDriver struct{ s *Service }

// NewTencentMeetingConnectorDriver 创建腾讯会议驱动。
func NewTencentMeetingConnectorDriver(s *Service) *TencentMeetingConnectorDriver {
	return &TencentMeetingConnectorDriver{s: s}
}

var _ ConnectorAuthDriver = (*TencentMeetingConnectorDriver)(nil)
var _ ConnectorResultClassifier = (*TencentMeetingConnectorDriver)(nil)
var _ ConnectorWithoutDryRun = (*TencentMeetingConnectorDriver)(nil)

// WithoutDryRun：tmeet 1.1.5 没有 --dry-run 参数，对外命令确认前不预演。
func (d *TencentMeetingConnectorDriver) WithoutDryRun() bool { return true }

func tmeetEnv(stateDir string) []string {
	if stateDir == "" {
		return nil
	}
	return []string{"TMEET_CLI_CONFIG_DIR=" + stateDir, "TMEET_CLI_DATA_DIR=" + stateDir + "/data", "HOME=" + stateDir}
}

// Env 实现 ConnectorDriver。
func (d *TencentMeetingConnectorDriver) Env(_ context.Context, in ConnectorEnvInput) ([]string, error) {
	return tmeetEnv(in.StateDir), nil
}

// tmeetAuthLinkRe 匹配 `auth login` 打印的 "authorize url: <链接>"（只接受腾讯会议域名上的 HTTPS 地址）。
var tmeetAuthLinkRe = regexp.MustCompile(`(?m)^authorize url: (https://(?:[a-z0-9-]+\.)*(?:meeting\.tencent\.com|meeting\.qq\.com)/\S*)\s*$`)

// tmeetAuthExpired 识别授权失效的提示（官方技能 "常见错误" 列出的三种）。
func tmeetAuthExpired(out string) bool {
	return containsAny(out, "user config is empty", "user identity expired", "refresh token failed")
}

// StartAuth：后台执行 `auth login --no-browser`，取得授权链接；员工在授权页登录确认后命令结束（最多等 5 分钟）。
func (d *TencentMeetingConnectorDriver) StartAuth(ctx context.Context, in ConnectorAuthInput) (*ConnectorAuthPrompt, error) {
	env := tmeetEnv(d.s.connectorStateDir(ctx, in.UserID, in.Manifest.Name))
	job, err := d.s.startConnectorLogin(ctx, in, []string{"auth", "login", "--no-browser"}, env, 6*time.Minute)
	if err != nil {
		return nil, err
	}
	out, ok := waitConnectorLoginPrompt(ctx, job, tmeetAuthLinkRe.MatchString)
	if !ok {
		d.s.conn.logins.drop(in.UserID, in.Manifest.Name, job.State)
		if containsAny(out, "network", "dial tcp", "timeout", "unreachable") {
			return nil, connectorError(ConnectorReasonUnreachable, in.Manifest.Title)
		}
		return nil, contract.Errorf(contract.CodeUnavailable, "暂时没能拿到%s的授权链接，请稍后重试", in.Manifest.Title)
	}
	return &ConnectorAuthPrompt{State: job.State, Kind: "device", URL: tmeetAuthLinkRe.FindStringSubmatch(out)[1], ExpiresAt: job.Expires}, nil
}

// PollAuth：登录命令结束即有结果。
func (d *TencentMeetingConnectorDriver) PollAuth(_ context.Context, in ConnectorAuthInput, state string) (*ConnectorAuthOutcome, error) {
	return pollConnectorLogin(d.s, in, state, func(exit int, out string) *ConnectorAuthOutcome {
		switch {
		case exit == 0:
			return &ConnectorAuthOutcome{Status: ConnectorAuthDone, Token: connectorWorkspaceMarker}
		case containsAny(out, "denied", "拒绝", "cancel"):
			return &ConnectorAuthOutcome{Status: ConnectorAuthDenied, Message: "你在腾讯会议里取消了授权"}
		case containsAny(out, "expired", "timeout", "timed out", "过期", "超时"):
			return &ConnectorAuthOutcome{Status: ConnectorAuthExpired}
		}
		return &ConnectorAuthOutcome{Status: ConnectorAuthFailed, Message: "授权没有成功，请重试"}
	})
}

// CancelAuth 结束后台登录。
func (d *TencentMeetingConnectorDriver) CancelAuth(_ context.Context, in ConnectorAuthInput, state string) error {
	d.s.conn.logins.drop(in.UserID, in.Manifest.Name, state)
	return nil
}

// ClassifyResult：tmeet 成功时 stdout 是 JSON、退出码 0；失败时错误写在 stderr（`{"error":{"code","message"}}` 或纯文本）、退出码非零。
func (d *TencentMeetingConnectorDriver) ClassifyResult(_ string, exit int, stdout, stderr string) ConnectorRunVerdict {
	if exit == 0 {
		return ConnectorRunVerdict{Status: ConnectorRunOK}
	}
	out := stdout + "\n" + stderr
	switch {
	case tmeetAuthExpired(out):
		return ConnectorRunVerdict{Status: ConnectorRunExpired, Message: "腾讯会议的授权已失效，需要员工重新授权"}
	case containsAny(out, "network is unreachable", "dial tcp", "connection refused", "i/o timeout", "no such host"):
		return ConnectorRunVerdict{Status: ConnectorRunUnreachable, Message: "暂时连不上腾讯会议"}
	}
	var env struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(firstJSONObject(stderr)), &env) == nil && env.Error != nil && env.Error.Message != "" {
		return ConnectorRunVerdict{Status: ConnectorRunFailed, Message: env.Error.Message}
	}
	return ConnectorRunVerdict{Status: ConnectorRunFailed, Message: truncateAgentRunes(strings.TrimSpace(out), 300)}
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
