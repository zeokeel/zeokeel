package registry

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func TestValidCapabilityID(t *testing.T) {
	ok := []string{"crm.opportunity.win", "platform.user.me", "crm.search", "crm.dsl.draft.save", "a1.b_2"}
	bad := []string{"", "crm", "Crm.x", "crm..x", ".crm.x", "crm.x.", "crm.x-y", "1crm.x", "crm. x"}
	for _, id := range ok {
		if !ValidCapabilityID(id) {
			t.Errorf("%q 应当合法", id)
		}
	}
	for _, id := range bad {
		if ValidCapabilityID(id) {
			t.Errorf("%q 应当非法", id)
		}
	}
}

func TestDefaultToolName(t *testing.T) {
	cases := []struct {
		scope contract.Scope
		app   string
		id    string
		want  string
	}{
		{contract.ScopeApp, "crm", "crm.opportunity.win", "opportunity_win"},
		{contract.ScopeApp, "crm", "crm.dsl.draft.save", "dsl_draft_save"},
		{contract.ScopeApp, "crm", "crm.search", "search"},
		{contract.ScopePlatform, "", "platform.user.create", "user_create"},
		{contract.ScopePlatform, "", "platform.confirmation.get", "confirmation_get"},
	}
	for _, c := range cases {
		if got := DefaultToolName(c.scope, c.app, c.id); got != c.want {
			t.Errorf("%s: got %q want %q", c.id, got, c.want)
		}
	}
}

func TestValidToolName(t *testing.T) {
	if !ValidToolName("opportunity_win") || !ValidToolName(strings.Repeat("a", 48)) {
		t.Fatal("应当合法")
	}
	for _, n := range []string{"", strings.Repeat("a", 49), "Opp", "a.b", "a-b"} {
		if ValidToolName(n) {
			t.Errorf("%q 应当非法", n)
		}
	}
}
