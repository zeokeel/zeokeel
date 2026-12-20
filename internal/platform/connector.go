package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/sandbox"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 连接器框架（第 23.5.1.1 节，ADR-382～385）：目录同步、开放范围、员工连接状态、授权扩展点、沙箱挂载与凭据注入。
// 具体连接器（飞书、钉钉、企业微信）与授权实现由 r7cli 经 RegisterConnectorDriver 填入。

//go:embed connector.sql
var connectorSQLText string

var connectorSQL = parseNamedSQL(connectorSQLText)

func connQ(name string) string { return namedQ(connectorSQL, "connector.sql", name) }

// connectorSecretPurpose 是员工个人凭据的加密用途。
const connectorSecretPurpose = "connector"

// SettingPersonalMCPAllowed 是"允许员工添加自定义连接"的设置键（与 federation.SettingPersonalMCP 相同）。
const settingPersonalMCPAllowed = "federation.personal_mcp"

// ---------- 扩展点（r7cli 实现，cmd/zeokeel 注入） ----------

// ConnectorEnvInput 是生成凭据环境变量的输入。
type ConnectorEnvInput struct {
	UserID   uuid.UUID
	Manifest *ConnectorManifest
	Mode     string // org | personal
	Token    string // 员工个人凭据明文（mode = personal 时）
	App      *EnterpriseAppSecret
	// StateDir 是沙箱内本连接器的专用状态目录（员工工作区 .zeokeel/connectors/<名称>，ADR-402）：
	// 命令行工具自己保存的登录状态、刷新令牌与缓存放在这里（钉钉 DWS_CONFIG_DIR / DWS_KEYCHAIN_DIR、飞书个人授权的 HOME）。
	StateDir string
}

// ConnectorDriver 生成执行该连接器命令时注入的环境变量（凭据只在 connector_run 注入，普通 bash 没有）。
type ConnectorDriver interface {
	Env(ctx context.Context, in ConnectorEnvInput) ([]string, error)
}

// ConnectorAuthInput 是一次个人授权的输入。
type ConnectorAuthInput struct {
	UserID   uuid.UUID
	Manifest *ConnectorManifest
	App      *EnterpriseAppSecret
}

// ConnectorAuthPrompt 是授权开始后展示给员工的内容（设备码链接 / 二维码）。
type ConnectorAuthPrompt struct {
	State     string
	Kind      string // device | qrcode | link（打开厂商页面完成设置，如飞书关联应用）
	Step      string // 分步授权时的当前步骤：link_app（关联应用）| sign_in（登录授权）；单步为空
	URL       string
	QRData    string // data:image/png;base64,…（可空）
	UserCode  string
	ExpiresAt time.Time
}

// 授权查询结果。
const (
	ConnectorAuthPending = "pending"
	ConnectorAuthDone    = "done"
	ConnectorAuthExpired = "expired"
	ConnectorAuthDenied  = "denied"
	ConnectorAuthFailed  = "failed"
)

// ConnectorAuthOutcome 是一次查询的结果；Status = done 时 Token / ExpiresAt 为得到的个人凭据。
type ConnectorAuthOutcome struct {
	Status    string
	Message   string
	Next      *ConnectorAuthPrompt // pending 且进入下一步时的新提示（飞书：关联应用完成后登录，ADR-493）
	Token     string
	ExpiresAt *time.Time
}

// ConnectorAuthDriver 是可选的个人授权实现（设备码 / 扫码）。
type ConnectorAuthDriver interface {
	StartAuth(ctx context.Context, in ConnectorAuthInput) (*ConnectorAuthPrompt, error)
	PollAuth(ctx context.Context, in ConnectorAuthInput, state string) (*ConnectorAuthOutcome, error)
	CancelAuth(ctx context.Context, in ConnectorAuthInput, state string) error
}

type connectorRegistry struct {
	mu       sync.RWMutex
	dir      string
	drivers  map[string]ConnectorDriver
	botUsage func(ctx context.Context, tx pgx.Tx) (map[string]int, error)
	prober   EnterpriseAppProber
	probe    connectorProbeFunc
	sender   agentConnectorSender // connector_send（r7gate）
	logins   connectorLogins      // 进行中的命令行登录（connector_login.go）
}

// SetConnectorsDir 设置 connectors.dir（cmd/zeokeel 按配置注入；为空时连接器框架视为没有导入任何连接器）。
func (s *Service) SetConnectorsDir(dir string) {
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()
	s.conn.dir = dir
}

// ConnectorsDir 返回 connectors.dir。
func (s *Service) ConnectorsDir() string {
	s.conn.mu.RLock()
	defer s.conn.mu.RUnlock()
	return s.conn.dir
}

// RegisterConnectorDriver 登记某个连接器的驱动；驱动同时实现 ConnectorAuthDriver 时支持平台内个人授权。
func (s *Service) RegisterConnectorDriver(name string, d ConnectorDriver) {
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()
	if s.conn.drivers == nil {
		s.conn.drivers = map[string]ConnectorDriver{}
	}
	s.conn.drivers[name] = d
}

// HasConnectorDriver 报告某个连接器是否已登记驱动（装配自检用）。
func (s *Service) HasConnectorDriver(name string) bool { return s.connectorDriver(name) != nil }

func (s *Service) connectorDriver(name string) ConnectorDriver {
	s.conn.mu.RLock()
	defer s.conn.mu.RUnlock()
	return s.conn.drivers[name]
}

// SetEnterpriseAppBotUsage 由 r7bot 注入：返回每个企业应用（wecom / dingtalk / feishu / wechat_mp）被多少个机器人渠道使用。
func (s *Service) SetEnterpriseAppBotUsage(fn func(ctx context.Context, tx pgx.Tx) (map[string]int, error)) {
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()
	s.conn.botUsage = fn
}

func (s *Service) currentConnectors() (map[string]ConnectorPackage, error) {
	dir := s.ConnectorsDir()
	if dir == "" {
		return map[string]ConnectorPackage{}, nil
	}
	return CurrentConnectors(dir)
}

// ---------- 读取一个员工的连接器上下文 ----------

type connectorOptions struct {
	Enabled           bool // 管理员没有关闭（默认 true，ADR-493）
	AllowPersonalAuth bool
	AllowSessionRule  bool
}

type connectorUserCtx struct {
	pkgs  map[string]ConnectorPackage
	open  map[string]bool // 开放范围包含本人
	limit map[string]bool // 设置了开放范围（没有 = 全员，ADR-493）
	apps  map[string]bool
	opts  map[string]connectorOptions
	accts map[string]*connectorAccountRow
	off   map[string]bool
	conv  bool
}

func loadConnectorOptions(ctx context.Context, tx pgx.Tx) (map[string]connectorOptions, error) {
	rows, err := tx.Query(ctx, connQ("options_all"))
	if err != nil {
		return nil, fmt.Errorf("读取连接器选项: %w", err)
	}
	defer rows.Close()
	out := map[string]connectorOptions{}
	for rows.Next() {
		var n string
		var o connectorOptions
		if err := rows.Scan(&n, &o.AllowPersonalAuth, &o.AllowSessionRule, &o.Enabled); err != nil {
			return nil, err
		}
		out[n] = o
	}
	return out, rows.Err()
}

func optionsOf(m map[string]connectorOptions, name string) connectorOptions {
	if o, ok := m[name]; ok {
		return o
	}
	return connectorOptions{Enabled: true, AllowPersonalAuth: false, AllowSessionRule: true}
}

func (s *Service) loadConnectorUserCtx(ctx context.Context, tx pgx.Tx, user uuid.UUID, conv *uuid.UUID) (*connectorUserCtx, error) {
	pkgs, err := s.currentConnectors()
	if err != nil {
		return nil, err
	}
	cc := &connectorUserCtx{pkgs: pkgs, open: map[string]bool{}, limit: map[string]bool{}, accts: map[string]*connectorAccountRow{}, off: map[string]bool{}}
	if len(pkgs) == 0 {
		return cc, nil
	}
	rows, err := tx.Query(ctx, connQ("open_for_user"), user)
	if err != nil {
		return nil, fmt.Errorf("读取连接器开放范围: %w", err)
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return nil, err
		}
		cc.open[n] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := scanConnectorNames(ctx, tx, "granted_connectors", cc.limit); err != nil {
		return nil, err
	}
	if cc.apps, err = s.enterpriseAppConfiguredTx(ctx, tx); err != nil {
		return nil, err
	}
	if cc.opts, err = loadConnectorOptions(ctx, tx); err != nil {
		return nil, err
	}
	arows, err := tx.Query(ctx, connQ("accounts_of_user"), user)
	if err != nil {
		return nil, fmt.Errorf("读取连接状态: %w", err)
	}
	for arows.Next() {
		var n string
		a := &connectorAccountRow{}
		if err := arows.Scan(&n, &a.Mode, &a.Status, &a.ExpiresAt, &a.LastError, &a.Enabled, &a.LastUsedAt, &a.HasToken); err != nil {
			arows.Close()
			return nil, err
		}
		cc.accts[n] = a
	}
	arows.Close()
	if err := arows.Err(); err != nil {
		return nil, err
	}
	if conv != nil {
		cc.conv = true
		orows, err := tx.Query(ctx, connQ("session_off_of"), *conv, user)
		if err != nil {
			return nil, fmt.Errorf("读取本次对话的连接器开关: %w", err)
		}
		for orows.Next() {
			var n string
			if err := orows.Scan(&n); err != nil {
				orows.Close()
				return nil, err
			}
			cc.off[n] = true
		}
		orows.Close()
		if err := orows.Err(); err != nil {
			return nil, err
		}
	}
	return cc, nil
}

// isOpen：已导入当前版本、管理员没有关闭、开放给本人（没有设置开放范围 = 全员，ADR-493）、所需企业应用已配置。
func (cc *connectorUserCtx) isOpen(name string) bool {
	return cc.closedText(name) == ""
}

// closedText 返回员工不能使用的原因（卡片的 statusText）；可以使用时为空。
func (cc *connectorUserCtx) closedText(name string) string {
	p, ok := cc.pkgs[name]
	switch {
	case !ok:
		return "管理员还没有开通"
	case !optionsOf(cc.opts, name).Enabled:
		return "管理员已关闭"
	case cc.limit[name] && !cc.open[name]:
		return "没有开放给你"
	case p.Manifest.EnterpriseApp != "" && !cc.apps[p.Manifest.EnterpriseApp]:
		return "管理员还没有开通"
	}
	return ""
}

func connectorAbilityNames(m *ConnectorManifest) []string {
	out := []string{}
	for _, a := range m.Abilities {
		out = append(out, a.Name)
	}
	return out
}

func connectorModeText(m *ConnectorManifest, mode string) string {
	switch mode {
	case ConnectorModeOrg:
		return "通过公司" + m.Title
	case ConnectorModePersonal:
		return "用你的" + m.Title + "账号"
	}
	return ""
}

func connectorAuthLabel(m *ConnectorManifest, mode string) string {
	if mode == ConnectorModeOrg {
		return "通过公司" + m.Title + "（无需授权）"
	}
	return "用我的" + m.Title + "账号授权"
}

func timePtrString(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

// card 生成员工看到的一张连接器卡片（第 23.5.7.2 节）。
func (cc *connectorUserCtx) card(name string, now time.Time) map[string]any {
	p := cc.pkgs[name]
	m := p.Manifest
	opt := optionsOf(cc.opts, name)
	acct := cc.accts[name]
	open := cc.isOpen(name)
	mode := effectiveConnectorMode(m, opt.AllowPersonalAuth, acct)
	st := deriveConnectorStatus(connectorStatusInput{Open: open, Mode: mode, Title: m.Title, Account: acct, Now: now})
	if !open {
		st.Text = cc.closedText(name)
	}
	if st.Status == ConnectorStatusNotConnected {
		st.Hint = "需要你用" + m.Title + "账号授权一次"
	}
	if st.Status == ConnectorStatusAvailable {
		st.Hint = connectorModeText(m, mode)
		if mode == ConnectorModeOrg {
			st.Hint += "，管理员已开通，无需授权"
		}
	}
	authOpts := []map[string]any{}
	if open {
		for _, md := range allowedConnectorModes(m, opt.AllowPersonalAuth) {
			authOpts = append(authOpts, map[string]any{"mode": md, "label": connectorAuthLabel(m, md)})
		}
	}
	enabled := acct == nil || acct.Enabled
	out := map[string]any{
		"name": m.Name, "title": m.Title, "vendor": m.Vendor, "description": m.Description, "version": m.Version,
		"iconData": p.IconData, "abilities": connectorAbilityNames(m),
		"status": st.Status, "statusText": st.Text, "hint": st.Hint, "action": st.Action,
		"mode": "", "modeText": "", "authOptions": authOpts, "enabled": enabled, "lastUsedAt": nil,
	}
	if open {
		out["mode"], out["modeText"] = mode, connectorModeText(m, mode)
	}
	if acct != nil {
		out["lastUsedAt"] = timePtrString(acct.LastUsedAt)
	}
	if cc.conv {
		out["sessionEnabled"] = enabled && !cc.off[name]
	}
	decorateConnectorCardSkills(out, p) // 随连接器提供的技能（ADR-419）
	return out
}

func (cc *connectorUserCtx) sortedNames() []string {
	names := make([]string, 0, len(cc.pkgs))
	for n := range cc.pkgs {
		names = append(names, n)
	}
	// 可用的在前，其余按名称
	sort.Slice(names, func(i, j int) bool {
		oi, oj := cc.isOpen(names[i]), cc.isOpen(names[j])
		if oi != oj {
			return oi
		}
		return names[i] < names[j]
	})
	return names
}

// ---------- 给 r7cli 的执行入口 ----------

// ConnectorExec 是 connector_run 执行一条连接器命令所需的全部信息。
type ConnectorExec struct {
	Manifest   *ConnectorManifest
	Mode       string
	HostDir    string // 宿主上的连接器目录（当前版本）
	SandboxDir string // 沙箱内目录 /opt/zeokeel/connectors/<名称>
	Bin        string // 沙箱内程序路径（本机架构）
	Env        []string
	Commands   []ConnectorCommandRule
	// AccountStatus 是员工账号的存储状态（connected / expired / error；没有账号行为空），供 connector_run 推进状态机。
	AccountStatus string
	// StateDir 见 ConnectorEnvInput.StateDir（工作区不可用时为空）。
	StateDir string
	// AllowSessionRule：管理员是否允许"这次对话里，再发给这些人不用问我"（连接器目录选项，默认允许；对外发送闸门用）。
	AllowSessionRule bool
}

// ConnectorExec 校验员工能否在这次对话里使用该连接器（四类错误），并返回执行信息与凭据环境变量。
// conversationID 为 uuid.Nil 时不检查"本次对话关掉"。
func (s *Service) ConnectorExec(ctx context.Context, userID, conversationID uuid.UUID, name string) (*ConnectorExec, error) {
	var out *ConnectorExec
	var token, tokenCipher string
	var app *EnterpriseAppSecret
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		var conv *uuid.UUID
		if conversationID != uuid.Nil {
			conv = &conversationID
		}
		cc, err := s.loadConnectorUserCtx(ctx, tx, userID, conv)
		if err != nil {
			return err
		}
		p, ok := cc.pkgs[name]
		if !ok {
			return connectorError(ConnectorReasonNotEnabled, name)
		}
		m := p.Manifest
		if !cc.isOpen(name) {
			return connectorError(ConnectorReasonNotEnabled, m.Title)
		}
		acct := cc.accts[name]
		if (acct != nil && !acct.Enabled) || cc.off[name] {
			e := connectorError(ConnectorReasonNotEnabled, m.Title)
			e.Message = "你已关掉" + m.Title + "连接器，可以在「连接器」或本次对话的连接器菜单里重新打开"
			return e
		}
		mode := effectiveConnectorMode(m, optionsOf(cc.opts, name).AllowPersonalAuth, acct)
		st := deriveConnectorStatus(connectorStatusInput{Open: true, Mode: mode, Title: m.Title, Account: acct, Now: s.d.Now()})
		switch st.Status {
		case ConnectorStatusNotConnected:
			return connectorError(ConnectorReasonNotConnected, m.Title)
		case ConnectorStatusExpired:
			return connectorError(ConnectorReasonExpired, m.Title)
		}
		if mode == ConnectorModePersonal {
			var am string
			if err := tx.QueryRow(ctx, connQ("account_token"), userID, name).Scan(&am, &tokenCipher); err != nil {
				return fmt.Errorf("读取个人凭据: %w", err)
			}
		}
		if m.EnterpriseApp != "" {
			if app, err = s.enterpriseAppSecretTx(ctx, tx, m.EnterpriseApp); err != nil {
				return err
			}
		}
		out = &ConnectorExec{Manifest: m, Mode: mode, HostDir: p.Dir, SandboxDir: ConnectorSandboxDir(name), Bin: ConnectorSandboxBin(m), Commands: p.Commands,
			AllowSessionRule: optionsOf(cc.opts, name).AllowSessionRule}
		if acct != nil {
			out.AccountStatus = acct.Status
		}
		return nil
	})
	if err != nil {
		return nil, mapDBError(err)
	}
	if tokenCipher != "" {
		if s.d.DecryptSecret == nil {
			return nil, contract.Errorf(contract.CodeUnavailable, "密钥解密服务未启用")
		}
		if token, err = s.d.DecryptSecret(tokenCipher); err != nil {
			return nil, fmt.Errorf("解密个人凭据: %w", err)
		}
	}
	out.StateDir = s.connectorStateDir(ctx, userID, name)
	if d := s.connectorDriver(name); d != nil {
		env, err := d.Env(ctx, ConnectorEnvInput{UserID: userID, Manifest: out.Manifest, Mode: out.Mode, Token: token, App: app, StateDir: out.StateDir})
		if err != nil {
			return nil, err
		}
		out.Env = env
	}
	return out, nil
}

// ConnectorEvent 是推进账号状态的一次事件。
type ConnectorEvent struct {
	Kind      ConnectorEventKind
	Mode      string     // authorized 时：org | personal
	Token     string     // authorized 时的个人凭据明文（加密保存）
	ExpiresAt *time.Time // authorized 时：授权到期时间（可刷新的以刷新令牌到期为准）
	Reason    string     // failed 时：业务化原因（"对方服务连不上"等）
}

// ConnectorAccountEvent 按状态机推进员工的连接状态（第 23.5.1.1 节）；非法转换返回 conflict。
func (s *Service) ConnectorAccountEvent(ctx context.Context, userID uuid.UUID, name string, ev ConnectorEvent) error {
	var cipher *string
	if ev.Kind == ConnectorAuthorized && ev.Token != "" {
		if s.d.EncryptSecret == nil {
			return contract.Errorf(contract.CodeUnavailable, "密钥加密服务未启用")
		}
		enc, err := s.d.EncryptSecret(connectorSecretPurpose, ev.Token)
		if err != nil {
			return fmt.Errorf("加密个人凭据: %w", err)
		}
		cipher = &enc
	}
	return mapDBError(store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		return s.connectorAccountEventTx(ctx, tx, userID, name, ev, cipher)
	}))
}

func (s *Service) connectorAccountEventTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, name string, ev ConnectorEvent, cipher *string) error {
	from := ""
	var cur connectorAccountRow
	err := tx.QueryRow(ctx, connQ("account_lock"), userID, name).Scan(&cur.Mode, &cur.Status, &cur.ExpiresAt, &cur.LastError, &cur.Enabled, &cur.LastUsedAt, &cur.HasToken)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return fmt.Errorf("读取连接状态: %w", err)
	default:
		from = cur.Status
	}
	to, err := nextConnectorAccountStatus(from, ev.Kind)
	if err != nil {
		return contract.Errorf(contract.CodeConflict, "%s", err.Error())
	}
	now := s.d.Now()
	switch {
	case ev.Kind == ConnectorDisconnected:
		_, err = tx.Exec(ctx, connQ("account_delete"), userID, name)
	case ev.Kind == ConnectorAuthorized:
		mode := orDefault(ev.Mode, ConnectorModePersonal)
		_, err = tx.Exec(ctx, connQ("account_upsert_connected"), userID, name, mode, cipher, ev.ExpiresAt, now)
	default:
		reason := ""
		if to == connectorAcctError {
			reason = orDefault(ev.Reason, "对方服务连不上")
		}
		_, err = tx.Exec(ctx, connQ("account_set_status"), userID, name, to, reason, now)
	}
	if err != nil {
		return fmt.Errorf("更新连接状态: %w", err)
	}
	return nil
}

// ConnectorCall 是一次连接器使用记录。
type ConnectorCall struct {
	UserID    uuid.UUID
	Connector string
	Kind      string // read | self_write | outbound
	Summary   string // 业务化的一句话："在飞书查看明天的日程"
	OK        bool
	TaskID    *uuid.UUID
}

// RecordConnectorCall 写使用记录并更新最近使用时间（企业凭据方式第一次使用时建一行账号）。
func (s *Service) RecordConnectorCall(ctx context.Context, c ConnectorCall) error {
	switch c.Kind {
	case ConnectorKindRead, ConnectorKindSelfWrite, ConnectorKindOutbound:
	default:
		return fmt.Errorf("连接器使用记录的类型非法：%q", c.Kind)
	}
	summary := truncateAgentRunes(strings.TrimSpace(c.Summary), 200)
	return mapDBError(store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		now := s.d.Now()
		if _, err := tx.Exec(ctx, connQ("call_insert"), s.d.NewID(), c.UserID, c.Connector, c.Kind, summary, c.OK, c.TaskID, now); err != nil {
			return fmt.Errorf("写连接器使用记录: %w", err)
		}
		if _, err := tx.Exec(ctx, connQ("account_touch"), c.UserID, c.Connector, now); err != nil {
			return fmt.Errorf("更新最近使用时间: %w", err)
		}
		return nil
	}))
}

// connectorMounts 返回该员工本次执行的连接器只读挂载（ADR-385）：已导入、开放给本人、企业应用已配置。
func (s *Service) connectorMounts(ctx context.Context, userID uuid.UUID) ([]sandbox.ReadOnlyMount, error) {
	pkgs, err := s.currentConnectors()
	if err != nil || len(pkgs) == 0 {
		return nil, err
	}
	var out []sandbox.ReadOnlyMount
	err = store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		cc, err := s.loadConnectorUserCtx(ctx, tx, userID, nil)
		if err != nil {
			return err
		}
		for _, n := range cc.sortedNames() {
			if cc.isOpen(n) {
				out = append(out, sandbox.ReadOnlyMount{Source: cc.pkgs[n].Dir, Target: ConnectorSandboxDir(n)})
			}
		}
		return nil
	})
	if len(out) > 32 {
		out = out[:32]
	}
	return out, err
}

// ---------- 员工能力 ----------

const connectorCardProps = `"name":{"type":"string"},"title":{"type":"string"},"vendor":{"type":"string"},"description":{"type":"string"},"version":{"type":"string"},` +
	`"iconData":{"type":"string"},"abilities":{"type":"array","items":{"type":"string"}},` +
	`"status":{"type":"string","enum":["available","not_connected","expired","error","not_enabled"]},"statusText":{"type":"string"},"hint":{"type":"string"},` +
	`"action":{"type":"string","enum":["detail","authorize","reauthorize","retry","none"]},"mode":{"type":"string","enum":["org","personal",""]},"modeText":{"type":"string"},` +
	`"authOptions":{"type":"array","items":{"type":"object","properties":{"mode":{"type":"string"},"label":{"type":"string"}},"required":["mode","label"]}},` +
	`"enabled":{"type":"boolean"},"sessionEnabled":{"type":"boolean"},"lastUsedAt":` + nullDateStr

var connectorCardSchema = outSchema(connectorCardProps, "name", "title", "status", "statusText", "hint", "action", "enabled")

const connectorNameIn = `"name":{"type":"string","minLength":1,"maxLength":64}`

func (s *Service) connectorSpecs() []contract.CapabilitySpec {
	mine := querySpec("platform.connector.mine", "我的连接器",
		"列出已导入的连接器及本人的连接状态（可用 / 已连接 / 未连接 / 需要重新授权 / 连接出错 / 管理员还没有开通）；给出 conversationId 时 sessionEnabled 表示本次对话是否使用。",
		prop("conversationId", uuidType),
		outSchema(`"customAllowed":{"type":"boolean"},"items":{"type":"array","items":`+connectorCardSchema+`}`, "customAllowed", "items"),
		s.connectorMine, ex("我的连接器", `{}`, ""))
	uiOnly(&mine)
	get := querySpec("platform.connector.get", "连接器详情",
		"读取一个连接器的卡片、连接方式、能做的事（只读 / 改我的东西 / 对外发送）、最近 10 次使用、免确认规则与技术信息。",
		connectorNameIn,
		outSchema(connectorCardProps+`,"method":{"type":"string"},"groups":{"type":"object"},"recent":{"type":"array"},"rules":{"type":"array"},"tech":{"type":"object"}`,
			"name", "status", "groups", "recent", "rules", "tech"),
		s.connectorGet, ex("查看演示连接器", `{"name":"demo"}`, ""))
	get.Input = json.RawMessage(objSchema(connectorNameIn, "name"))
	uiOnly(&get)
	setEnabled := mutationSpec("platform.connector.set_enabled", "开关连接器",
		"打开或关闭本人的某个连接器（关掉后助理不再使用它，授权保留）。", contract.RiskLow, false,
		connectorNameIn+","+prop("enabled", `{"type":"boolean"}`), connectorCardSchema, []string{"name", "enabled"}, s.connectorSetEnabled,
		ex("关掉演示连接器", `{"name":"demo","enabled":false}`, ""))
	uiOnly(&setEnabled)
	disconnect := mutationSpec("platform.connector.disconnect", "断开连接器",
		"断开本人的连接并清除平台保存的个人凭据；之后助理不能再用你的账号操作。企业凭据方式的连接器断开后恢复为默认状态。", contract.RiskLow, true,
		connectorNameIn, connectorCardSchema, []string{"name"}, s.connectorDisconnect, ex("断开演示连接器", `{"name":"demo"}`, ""))
	uiOnly(&disconnect)
	promptProps := `"state":{"type":"string"},"status":{"type":"string","enum":["pending","done"]},"kind":{"type":"string","enum":["device","qrcode","link","none"]},` +
		`"step":{"type":"string","enum":["link_app","sign_in"]},"url":{"type":"string"},"qrData":{"type":"string"},"userCode":{"type":"string"},"expiresAt":` + nullDateStr
	authOut := outSchema(promptProps+`,"card":`+connectorCardSchema, "state", "status", "kind")
	start := mutationSpec("platform.connector.auth.start", "开始授权连接器",
		"开始用本人账号授权（设备码 / 扫码，由连接器实现）或选择通过公司凭据使用（mode = org，立即完成）。", contract.RiskLow, false,
		connectorNameIn+","+prop("mode", `{"type":"string","enum":["org","personal"]}`), authOut, []string{"name"}, s.connectorAuthStart,
		ex("授权演示连接器", `{"name":"demo","mode":"personal"}`, ""))
	uiOnly(&start)
	pollOut := outSchema(`"status":{"type":"string","enum":["pending","done","expired","denied","failed","org_disabled"]},"message":{"type":"string"},"card":`+connectorCardSchema+
		`,"next":{"type":"object","properties":{`+promptProps+`},"required":["state","status","kind"]}`, "status")
	stateIn := connectorNameIn + "," + prop("state", `{"type":"string","minLength":1,"maxLength":512}`)
	poll := querySpec("platform.connector.auth.poll", "查询授权结果",
		"查询一次授权是否完成；完成时保存个人凭据并返回新的卡片；分步授权进入下一步时 status 仍为 pending，并在 next 里给出新的 state 与链接（之后用新的 state 查询）。", stateIn, pollOut, s.connectorAuthPoll, ex("查询授权", `{"name":"demo","state":"s1"}`, ""))
	poll.Input = json.RawMessage(objSchema(stateIn, "name", "state"))
	uiOnly(&poll)
	cancel := mutationSpec("platform.connector.auth.cancel", "取消授权",
		"取消进行中的授权，不留下任何保存的状态。", contract.RiskLow, false, stateIn, outSchema(""), []string{"name", "state"}, s.connectorAuthCancel,
		ex("取消授权", `{"name":"demo","state":"s1"}`, ""))
	uiOnly(&cancel)
	sess := mutationSpec("platform.connector.session.set", "本次对话使用的连接器",
		"在本次对话中打开或关闭某个连接器（只影响这次对话）。", contract.RiskLow, false,
		prop("conversationId", uuidType)+","+connectorNameIn+","+prop("enabled", `{"type":"boolean"}`),
		outSchema(`"name":{"type":"string"},"sessionEnabled":{"type":"boolean"}`, "name", "sessionEnabled"),
		[]string{"conversationId", "name", "enabled"}, s.connectorSessionSet,
		ex("本次对话不用演示连接器", `{"conversationId":"0190a000-0000-7000-8000-000000000001","name":"demo","enabled":false}`, ""))
	uiOnly(&sess)
	out := append([]contract.CapabilitySpec{mine, get, setEnabled, disconnect, start, poll, cancel, sess, s.connectorNotifySpec()}, s.connectorAdminSpecs()...)
	return append(out, s.connectorSkillSpecs()...)
}

func (s *Service) connectorCardTx(ctx context.Context, tx pgx.Tx, user uuid.UUID, name string, conv *uuid.UUID) (*connectorUserCtx, map[string]any, error) {
	cc, err := s.loadConnectorUserCtx(ctx, tx, user, conv)
	if err != nil {
		return nil, nil, err
	}
	if _, ok := cc.pkgs[name]; !ok {
		return nil, nil, notFound("连接器")
	}
	return cc, cc.card(name, s.d.Now()), nil
}

func (s *Service) connectorMine(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ConversationID *uuid.UUID `json:"conversationId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	out := map[string]any{"items": []any{}, "customAllowed": true}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		cc, err := s.loadConnectorUserCtx(ctx, tx, c.Principal.UserID, in.ConversationID)
		if err != nil {
			return err
		}
		items := []any{}
		for _, n := range cc.sortedNames() {
			items = append(items, cc.card(n, s.d.Now()))
		}
		out["items"] = items
		allowed, err := settingAllowed(ctx, tx, settingPersonalMCPAllowed)
		out["customAllowed"] = allowed
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}

func settingAllowed(ctx context.Context, tx pgx.Tx, key string) (bool, error) {
	raw, err := store.GetSetting(ctx, tx, key)
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("读取设置 %s: %w", key, err)
	}
	var v struct {
		Allowed *bool `json:"allowed"`
	}
	if json.Unmarshal(raw, &v) != nil || v.Allowed == nil {
		return true, nil
	}
	return *v.Allowed, nil
}

func (s *Service) connectorGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var out map[string]any
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		cc, card, err := s.connectorCardTx(ctx, tx, c.Principal.UserID, in.Name, nil)
		if err != nil {
			return err
		}
		m := cc.pkgs[in.Name].Manifest
		groups := map[string][]string{"read": {}, "selfWrite": {}, "outbound": {}}
		for _, a := range m.Abilities {
			k := map[string]string{ConnectorKindRead: "read", ConnectorKindSelfWrite: "selfWrite", ConnectorKindOutbound: "outbound"}[a.Kind]
			groups[k] = append(groups[k], a.Name)
		}
		recent := []any{}
		rows, err := tx.Query(ctx, connQ("calls_recent"), c.Principal.UserID, in.Name)
		if err != nil {
			return fmt.Errorf("读取使用记录: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var at time.Time
			var summary, kind string
			var ok bool
			if err := rows.Scan(&at, &summary, &kind, &ok); err != nil {
				return err
			}
			recent = append(recent, map[string]any{"at": at.UTC().Format(time.RFC3339), "summary": summary, "kind": kind, "ok": ok})
		}
		if err := rows.Err(); err != nil {
			return err
		}
		method := "管理员还没有开通"
		if mt, _ := card["modeText"].(string); mt != "" {
			method = mt
		}
		domains := m.Domains
		if domains == nil {
			domains = []string{}
		}
		card["method"] = method
		card["groups"] = groups
		card["recent"] = recent
		card["rules"] = []any{}
		card["tech"] = map[string]any{"version": m.Version, "license": m.License, "vendor": m.Vendor, "domains": domains}
		out = card
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}

func (s *Service) connectorSetEnabled(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	me := c.Principal.UserID
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, _, err := s.connectorCardTx(ctx, tx, me, in.Name, nil); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, connQ("account_set_enabled"), me, in.Name, in.Enabled, s.d.Now()); err != nil {
			return nil, fmt.Errorf("保存连接器开关: %w", err)
		}
		_, card, err := s.connectorCardTx(ctx, tx, me, in.Name, nil)
		if err != nil {
			return nil, err
		}
		sum := map[string]any{"name": in.Name, "enabled": in.Enabled}
		return &outcome{Value: card, Ident: sum, Summary: sum}, nil
	})
}

func (s *Service) connectorDisconnect(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	me := c.Principal.UserID
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, _, err := s.connectorCardTx(ctx, tx, me, in.Name, nil); err != nil {
			return nil, err
		}
		if err := s.connectorAccountEventTx(ctx, tx, me, in.Name, ConnectorEvent{Kind: ConnectorDisconnected}, nil); err != nil {
			return nil, err
		}
		_, card, err := s.connectorCardTx(ctx, tx, me, in.Name, nil)
		if err != nil {
			return nil, err
		}
		sum := map[string]any{"name": in.Name}
		return &outcome{Value: card, Ident: sum, Summary: sum}, nil
	})
}

// connectorAuthTarget 校验能否授权并返回清单与企业应用凭据。
func (s *Service) connectorAuthTarget(ctx context.Context, c *contract.Call, name string) (*ConnectorManifest, *EnterpriseAppSecret, []string, error) {
	var m *ConnectorManifest
	var app *EnterpriseAppSecret
	var allowed []string
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		cc, _, err := s.connectorCardTx(ctx, tx, c.Principal.UserID, name, nil)
		if err != nil {
			return err
		}
		m = cc.pkgs[name].Manifest
		if !cc.isOpen(name) {
			return connectorError(ConnectorReasonNotEnabled, m.Title)
		}
		allowed = allowedConnectorModes(m, optionsOf(cc.opts, name).AllowPersonalAuth)
		if m.EnterpriseApp != "" {
			app, err = s.enterpriseAppSecretTx(ctx, tx, m.EnterpriseApp)
		}
		return err
	})
	return m, app, allowed, err
}

func (s *Service) connectorAuthDriver(name string) ConnectorAuthDriver {
	d, _ := s.connectorDriver(name).(ConnectorAuthDriver)
	return d
}

func (s *Service) connectorAuthStart(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name string `json:"name"`
		Mode string `json:"mode"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	me := c.Principal.UserID
	m, app, allowed, err := s.connectorAuthTarget(ctx, c, in.Name)
	if err != nil {
		return nil, err
	}
	mode := in.Mode
	if mode == "" {
		mode = ConnectorModePersonal
		if !slices.Contains(allowed, mode) && len(allowed) > 0 {
			mode = allowed[0]
		}
	}
	if !slices.Contains(allowed, mode) {
		return nil, contract.Errorf(contract.CodeForbidden, "管理员没有允许用个人账号授权%s", m.Title)
	}
	if mode == ConnectorModeOrg {
		// 选择通过公司凭据：清掉个人凭据，回到企业凭据方式。
		res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
			if err := s.connectorAccountEventTx(ctx, tx, me, in.Name, ConnectorEvent{Kind: ConnectorDisconnected}, nil); err != nil {
				return nil, err
			}
			_, card, err := s.connectorCardTx(ctx, tx, me, in.Name, nil)
			if err != nil {
				return nil, err
			}
			sum := map[string]any{"name": in.Name, "mode": mode}
			return &outcome{Value: map[string]any{"state": "", "status": ConnectorAuthDone, "kind": "none", "card": card}, Ident: sum, Summary: sum}, nil
		})
		if err == nil {
			s.resumeConnectorWaiters(ctx, me, in.Name) // 改用公司凭据后，等这个连接器的任务自动继续（ADR-404）
		}
		return res, err
	}
	d := s.connectorAuthDriver(in.Name)
	if d == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "%s暂不支持在平台内授权，请联系管理员", m.Title)
	}
	p, err := d.StartAuth(ctx, ConnectorAuthInput{UserID: me, Manifest: m, App: app})
	if err != nil {
		if ce := contract.AsError(err); ce != nil {
			return nil, ce
		}
		s.d.Logger.Warn("开始连接器授权失败", "connector", in.Name, "err", err)
		return nil, connectorError(ConnectorReasonUnreachable, m.Title)
	}
	return result(connectorPromptView(p)), nil
}

// connectorPromptView 是授权提示的输出（auth.start 与 auth.poll 的 next）。
func connectorPromptView(p *ConnectorAuthPrompt) map[string]any {
	out := map[string]any{"state": p.State, "status": ConnectorAuthPending, "kind": orDefault(p.Kind, "device"), "url": p.URL, "qrData": p.QRData, "userCode": p.UserCode, "expiresAt": nil}
	if p.Step != "" {
		out["step"] = p.Step
	}
	if !p.ExpiresAt.IsZero() {
		out["expiresAt"] = p.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return out
}

func (s *Service) connectorAuthPoll(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name  string `json:"name"`
		State string `json:"state"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	me := c.Principal.UserID
	m, app, allowed, err := s.connectorAuthTarget(ctx, c, in.Name)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(allowed, ConnectorModePersonal) {
		return nil, contract.Errorf(contract.CodeForbidden, "管理员没有允许用个人账号授权%s", m.Title)
	}
	d := s.connectorAuthDriver(in.Name)
	if d == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "%s暂不支持在平台内授权，请联系管理员", m.Title)
	}
	o, err := d.PollAuth(ctx, ConnectorAuthInput{UserID: me, Manifest: m, App: app}, in.State)
	if err != nil {
		if ce := contract.AsError(err); ce != nil {
			return nil, ce
		}
		s.d.Logger.Warn("查询连接器授权失败", "connector", in.Name, "err", err)
		return result(map[string]any{"status": ConnectorAuthFailed, "message": "暂时连不上" + m.Title + "，请稍后重试"}), nil
	}
	out := map[string]any{"status": o.Status, "message": o.Message}
	switch o.Status {
	case ConnectorAuthDone:
		if err := s.ConnectorAccountEvent(ctx, me, in.Name, ConnectorEvent{Kind: ConnectorAuthorized, Mode: ConnectorModePersonal, Token: o.Token, ExpiresAt: o.ExpiresAt}); err != nil {
			return nil, err
		}
		if out["message"] == "" {
			out["message"] = "已连接"
		}
		err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
			_, card, err := s.connectorCardTx(ctx, tx, me, in.Name, nil)
			out["card"] = card
			return err
		})
		if err != nil {
			return nil, err
		}
		s.resumeConnectorWaiters(ctx, me, in.Name) // 授权完成：等这个连接器的任务自动继续（ADR-404）
	case ConnectorAuthOrgDisabled:
		out["message"] = orDefault(o.Message, "公司"+m.Title+"还没有开通，需要管理员处理")
	case ConnectorAuthExpired:
		out["message"] = orDefault(o.Message, "授权链接已过期，请重新获取")
	case ConnectorAuthDenied:
		out["message"] = orDefault(o.Message, "你在"+m.Title+"里拒绝了授权")
	case ConnectorAuthFailed:
		out["message"] = orDefault(o.Message, "授权没有成功，请重试")
	case ConnectorAuthPending:
		if o.Next != nil {
			out["next"] = connectorPromptView(o.Next)
		}
	default:
		return nil, fmt.Errorf("连接器 %s 的授权驱动返回了未知状态 %q", in.Name, o.Status)
	}
	return result(out), nil
}

func (s *Service) connectorAuthCancel(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name  string `json:"name"`
		State string `json:"state"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	m, app, _, err := s.connectorAuthTarget(ctx, c, in.Name)
	if err != nil {
		return nil, err
	}
	if d := s.connectorAuthDriver(in.Name); d != nil {
		if err := d.CancelAuth(ctx, ConnectorAuthInput{UserID: c.Principal.UserID, Manifest: m, App: app}, in.State); err != nil {
			s.d.Logger.Warn("取消连接器授权失败", "connector", in.Name, "err", err)
		}
	}
	return result(map[string]any{}), nil
}

func (s *Service) connectorSessionSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ConversationID uuid.UUID `json:"conversationId"`
		Name           string    `json:"name"`
		Enabled        bool      `json:"enabled"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	me := c.Principal.UserID
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, _, err := s.connectorCardTx(ctx, tx, me, in.Name, nil); err != nil {
			return nil, err
		}
		var err error
		if in.Enabled {
			_, err = tx.Exec(ctx, connQ("session_off_delete"), in.ConversationID, in.Name, me)
		} else {
			_, err = tx.Exec(ctx, connQ("session_off_insert"), in.ConversationID, in.Name, me, s.d.Now())
		}
		if err != nil {
			return nil, fmt.Errorf("保存本次对话的连接器开关: %w", err)
		}
		v := map[string]any{"name": in.Name, "sessionEnabled": in.Enabled}
		return &outcome{Value: v, Ident: v, Summary: v}, nil
	})
}

// scanConnectorNames 执行只返回连接器名称的查询，把结果记入 into。
func scanConnectorNames(ctx context.Context, tx pgx.Tx, query string, into map[string]bool) error {
	rows, err := tx.Query(ctx, connQ(query))
	if err != nil {
		return fmt.Errorf("读取连接器开放范围: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return err
		}
		into[n] = true
	}
	return rows.Err()
}
