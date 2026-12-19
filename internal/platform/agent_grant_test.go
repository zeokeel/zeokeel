package platform

import (
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// AgentGrant.Covers：令牌有效（未撤销、未过期）且 caps 含该能力（或通配）才覆盖；没有令牌（升级前的任务）视为覆盖。
func TestAgentGrantCovers(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	revoked := now.Add(-time.Minute)
	cases := []struct {
		name string
		g    *AgentGrant
		cap  string
		want bool
	}{
		{"没有令牌", nil, "crm.customer.create", true},
		{"通配", &AgentGrant{Caps: []string{contract.AgentAllCaps}, ExpiresAt: now.Add(time.Hour)}, "crm.customer.create", true},
		{"范围内", &AgentGrant{Caps: []string{"crm.customer.create"}, ExpiresAt: now.Add(time.Hour)}, "crm.customer.create", true},
		{"范围外", &AgentGrant{Caps: []string{"crm.customer.create"}, ExpiresAt: now.Add(time.Hour)}, "crm.order.create", false},
		{"空 caps", &AgentGrant{Caps: []string{}, ExpiresAt: now.Add(time.Hour)}, "crm.customer.create", false},
		{"已过期", &AgentGrant{Caps: []string{contract.AgentAllCaps}, ExpiresAt: now}, "crm.customer.create", false},
		{"已撤销", &AgentGrant{Caps: []string{contract.AgentAllCaps}, ExpiresAt: now.Add(time.Hour), RevokedAt: &revoked}, "crm.customer.create", false},
	}
	for _, tc := range cases {
		if got := tc.g.Covers(tc.cap, now); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// agentGrantExclusionReason 给出不覆盖的原因（写任务事件，供员工查看为什么又弹卡）。
func TestAgentGrantExclusionReason(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	revoked := now
	if r := (&AgentGrant{Caps: []string{"*"}, ExpiresAt: now.Add(time.Hour), RevokedAt: &revoked}).exclusionReason("a.b.create", now); r != "revoked" {
		t.Fatalf("撤销：%q", r)
	}
	if r := (&AgentGrant{Caps: []string{"*"}, ExpiresAt: now}).exclusionReason("a.b.create", now); r != "expired" {
		t.Fatalf("过期：%q", r)
	}
	if r := (&AgentGrant{Caps: []string{"a.b.update"}, ExpiresAt: now.Add(time.Hour)}).exclusionReason("a.b.create", now); r != "out_of_scope" {
		t.Fatalf("范围外：%q", r)
	}
	if r := (&AgentGrant{Caps: []string{"*"}, ExpiresAt: now.Add(time.Hour)}).exclusionReason("a.b.create", now); r != "" {
		t.Fatalf("覆盖时原因应为空：%q", r)
	}
}
