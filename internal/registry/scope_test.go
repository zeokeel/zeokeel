package registry

import (
	"slices"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func TestDefaultScopes(t *testing.T) {
	cases := []struct {
		scope contract.Scope
		app   string
		id    string
		kind  contract.Kind
		want  []string
	}{
		{contract.ScopePlatform, "", "platform.user.me", contract.KindQuery, []string{"platform:read"}},
		{contract.ScopePlatform, "", "platform.user.create", contract.KindMutation, []string{"platform:admin"}},
		{contract.ScopePlatform, "", "platform.app.export", contract.KindJob, []string{"platform:admin"}},
		{contract.ScopeApp, "crm", "crm.opportunity.query", contract.KindQuery, []string{"app:crm:read"}},
		{contract.ScopeApp, "crm", "crm.opportunity.win", contract.KindMutation, []string{"app:crm:write"}},
		{contract.ScopeApp, "crm", "crm.opportunity.export", contract.KindJob, []string{"app:crm:write"}},
		{contract.ScopeApp, "crm", "crm.dsl.get", contract.KindQuery, []string{"app:crm:admin"}},
		{contract.ScopeApp, "crm", "crm.dsl.draft.save", contract.KindMutation, []string{"app:crm:admin"}},
		{contract.ScopeApp, "crm", "crm.migration.list", contract.KindQuery, []string{"app:crm:admin"}},
		{contract.ScopeApp, "crm", "crm.role.bind", contract.KindMutation, []string{"app:crm:admin"}},
		{contract.ScopeApp, "crm", "crm.trash.list", contract.KindQuery, []string{"app:crm:admin"}},
		{contract.ScopeApp, "crm", "crm.bi.credentials.reset", contract.KindMutation, []string{"app:crm:admin"}},
		{contract.ScopeApp, "crm", "crm.sql.query", contract.KindQuery, []string{"app:crm:admin"}},
		{contract.ScopeApp, "crm", "crm.flow.cancel", contract.KindMutation, []string{"app:crm:admin"}},
		{contract.ScopeApp, "crm", "crm.flow.list", contract.KindQuery, []string{"app:crm:read"}},
		{contract.ScopeApp, "crm", "crm.approval.reassign", contract.KindMutation, []string{"app:crm:admin"}},
		{contract.ScopeApp, "crm", "crm.approval.decide", contract.KindMutation, []string{"app:crm:write"}},
		{contract.ScopeApp, "crm", "crm.secret.set", contract.KindMutation, nil},
		{contract.ScopeApp, "crm", "crm.secret.list", contract.KindQuery, nil},
	}
	for _, c := range cases {
		got := DefaultScopes(c.scope, c.app, c.id, c.kind)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v want %v", c.id, got, c.want)
		}
	}
}

func TestScopeSatisfied(t *testing.T) {
	cases := []struct {
		have, need []string
		want       bool
	}{
		{[]string{"platform:read"}, []string{"platform:read"}, true},
		{[]string{"platform:write"}, []string{"platform:read"}, true},
		{[]string{"platform:admin"}, []string{"platform:write"}, true},
		{[]string{"platform:read"}, []string{"platform:write"}, false},
		{[]string{"platform:write"}, []string{"platform:admin"}, false},
		{[]string{"app:crm:read"}, []string{"app:crm:read"}, true},
		{[]string{"app:crm:admin"}, []string{"app:crm:read"}, true},
		{[]string{"app:crm:write"}, []string{"app:crm:admin"}, false},
		{[]string{"app:hr:write"}, []string{"app:crm:read"}, false},
		{[]string{"app:crm:read"}, []string{"platform:read"}, false},
		{[]string{"platform:admin"}, []string{"app:crm:read"}, false},
		// 满足其一即可
		{[]string{"app:crm:read"}, []string{"platform:read", "app:*:read"}, true},
		{[]string{"app:crm:write"}, []string{"app:*:read"}, true},
		{[]string{"offline_access"}, []string{"app:*:read"}, false},
		{nil, []string{"platform:read"}, false},
		// 没有任何 scope 能满足空需求（仅界面能力）
		{[]string{"platform:admin"}, nil, false},
		{[]string{"weird"}, []string{"weird"}, true},
	}
	for i, c := range cases {
		if got := ScopeSatisfied(c.have, c.need); got != c.want {
			t.Errorf("#%d have=%v need=%v: got %v", i, c.have, c.need, got)
		}
	}
}
