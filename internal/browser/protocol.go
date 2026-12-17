// Package browser 实现浏览器插件 WSS 协议 v1 的平台侧 BrowserBridge（第 20.6.5、16.8 节）。
//
// 该包属于第 1 层（入口），与 httpapi 并列，不 import 其他第 1 层包，也不 import internal/platform：
// 平台设置（站点黑名单）、审计写入与用户确认分别通过 StartSession/ApplyPolicy 的参数、Auditor 与 Confirmer
// 接口注入，由 cmd/zeokeel 组装（第 3.3 节、ADR-167）。
package browser

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 协议 v1 限制（browser-extension/README.md 与 protocol.js 为权威定义）。
const (
	ProtocolVersion    = 1
	MaxMessageBytes    = 4 * 1024 * 1024                 // 单条入站消息上限
	MaxScriptBytes     = 2 * 1024 * 1024                 // 脚本 UTF-8 字节上限
	MaxResultBytes     = 1024 * 1024                     // 返回值序列化上限（扩展侧强制）
	MaxRequestIDLength = 128                             // requestId 长度上限（UTF-16 码元，与扩展一致）
	MaxTimeoutMS       = 30000                           // 单次执行超时上限
	DefaultTimeoutMS   = 30000                           // 未给出 timeoutMs 时的默认值
	MaxBlockedHosts    = contract.BrowserMaxBlockedHosts // 站点黑名单条目上限
	MaxApprovalIDLen   = 256                             // approvalId 长度上限
	MaxRequestURLBytes = 8192                            // 逐次确认请求 URL 上限
)

// 错误码。扩展协议定义的错误码与扩展保持一致；带 * 的是桥接层/平台侧补充的错误码（扩展不会发送）。
const (
	// 扩展协议错误码（README 协议 v1 错误码列表 + 扩展实际使用的 origin_changed）。
	CodeInvalidRequest        = "invalid_request"
	CodeInvalidMessage        = "invalid_message"
	CodeMessageTooLarge       = "message_too_large"
	CodeNotAuthenticated      = "not_authenticated"
	CodeTabUnavailable        = "tab_unavailable"
	CodeTabBusy               = "tab_busy"
	CodeSiteForbidden         = "site_forbidden"
	CodeOriginMismatch        = "origin_mismatch"
	CodeAttachFailed          = "attach_failed"
	CodeTimeout               = "timeout"
	CodeEvaluationFailed      = "evaluation_failed"
	CodeRequestDenied         = "request_denied"
	CodeResultNotSerializable = "result_not_serializable"
	CodeResultTooLarge        = "result_too_large"
	CodeDuplicateRequest      = "duplicate_request"
	CodeDebuggerDetached      = "debugger_detached"
	CodeSessionClosed         = "session_closed"
	CodeInternal              = "internal_error"
	// OriginChanged 是扩展在脚本执行期间页面跳转到未授权来源时实际发送的错误码（README 未列出，见报告缺口）。
	CodeOriginChanged = "origin_changed"

	// 桥接层补充错误码（*）。
	CodeSessionNotFound  = "session_not_found"  // 会话不存在、已过期或已停止
	CodeSessionExpired   = "session_expired"    // 会话已过期
	CodeNotConnected     = "not_connected"      // 会话存在但扩展未连接（或连接已断开）
	CodeForbidden        = "forbidden"          // 调用者不是会话所有者
	CodeDomainNotGranted = "domain_not_granted" // 域级授权未通过（首次对 origin 执行需确认）
	CodeCancelled        = "cancelled"          // 调用方取消
	CodeAuditFailed      = "audit_failed"       // 平台审计写入失败（fail-closed）
)

// Error 是 BrowserBridge 的领域错误。Code 取上面的错误码；Message 为中文说明。
type Error struct {
	Code         string
	Message      string
	URL          string
	TabID        int
	ScriptSHA256 string
	DurationMS   int
	At           time.Time
	Retryable    bool
	Err          error
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Code == "" {
		return "browser: " + e.Message
	}
	if e.Message == "" {
		return "browser: " + e.Code
	}
	return "browser: " + e.Code + ": " + e.Message
}

func (e *Error) Unwrap() error { return e.Err }

// CodeOf 返回错误链中 *Error 的错误码；不是 *Error 时返回 ""。
func CodeOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// IsCode 报告 err 的错误码是否为 code。
func IsCode(err error, code string) bool { return CodeOf(err) == code }

func errorf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// HardForbiddenPrefixes 返回硬禁止前缀的副本（供 /admin/browser 只读展示；与 platform.BrowserHardForbidden 共用 contract 实现）。
func HardForbiddenPrefixes() []string { return contract.BrowserHardForbiddenPrefixes() }

// ScriptSHA256 返回脚本 UTF-8 字节的 SHA-256（小写十六进制）。与扩展 crypto.subtle.digest("SHA-256", TextEncoder) 一致。
func ScriptSHA256(script string) string {
	sum := sha256.Sum256([]byte(script))
	return hex.EncodeToString(sum[:])
}

// NormalizeBlockedHosts 校验并归一化站点黑名单（实现统一在 contract.NormalizeBrowserBlockedHosts，与 platform 侧共用）。
func NormalizeBlockedHosts(entries []string) ([]string, error) {
	return contract.NormalizeBrowserBlockedHosts(entries)
}

// blockedBase 去掉 `*.` 前缀并归一化黑名单条目；非法条目返回 ""（忽略，不阻断其他条目）。
func blockedBase(entry string) string {
	s := strings.TrimSpace(entry)
	s = strings.TrimPrefix(s, "*.")
	h, err := contract.NormalizeBrowserHost(s)
	if err != nil {
		return ""
	}
	return h
}

// IsBlockedHost 报告主机名是否命中站点黑名单。匹配语义与扩展 isAllowedUrl 一致：
// host == 条目 或 host 以 "."+条目 结尾（`*.` 前缀与裸主机名都按后缀匹配；`*.example.com` 与 `example.com`
// 均覆盖子域，这是扩展 normalizeBlockedHosts 的既有行为，平台侧保持一致以避免「平台放行、扩展拒绝」的分歧）。
func IsBlockedHost(host string, blockedHosts []string) bool {
	h, err := contract.NormalizeBrowserHost(host)
	if err != nil {
		return false
	}
	for _, entry := range blockedHosts {
		base := blockedBase(entry)
		if base == "" {
			continue
		}
		if h == base || strings.HasSuffix(h, "."+base) {
			return true
		}
	}
	return false
}

// isHardForbiddenURL 报告 URL 是否使用硬禁止协议（不区分大小写；规则统一在 contract）。
func isHardForbiddenURL(raw string) bool { return contract.IsBrowserHardForbiddenURL(raw) }

// originParts 解析 http(s) URL，返回规范来源（scheme://host[:port]）与主机名。
func originParts(rawURL string) (origin, host string, ok bool) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || isHardForbiddenURL(trimmed) {
		return "", "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", "", false
	}
	h := u.Hostname()
	if h == "" {
		return "", "", false
	}
	normalized, err := contract.NormalizeBrowserHost(h)
	if err != nil {
		return "", "", false
	}
	port := u.Port()
	if port == "" || (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	hostPart := normalized
	if strings.Contains(normalized, ":") { // IPv6 字面量
		hostPart = "[" + normalized + "]"
	}
	origin = scheme + "://" + hostPart
	if port != "" {
		origin += ":" + port
	}
	return origin, normalized, true
}

// OriginOf 返回 URL 的规范来源（scheme://host[:port]），非 http(s) 或非法时返回 ""。
func OriginOf(rawURL string) string {
	origin, _, _ := originParts(rawURL)
	return origin
}

// NormalizeOrigin 归一化并校验 expectedOrigin：必须是 http(s) 来源（可带端口），不能带路径、查询、片段或用户信息；
// 末尾斜杠、默认端口、主机名大小写会被归一化（与扩展 normalizeOrigin 的语义一致，返回规范形式用于全部校验）。
func NormalizeOrigin(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || isHardForbiddenURL(s) || strings.ContainsAny(s, "?#") {
		return ""
	}
	s = strings.TrimRight(s, "/")
	u, err := url.Parse(s)
	if err != nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return ""
	}
	origin, _, ok := originParts(s)
	if !ok {
		return ""
	}
	return origin
}

// IsAllowedPageURL 报告页面 URL 是否允许被操作：仅 http(s)、非硬禁止协议、主机名不在站点黑名单。
func IsAllowedPageURL(rawURL string, blockedHosts []string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || isHardForbiddenURL(trimmed) {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	if _, host, ok := originParts(trimmed); !ok {
		return false
	} else if IsBlockedHost(host, blockedHosts) {
		return false
	}
	return true
}

// NormalizeRequestID 校验请求 ID：非空字符串，长度 1–128（按 UTF-16 码元计，与扩展 .length 一致），不含控制字符。
func NormalizeRequestID(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("缺少 requestId（必须是非空字符串）")
	}
	if utf16Len(raw) > MaxRequestIDLength {
		return "", fmt.Errorf("requestId 超过 %d 字符", MaxRequestIDLength)
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return "", errors.New("requestId 不能包含控制字符")
		}
	}
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("requestId 不能全为空白")
	}
	return raw, nil
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// ValidateScript 校验脚本：非空、合法 UTF-8、UTF-8 字节数不超过 2MB（与扩展 validateScript 一致）。
func ValidateScript(script string) error {
	if script == "" {
		return errors.New("script 必须是非空字符串")
	}
	if !utf8.ValidString(script) {
		return errors.New("script 必须是合法的 UTF-8 文本")
	}
	if len(script) > MaxScriptBytes {
		return fmt.Errorf("script 超过 %d 字节上限", MaxScriptBytes)
	}
	return nil
}

// ValidateTimeoutMS 校验并归一化单次执行超时（毫秒）：0 表示未给出，取默认 30000；否则必须在 1–30000。
func ValidateTimeoutMS(timeoutMS int) (int, error) {
	if timeoutMS == 0 {
		return DefaultTimeoutMS, nil
	}
	if timeoutMS < 1 || timeoutMS > MaxTimeoutMS {
		return 0, fmt.Errorf("timeoutMs 必须在 1–%d 之间", MaxTimeoutMS)
	}
	return timeoutMS, nil
}

// ValidateApprovalID 校验逐次确认的 approvalId：1–256 字符，非空白、无控制字符。
func ValidateApprovalID(raw string) (string, error) {
	if raw == "" || strings.TrimSpace(raw) == "" {
		return "", errors.New("缺少 approvalId")
	}
	if len(raw) > MaxApprovalIDLen {
		return "", fmt.Errorf("approvalId 超过 %d 字符", MaxApprovalIDLen)
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return "", errors.New("approvalId 不能包含控制字符")
		}
	}
	return raw, nil
}

// IsAllowedResourceURL 报告逐次确认中的网络请求 URL 是否允许被确认：仅 http(s) 且命中站点黑名单/硬禁止时拒绝。
// 非 http(s)（data:/blob:/file: 等）一律拒绝（fail-closed）。
func IsAllowedResourceURL(rawURL string, blockedHosts []string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || len(trimmed) > MaxRequestURLBytes || isHardForbiddenURL(trimmed) {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	_, host, ok := originParts(trimmed)
	if !ok {
		return false
	}
	return !IsBlockedHost(host, blockedHosts)
}
