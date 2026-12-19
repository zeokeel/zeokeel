package testenv

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema"
)

// testenv.get 带出测试版的能力加载问题（ADR-468）：被丢弃的能力列在 capabilityErrors；整体注册失败时
// 状态不再显示正常（ready / syncing → failed，inSync = false，lastError 为原因）。
func TestApplyLoadStatus(t *testing.T) {
	ready := func() *Info { return &Info{Status: StatusReady, InSync: true} }

	info := ready()
	applyLoadStatus(info, schema.CapabilityLoadStatus{}, false)
	if info.Status != StatusReady || info.LoadError != nil || info.CapabilityErrors != nil {
		t.Fatalf("没有记录时不变: %+v", info)
	}

	info = ready()
	applyLoadStatus(info, schema.CapabilityLoadStatus{OK: true, Capabilities: 20,
		Dropped: []schema.CapabilityLoadIssue{{Capability: "crm.price.bulk_update", Reason: "示例不符合 inputSchema"}},
		Summary: "以下能力定义无效、未注册：crm.price.bulk_update（示例不符合 inputSchema）"}, true)
	if info.Status != StatusReady || !info.InSync || len(info.CapabilityErrors) != 1 || info.LoadError == nil ||
		!strings.Contains(*info.LoadError, "bulk_update") {
		t.Fatalf("部分丢弃: %+v", info)
	}

	info = ready()
	applyLoadStatus(info, schema.CapabilityLoadStatus{OK: false, Error: "工具名重复", Summary: "应用能力注册失败：工具名重复"}, true)
	if info.Status != StatusFailed || info.InSync || info.LastError == nil || !strings.Contains(*info.LastError, "工具名重复") ||
		info.LoadError == nil {
		t.Fatalf("整体失败: %+v", info)
	}

	// 受阻时保留原状态与原因，只附加载问题
	info = &Info{Status: StatusBlocked}
	applyLoadStatus(info, schema.CapabilityLoadStatus{OK: false, Error: "x", Summary: "应用能力注册失败：x"}, true)
	if info.Status != StatusBlocked || info.LoadError == nil {
		t.Fatalf("受阻: %+v", info)
	}
}
