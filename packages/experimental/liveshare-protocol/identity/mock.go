// Port of DSH packages/experimental/liveshare-protocol/src/identity/mock.ts.
//
// A deterministic identity provider for tests; it is not an authentication
// boundary. DSH keeps the persona array by reference (its spec empties the
// caller's array and expects the next redirect to fail), so the Go provider
// holds the same slice header the caller passed.

package identity

import (
	"errors"
	"net/url"
)

// MockIdentityPersona is one fixed local identity used by tests and loopback
// demos.
type MockIdentityPersona struct {
	ID string
	// TenantID is optional; nil stands for a persona the provider issues no
	// tenant for.
	TenantID *string
	// DisplayName is optional; nil falls back to the persona id.
	DisplayName *string
	// AvatarURL is a provider-published avatar; nil stands for a provider that
	// issues none.
	AvatarURL *string
}

// MockIdentityProvider is the deterministic provider DSH tests and loopback
// demos stand on.
type MockIdentityProvider struct {
	id       string
	personas *[]MockIdentityPersona
}

// NewMockIdentityProvider builds one provider (DSH `new MockIdentityProvider`).
// personas is the caller's own slice, kept by reference.
func NewMockIdentityProvider(id string, personas *[]MockIdentityPersona) (*MockIdentityProvider, error) {
	if id == "" {
		return nil, errors.New("mock identity provider id must not be empty")
	}
	if personas == nil || len(*personas) == 0 {
		return nil, errors.New("mock identity provider requires at least one persona")
	}
	return &MockIdentityProvider{id: id, personas: personas}, nil
}

// ID implements IdentityProvider.
func (p *MockIdentityProvider) ID() string { return p.id }

// Scopes implements IdentityProvider; the mock issues none.
func (p *MockIdentityProvider) Scopes() []string { return nil }

// AuthorizationURL redirects back to the Relay callback with the selected
// fixed persona code (DSH authorizationUrl).
func (p *MockIdentityProvider) AuthorizationURL(request IdentityAuthorizationRequest) (string, error) {
	var selected *string
	if request.LoginHint != nil {
		selected = request.LoginHint
	} else if list := *p.personas; len(list) > 0 {
		id := list[0].ID
		selected = &id
	}
	if selected == nil {
		return "", errors.New("mock identity provider has no selectable persona")
	}
	target, err := url.Parse(request.RedirectURI)
	if err != nil {
		return "", err
	}
	// URLSearchParams appends after the parameters the URL already carries,
	// which is the order the mock's own redirect records.
	tail := url.Values{}
	tail.Set("code", *selected)
	tail.Set("state", request.State)
	query := tail.Encode()
	if target.RawQuery == "" {
		target.RawQuery = query
	} else {
		target.RawQuery += "&" + query
	}
	return target.String(), nil
}

// Exchange resolves a fixed persona code into a provider-neutral actor (DSH
// exchange, which rejects rather than throws in Go).
func (p *MockIdentityProvider) Exchange(request IdentityExchangeRequest) (IdentityActor, error) {
	var persona *MockIdentityPersona
	for i := range *p.personas {
		if (*p.personas)[i].ID == request.Code {
			persona = &(*p.personas)[i]
			break
		}
	}
	if persona == nil {
		return IdentityActor{}, errors.New("mock identity callback code is unknown")
	}
	tenant := "mock"
	if persona.TenantID != nil {
		tenant = *persona.TenantID
	}
	displayName := persona.ID
	if persona.DisplayName != nil {
		displayName = *persona.DisplayName
	}
	actor, ok := NormalizeActor(IdentityActor{
		IdentityTriple: IdentityTriple{ProviderID: p.id, TenantID: tenant, SubjectID: persona.ID},
		DisplayName:    displayName,
		AvatarURL:      persona.AvatarURL,
	}, "mock")
	if !ok {
		return IdentityActor{}, errors.New("mock identity persona id must not be empty")
	}
	return actor, nil
}

// Personas exposes the live persona list (DSH reads the same array the caller
// holds).
func (p *MockIdentityProvider) Personas() []MockIdentityPersona { return *p.personas }
