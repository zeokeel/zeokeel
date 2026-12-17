package platform

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// connector_account 状态机、员工看到的五种状态与四类错误（第 23.5.1.1 节，ADR-384）。

// ConnectorEventKind 是推进账号状态的事件。
type ConnectorEventKind string

const (
	ConnectorAuthorized   ConnectorEventKind = "authorized"   // 授权完成（含重新授权）
	ConnectorExpired      ConnectorEventKind = "expired"      // 对方拒绝刷新 / 授权到期
	ConnectorFailed       ConnectorEventKind = "failed"       // 调用失败（连不上、被拒绝）
	ConnectorRecovered    ConnectorEventKind = "recovered"    // 出错后调用成功
	ConnectorDisconnected ConnectorEventKind = "disconnected" // 员工断开（删除账号与个人凭据）
)

// 存储状态（connector_account.status）；"" 表示没有账号行（未连接）。
const (
	connectorAcctConnected = "connected"
	connectorAcctExpired   = "expired"
	connectorAcctError     = "error"
)

// 员工看到的五种状态。
const (
	ConnectorStatusAvailable    = "available"
	ConnectorStatusNotConnected = "not_connected"
	ConnectorStatusExpired      = "expired"
	ConnectorStatusError        = "error"
	ConnectorStatusNotEnabled   = "not_enabled"
)

// 四类错误（contract.Error.details.reason）。
const (
	ConnectorReasonNotEnabled   = "connector_not_enabled"
	ConnectorReasonNotConnected = "connector_not_connected"
	ConnectorReasonExpired      = "connector_expired"
	ConnectorReasonUnreachable  = "connector_unreachable"
)

// nextConnectorAccountStatus 返回事件之后的存储状态；"" 表示删除账号行。非法转换返回错误。
func nextConnectorAccountStatus(from string, ev ConnectorEventKind) (string, error) {
	bad := func() (string, error) {
		return from, fmt.Errorf("连接状态 %q 不能接受事件 %q", orDefault(from, "未连接"), ev)
	}
	switch ev {
	case ConnectorAuthorized:
		return connectorAcctConnected, nil
	case ConnectorDisconnected:
		return "", nil
	case ConnectorExpired:
		if from == "" {
			return bad()
		}
		return connectorAcctExpired, nil
	case ConnectorFailed:
		if from == connectorAcctConnected || from == connectorAcctError {
			return connectorAcctError, nil
		}
		return bad()
	case ConnectorRecovered:
		if from == connectorAcctConnected || from == connectorAcctError {
			return connectorAcctConnected, nil
		}
		return bad()
	}
	return bad()
}

// connectorAccountRow 是 connector_account 的一行（不含凭据密文）。
type connectorAccountRow struct {
	Mode       string
	Status     string
	ExpiresAt  *time.Time
	LastError  string
	Enabled    bool
	LastUsedAt *time.Time
	HasToken   bool
}

// connectorStatusInput 是推导显示状态的输入。
type connectorStatusInput struct {
	Open    bool   // 已导入当前版本、开放给本人、所需企业应用已配置
	Mode    string // 生效的连接方式
	Title   string // 连接器名称（拼错误原因用）
	Account *connectorAccountRow
	Now     time.Time
}

// connectorStatusView 是推导结果。
type connectorStatusView struct {
	Status string
	Text   string
	Action string // detail | authorize | reauthorize | retry | none
	Hint   string
}

// deriveConnectorStatus 按第 23.5.1.1 节的表推导员工看到的状态（自上而下取第一条）。
func deriveConnectorStatus(in connectorStatusInput) connectorStatusView {
	if !in.Open {
		return connectorStatusView{ConnectorStatusNotEnabled, "管理员还没有开通", "none", "管理员开通后就能使用"}
	}
	errView := func(a *connectorAccountRow) connectorStatusView {
		hint := a.LastError
		if hint == "" {
			hint = "暂时连不上" + in.Title + "，可以稍后重试"
		}
		return connectorStatusView{ConnectorStatusError, "连接出错", "retry", hint}
	}
	a := in.Account
	if in.Mode == ConnectorModeOrg {
		if a != nil && a.Mode == ConnectorModeOrg && a.Status == connectorAcctError {
			return errView(a)
		}
		return connectorStatusView{ConnectorStatusAvailable, "可用", "detail", "管理员已开通，无需授权"}
	}
	if a == nil || a.Mode != ConnectorModePersonal {
		return connectorStatusView{ConnectorStatusNotConnected, "未连接", "authorize", "需要你用自己的账号授权一次"}
	}
	switch {
	case a.Status == connectorAcctExpired || a.ExpiresAt != nil && !a.ExpiresAt.After(in.Now):
		return connectorStatusView{ConnectorStatusExpired, "需要重新授权", "reauthorize", "授权已过期，重新授权后助理才能继续使用"}
	case a.Status == connectorAcctError:
		return errView(a)
	}
	return connectorStatusView{ConnectorStatusAvailable, "已连接", "detail", "已用你的账号授权"}
}

// allowedConnectorModes 返回员工可用的连接方式：只支持个人授权的始终允许；两者都支持时个人授权需管理员允许（D5）。
func allowedConnectorModes(m *ConnectorManifest, allowPersonal bool) []string {
	var out []string
	for _, md := range m.Identity.Modes {
		if md == ConnectorModePersonal && m.SupportsOrg() && !allowPersonal {
			continue
		}
		out = append(out, md)
	}
	return out
}

// effectiveConnectorMode 返回生效的连接方式：员工选过且仍被允许的优先，否则为默认方式（不被允许时取第一个允许的）。
func effectiveConnectorMode(m *ConnectorManifest, allowPersonal bool, a *connectorAccountRow) string {
	allowed := allowedConnectorModes(m, allowPersonal)
	if len(allowed) == 0 {
		return ""
	}
	if a != nil && slices.Contains(allowed, a.Mode) {
		return a.Mode
	}
	if slices.Contains(allowed, m.Identity.Default) {
		return m.Identity.Default
	}
	return allowed[0]
}

// connectorError 构造四类统一错误之一（消息为业务话术，details.reason 供界面与助理识别）。
func connectorError(reason, title string) *contract.Error {
	var code contract.Code
	var msg string
	switch reason {
	case ConnectorReasonNotEnabled:
		code, msg = contract.CodeForbidden, "公司还没有开通"+connectorNoun(title)+"，需要管理员开通"
	case ConnectorReasonNotConnected:
		code, msg = contract.CodeForbidden, "你还没有连接"+title+"，请到「连接器」完成授权"
	case ConnectorReasonExpired:
		code, msg = contract.CodeForbidden, title+"授权已过期，请到「连接器」重新授权"
	default:
		reason = ConnectorReasonUnreachable
		code, msg = contract.CodeUnavailable, "暂时连不上"+title+"，请稍后再试"
	}
	e := contract.Errorf(code, "%s", msg)
	e.Details = map[string]any{"reason": reason, "connector": title}
	return e
}

// connectorNoun 在标题后补"连接器"二字（标题本身以"连接器"结尾时不重复）。
func connectorNoun(title string) string {
	if strings.HasSuffix(title, "连接器") {
		return title
	}
	return title + "连接器"
}
