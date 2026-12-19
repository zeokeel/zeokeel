package schema

import (
	"context"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 应用加载问题（ADR-468）：快照替换后能力注册的结果由 cmd/zeokeel 记录（registry.LoadStatusBook）并经
// LoadStatusSource 注入，<app>.dsl.load_status 与 <app>.testenv.get 读取。

// CapabilityLoadIssue 是一个因定义无效被丢弃、未注册的能力及原因（中文）。
type CapabilityLoadIssue struct {
	Capability string `json:"capability"`
	Reason     string `json:"reason"`
}

// CapabilityLoadStatus 是应用某个环境最近一次能力注册的结果。
type CapabilityLoadStatus struct {
	Env        string    `json:"env"`
	SnapshotNo int64     `json:"snapshotNo"`
	LoadedAt   time.Time `json:"loadedAt"`
	// OK 为 false 表示整体注册失败（保留原有能力；测试版没有原有能力时全部不可用），原因在 Error。
	OK           bool                  `json:"ok"`
	Capabilities int                   `json:"capabilities"`
	Dropped      []CapabilityLoadIssue `json:"dropped"`
	Error        string                `json:"error,omitempty"`
	// Summary 是加载问题的中文简述；没有问题时为空。
	Summary string `json:"summary,omitempty"`
}

// HasProblems 报告是否有加载问题（整体失败或有被丢弃的能力）。
func (s CapabilityLoadStatus) HasProblems() bool { return !s.OK || len(s.Dropped) > 0 }

// LoadStatusSource 提供应用各环境最近一次能力注册的结果（cmd/zeokeel 注入）；未记录时 ok = false。
type LoadStatusSource interface {
	CapabilityLoadStatus(app string, env contract.Env) (CapabilityLoadStatus, bool)
}

// LoadStatusResult 是 <app>.dsl.load_status 的输出。
type LoadStatusResult struct {
	Prod        *CapabilityLoadStatus `json:"prod,omitempty"`
	Test        *CapabilityLoadStatus `json:"test,omitempty"`
	HasProblems bool                  `json:"hasProblems"`
}

// LoadStatus 返回应用正式版与测试版最近一次能力注册的结果（本实例内存中的记录）。
func (s *Service) LoadStatus(_ context.Context, key string) *LoadStatusResult {
	out := &LoadStatusResult{}
	if s.d.LoadStatus == nil {
		return out
	}
	for _, env := range []contract.Env{contract.EnvProd, contract.EnvTest} {
		st, ok := s.d.LoadStatus.CapabilityLoadStatus(key, env)
		if !ok {
			continue
		}
		if st.Dropped == nil {
			st.Dropped = []CapabilityLoadIssue{}
		}
		out.HasProblems = out.HasProblems || st.HasProblems()
		if env.IsTest() {
			out.Test = &st
		} else {
			out.Prod = &st
		}
	}
	return out
}

const loadStatusItem = `{"type":"object","properties":{"env":{"type":"string","enum":["prod","test"]},"snapshotNo":{"type":"integer"},` +
	`"loadedAt":{"type":"string","format":"date-time"},"ok":{"type":"boolean"},"capabilities":{"type":"integer"},` +
	`"dropped":{"type":"array","items":{"type":"object","properties":{"capability":{"type":"string"},"reason":{"type":"string"}},"required":["capability","reason"]}},` +
	`"error":{"type":"string"},"summary":{"type":"string"}},"required":["env","snapshotNo","ok","capabilities","dropped"]}`

// loadStatusSpec 是 <app>.dsl.load_status（只在正式版注册，需要应用管理员）。
func (s *Service) loadStatusSpec(key string) contract.CapabilitySpec {
	return s.query(key, "dsl.load_status", "能力加载状态",
		"返回正式版（prod）与测试版（test）最近一次能力注册的结果：注册的能力数、因定义无效被丢弃的能力及原因（dropped）、整体注册失败的原因（error）。"+
			"界面出现 \"平台内部错误\" 或能力不存在时先读它；原因来自草稿定义时修改草稿，再同步测试版重试。",
		inSchema(false, ``), outSchema(`"prod":`+loadStatusItem+`,"test":`+loadStatusItem+`,"hasProblems":{"type":"boolean"}`, "hasProblems"),
		func(ctx context.Context, _ *contract.Call) (*contract.Result, error) {
			return value(s.LoadStatus(ctx, key), nil)
		}, ex("读取能力加载状态", `{}`))
}
