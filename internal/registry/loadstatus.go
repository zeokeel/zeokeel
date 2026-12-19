package registry

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 应用加载问题（ADR-468）：应用快照替换后逐个组装能力，无效的只丢弃该能力并记录原因，其余照常注册；
// 最近一次结果按应用 + 环境保存在内存中（各实例由同一快照确定地得到同样的结果），供 testenv.get、
// <app>.dsl.load_status 与第 ① 步 not_found 的 details.appLoadError 读取。

// LoadIssue 是一个被丢弃的能力及原因（中文）。
type LoadIssue struct {
	Capability string `json:"capability"`
	// Title 是能力标题（界面显示它，不显示能力 ID，第 12.10.6 节）；能力 ID 留给助手与排错。
	Title  string `json:"title,omitempty"`
	Reason string `json:"reason"`
}

// LoadStatus 是应用某个环境最近一次能力注册的结果。
type LoadStatus struct {
	App        string
	Env        contract.Env
	SnapshotNo int64
	At         time.Time
	// OK 为 true 表示已注册（可能丢弃了部分能力）；false 表示整体注册失败（保留原有能力，Error 为原因）。
	OK bool
	// Capabilities 是注册成功的能力数（OK = false 时为 0）。
	Capabilities int
	Dropped      []LoadIssue
	Error        string
}

// AppLoadErrors 报告应用（某个环境）的加载问题简述。Deps.Apps 同时实现它时，第 ① 步 "能力不存在" 的
// details 附带 appLoadError（第 10.5.1 节）；没有问题时返回空串。
type AppLoadErrors interface {
	AppLoadError(app string, env contract.Env) string
}

// maxReasonRunes 是单条原因的最大长度（字符）。
const maxReasonRunes = 400

// SplitValid 逐个组装 ac 中的能力（registry.Build 与 ID 去重），返回只含有效能力的 AppCapabilities
// （被丢弃能力的 mcp.names 与别名一并去掉）与被丢弃能力的原因。不属于本应用的能力也作为无效丢弃。
func SplitValid(ac AppCapabilities) (AppCapabilities, []LoadIssue) {
	out := ac
	out.Specs = nil
	var issues []LoadIssue
	seen := map[string]bool{}
	for _, sp := range ac.Specs {
		if sp.Scope != contract.ScopeApp || sp.App != ac.App {
			issues = append(issues, LoadIssue{Capability: sp.ID, Title: sp.Title, Reason: "能力不属于应用 " + ac.App})
			continue
		}
		if seen[sp.ID] {
			issues = append(issues, LoadIssue{Capability: sp.ID, Title: sp.Title, Reason: "能力 ID 重复"})
			continue
		}
		if _, err := Build(sp); err != nil {
			issues = append(issues, LoadIssue{Capability: sp.ID, Title: sp.Title, Reason: issueReason(sp.ID, err)})
			continue
		}
		seen[sp.ID] = true
		out.Specs = append(out.Specs, sp)
	}
	if len(issues) == 0 {
		return out, nil
	}
	if ac.ToolNames != nil {
		out.ToolNames = map[string]string{}
		for id, n := range ac.ToolNames {
			if seen[id] {
				out.ToolNames[id] = n
			}
		}
	}
	if ac.Aliases != nil {
		out.Aliases = map[string]map[string]string{}
		for id, a := range ac.Aliases {
			if seen[id] {
				out.Aliases[id] = a
			}
		}
	}
	return out, issues
}

// issueReason 把 Build 的错误整理为一行中文原因：去掉 "能力 X 无效: " 前缀，换行改为 "；"，截断过长的内容。
func issueReason(id string, err error) string {
	s := strings.TrimPrefix(err.Error(), "能力 "+id+" 无效: ")
	return OneLine(s, maxReasonRunes)
}

// OneLine 把多行错误压成一行（行间用 "；"），超过 max 个字符时截断并加 "…"。
func OneLine(s string, max int) string {
	var parts []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			parts = append(parts, l)
		}
	}
	s = strings.Join(parts, "；")
	if r := []rune(s); len(r) > max {
		s = string(r[:max]) + "…"
	}
	return s
}

// Summary 返回加载问题的中文简述；没有问题时为空串。
func (s LoadStatus) Summary() string {
	if !s.OK {
		if s.Error == "" {
			return "应用能力注册失败"
		}
		return "应用能力注册失败：" + s.Error
	}
	if len(s.Dropped) == 0 {
		return ""
	}
	const show = 3
	var b strings.Builder
	b.WriteString("以下能力定义无效、未注册：")
	for i, d := range s.Dropped {
		if i == show {
			fmt.Fprintf(&b, "；等共 %d 个", len(s.Dropped))
			break
		}
		if i > 0 {
			b.WriteString("；")
		}
		b.WriteString(d.Capability + "（" + d.Reason + "）")
	}
	return b.String()
}

// LoadStatusBook 在内存中按应用 + 环境保存最近一次能力注册结果（并发安全）。由 cmd/zeokeel 在快照替换后记录。
type LoadStatusBook struct {
	mu sync.RWMutex
	m  map[string]LoadStatus
}

var _ AppLoadErrors = (*LoadStatusBook)(nil)

// NewLoadStatusBook 创建空记录。
func NewLoadStatusBook() *LoadStatusBook { return &LoadStatusBook{m: map[string]LoadStatus{}} }

// Record 记录一次注册结果（覆盖该应用该环境之前的结果）。
func (b *LoadStatusBook) Record(s LoadStatus) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.m[appRef(s.App, s.Env)] = s
}

// Get 返回应用某个环境最近一次的注册结果。
func (b *LoadStatusBook) Get(app string, env contract.Env) (LoadStatus, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	s, ok := b.m[appRef(app, env)]
	return s, ok
}

// Remove 删除应用某个环境的记录（应用或测试环境删除后）。
func (b *LoadStatusBook) Remove(app string, env contract.Env) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.m, appRef(app, env))
}

// AppLoadError 实现 AppLoadErrors。
func (b *LoadStatusBook) AppLoadError(app string, env contract.Env) string {
	s, ok := b.Get(app, env)
	if !ok {
		return ""
	}
	return s.Summary()
}

// notFoundDetails 是第 ① 步 "能力不存在" 的 details：reason = capability_not_found；能力 ID 所属应用在该环境
// 有加载问题时附 appLoadError（Deps.Apps 实现 AppLoadErrors 时，ADR-468）。
// 只给界面与平台内助手（ui / assistant / agent）；开放 API 与 MCP 外部客户端不附（ADR-470）。
func (r *Registry) notFoundDetails(p *contract.Principal, id string) map[string]any {
	d := map[string]any{"reason": ReasonCapabilityNotFound}
	switch p.Channel {
	case contract.ChannelUI, contract.ChannelAssistant, contract.ChannelAgent:
	default:
		return d
	}
	env := p.Env
	app, _, ok := strings.Cut(id, ".")
	if !ok || app == "platform" || app == "" {
		return d
	}
	if le, ok := r.deps.Apps.(AppLoadErrors); ok {
		if msg := le.AppLoadError(app, env); msg != "" {
			d["appLoadError"] = msg
		}
	}
	return d
}
