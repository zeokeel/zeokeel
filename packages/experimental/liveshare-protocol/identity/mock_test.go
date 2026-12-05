// Port of DSH packages/experimental/liveshare-protocol/tests/identity-mock.spec.ts.

package identity

import (
	"net/url"
	"testing"
)

func personas() []MockIdentityPersona {
	tenant := "tenant-a"
	display := "Alice"
	avatar := "https://avatar.example/alice.png"
	return []MockIdentityPersona{
		{ID: "alice", TenantID: &tenant, DisplayName: &display, AvatarURL: &avatar},
		{ID: "bob"},
	}
}

func TestMockIdentityProviderRefusesNoIdOrNoPersona(t *testing.T) {
	list := personas()
	if _, err := NewMockIdentityProvider("", &list); err == nil || err.Error() != "mock identity provider id must not be empty" {
		t.Fatalf("empty id error = %v", err)
	}
	empty := []MockIdentityPersona{}
	if _, err := NewMockIdentityProvider("mock", &empty); err == nil || err.Error() != "mock identity provider requires at least one persona" {
		t.Fatalf("empty persona error = %v", err)
	}
	provider, err := NewMockIdentityProvider("mock", &list)
	if err != nil {
		t.Fatal(err)
	}
	if provider.ID() != "mock" || len(provider.Scopes()) != 0 {
		t.Fatalf("provider = %+v", provider)
	}
}

func TestMockIdentityProviderRedirectsWithTheSelectedPersona(t *testing.T) {
	list := personas()
	provider, err := NewMockIdentityProvider("mock", &list)
	if err != nil {
		t.Fatal(err)
	}
	hint := "bob"
	redirect, err := provider.AuthorizationURL(IdentityAuthorizationRequest{
		RedirectURI: "https://relay.example/__liveshare/auth/callback?existing=1",
		State:       "state-7",
		Scopes:      nil,
		LoginHint:   &hint,
	})
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(redirect)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme+"://"+parsed.Host+parsed.Path != "https://relay.example/__liveshare/auth/callback" {
		t.Fatalf("redirect = %q", redirect)
	}
	want := map[string]string{"existing": "1", "code": "bob", "state": "state-7"}
	query := parsed.Query()
	for key, value := range want {
		if query.Get(key) != value {
			t.Fatalf("query = %v, want %v", query, want)
		}
	}
	if len(query) != len(want) {
		t.Fatalf("query = %v, want %v", query, want)
	}
	// No login hint selects the first persona.
	fresh, err := provider.AuthorizationURL(IdentityAuthorizationRequest{
		RedirectURI: "https://relay.example/callback", State: "state-8",
	})
	if err != nil {
		t.Fatal(err)
	}
	freshURL, _ := url.Parse(fresh)
	if freshURL.Query().Get("code") != "alice" {
		t.Fatalf("code = %q", freshURL.Query().Get("code"))
	}
}

func TestMockIdentityProviderRefusesWhenNoPersonaIsSelectable(t *testing.T) {
	// DSH's spec empties the array it passed; the provider holds the same slice
	// header, so the next redirect has nothing to select.
	list := personas()
	provider, err := NewMockIdentityProvider("mock", &list)
	if err != nil {
		t.Fatal(err)
	}
	list = list[:0]
	_, err = provider.AuthorizationURL(IdentityAuthorizationRequest{RedirectURI: "https://relay.example/callback", State: "s"})
	if err == nil || err.Error() != "mock identity provider has no selectable persona" {
		t.Fatalf("error = %v", err)
	}
}

func TestMockIdentityProviderResolvesAPersona(t *testing.T) {
	list := personas()
	provider, err := NewMockIdentityProvider("mock", &list)
	if err != nil {
		t.Fatal(err)
	}
	actor, err := provider.Exchange(IdentityExchangeRequest{Code: "alice", RedirectURI: "https://relay.example/callback"})
	if err != nil {
		t.Fatal(err)
	}
	if actor.ProviderID != "mock" || actor.TenantID != "tenant-a" || actor.SubjectID != "alice" ||
		actor.DisplayName != "Alice" || actor.AvatarURL == nil || *actor.AvatarURL != "https://avatar.example/alice.png" {
		t.Fatalf("actor = %+v", actor)
	}
	// A persona with no tenant, display name, and avatar receives the
	// documented defaults.
	bob, err := provider.Exchange(IdentityExchangeRequest{Code: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	if bob.ProviderID != "mock" || bob.TenantID != "mock" || bob.SubjectID != "bob" || bob.DisplayName != "bob" || bob.AvatarURL != nil {
		t.Fatalf("bob = %+v", bob)
	}
	if _, err := provider.Exchange(IdentityExchangeRequest{Code: "nobody"}); err == nil ||
		err.Error() != "mock identity callback code is unknown" {
		t.Fatalf("unknown code error = %v", err)
	}
	emptyList := []MockIdentityPersona{{ID: ""}}
	empty, err := NewMockIdentityProvider("mock", &emptyList)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := empty.Exchange(IdentityExchangeRequest{Code: ""}); err == nil ||
		err.Error() != "mock identity persona id must not be empty" {
		t.Fatalf("empty persona error = %v", err)
	}
}
