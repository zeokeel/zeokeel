package platform

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// 连接器命令分类（第 23.5.3 节，ADR-401）：connector_run 与 connector_send（r7gate）共用。
//
// commands.yaml 每条规则：
//
//	match: [im, +messages-send]     命令前缀：与 argv 开头的命令词（遇到第一个以 - 开头的参数为止）逐词比较
//	when_flags: [--confirm-send]    可选：argv 中带其中任一参数（--x 或 --x=…）时这条才生效
//	kind: read | self_write | outbound | blocked
//	title: 发消息                    业务化的动作名（步骤标题、使用记录）
//	reason: …                       blocked 的原因（给助理与员工看）
//	confirm_flag: --yes             执行时平台追加的确认参数（只读 / 对内写由 connector_run 直接追加；对外由闸门在员工确认后追加）
//	target / content                对外发送闸门（r7gate）使用
//
// 按文件顺序取第一条命中的规则；没有命中的命令按对外处理（定案 D3），由闸门多问一次。

// 单条 argv 的限制。
const (
	maxConnectorArgs   = 128
	maxConnectorArgLen = 16000
)

// ConnectorVerdict 是一条命令的分类结果。
type ConnectorVerdict struct {
	Kind        string                // read | self_write | outbound | blocked
	Known       bool                  // 分类表里有这条命令
	Rule        *ConnectorCommandRule // 命中的规则（Known = true 时）
	Title       string                // 业务化动作名（可空）
	Reason      string                // blocked 的原因
	ConfirmFlag string                // 平台追加的确认参数（可空）
}

// connectorHelpFlags：带这些参数时命令只打印帮助，不执行业务。
var connectorHelpFlags = []string{"--help", "-h"}

// ValidateConnectorArgv 校验 argv：非空、条数与长度有上限、不含 NUL；第一个词不能为空。
func ValidateConnectorArgv(argv []string) error {
	if len(argv) == 0 {
		return fmt.Errorf("argv 不能为空，例如 [\"calendar\", \"+agenda\"]")
	}
	if len(argv) > maxConnectorArgs {
		return fmt.Errorf("参数太多（最多 %d 个）", maxConnectorArgs)
	}
	for i, a := range argv {
		if i == 0 && strings.TrimSpace(a) == "" {
			return fmt.Errorf("argv 第一个词不能为空")
		}
		if len(a) > maxConnectorArgLen {
			return fmt.Errorf("第 %d 个参数太长（最多 %d 字节）", i+1, maxConnectorArgLen)
		}
		if strings.ContainsRune(a, 0) || !utf8.ValidString(a) {
			return fmt.Errorf("第 %d 个参数含有非法字符", i+1)
		}
	}
	return nil
}

// connectorCommandWords 返回 argv 开头的命令词（遇到第一个以 - 开头的参数为止）。
func connectorCommandWords(argv []string) []string {
	for i, a := range argv {
		if strings.HasPrefix(a, "-") {
			return argv[:i]
		}
	}
	return argv
}

// ConnectorCommandText 是只含命令词的命令文本（不含参数值，用于日志与使用记录，避免记下消息正文）。
func ConnectorCommandText(argv []string) string {
	return strings.Join(connectorCommandWords(argv), " ")
}

func connectorHasFlag(argv []string, flag string) bool {
	for _, a := range argv {
		if a == flag || strings.HasPrefix(a, flag+"=") {
			return true
		}
	}
	return false
}

func connectorRuleStrings(rule *ConnectorCommandRule, key string) []string {
	raw, ok := rule.Extra[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, x := range raw {
		if s, ok := x.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

func connectorRuleString(rule *ConnectorCommandRule, key string) string {
	s, _ := rule.Extra[key].(string)
	return strings.TrimSpace(s)
}

func connectorRuleMatches(rule *ConnectorCommandRule, words, argv []string) bool {
	if len(rule.Match) == 0 || len(words) < len(rule.Match) || !slices.Equal(words[:len(rule.Match)], rule.Match) {
		return false
	}
	if flags := connectorRuleStrings(rule, "when_flags"); len(flags) > 0 {
		for _, f := range flags {
			if connectorHasFlag(argv, f) {
				return true
			}
		}
		return false
	}
	return true
}

// ClassifyConnectorCommand 按分类表判定一条命令（第 23.5.3 节）。
func ClassifyConnectorCommand(rules []ConnectorCommandRule, argv []string) ConnectorVerdict {
	for _, f := range connectorHelpFlags {
		if slices.Contains(argv, f) {
			return ConnectorVerdict{Kind: ConnectorKindRead, Known: true, Title: "查看命令帮助"}
		}
	}
	words := connectorCommandWords(argv)
	if len(words) > 0 {
		for i := range rules {
			r := &rules[i]
			if !connectorRuleMatches(r, words, argv) {
				continue
			}
			v := ConnectorVerdict{Kind: r.Kind, Known: true, Rule: r, Title: connectorRuleString(r, "title"),
				ConfirmFlag: connectorRuleString(r, "confirm_flag")}
			if v.ConfirmFlag == "null" {
				v.ConfirmFlag = ""
			}
			if r.Kind == ConnectorKindBlocked {
				v.Reason = connectorRuleString(r, "reason")
				if v.Reason == "" {
					v.Reason = "这条命令由平台统一管理（如登录、配置、升级），助理不能直接执行"
				}
			}
			return v
		}
	}
	return ConnectorVerdict{Kind: ConnectorKindOutbound}
}
