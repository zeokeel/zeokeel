package main

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/oauth"
	"github.com/zeokeel/zeokeel/internal/platform"
)

type fakeOAuthConsent struct{ approved bool }

func (f *fakeOAuthConsent) ConsentRequest(_ context.Context, _ *contract.Principal, id string) (*oauth.ConsentView, error) {
	return &oauth.ConsentView{ID: id, ClientID: "c", ClientName: "客户端", Scopes: []string{"app:crm:read"},
		ExpiresAt: time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)}, nil
}

func (f *fakeOAuthConsent) DecideConsent(_ context.Context, _ *contract.Principal, _ string, approve bool) (string, error) {
	f.approved = approve
	return "https://client/cb?code=x", nil
}

func TestPlatformConsentAdapter(t *testing.T) {
	var backend oauthConsent
	var c platform.ConsentBackend = platformConsent{func() oauthConsent { return backend }}
	_, err := c.ConsentRequest(context.Background(), nil, "r1")
	assert.Equal(t, contract.CodeUnavailable, contract.AsError(err).Code, "oauth 尚未装配")

	f := &fakeOAuthConsent{}
	backend = f
	v, err := c.ConsentRequest(context.Background(), nil, "r1")
	require.NoError(t, err)
	assert.Equal(t, "r1", v.ID)
	assert.Equal(t, []string{"app:crm:read"}, v.Scopes)
	u, err := c.DecideConsent(context.Background(), nil, "r1", true)
	require.NoError(t, err)
	assert.Equal(t, "https://client/cb?code=x", u)
	assert.True(t, f.approved)
}

func TestAuthRevokerAdapter(t *testing.T) {
	var _ platform.AuthRevoker = authRevoker{}
}

type fakeSubjectSource struct{ err error }

func (f fakeSubjectSource) Subject(_ context.Context, _ string, u uuid.UUID) (authz.Subject, error) {
	return authz.Subject{UserID: u.String(), RoleIDs: []string{"rol_a"}}, f.err
}

func TestAppRolesAdapter(t *testing.T) {
	var r platform.AppRoles = appRoles{fakeSubjectSource{}}
	ids, err := r.AppRoleIDs(context.Background(), "crm", uuid.New())
	require.NoError(t, err)
	assert.Equal(t, []string{"rol_a"}, ids)

	pgErr := &pgconn.PgError{Code: "42P01"}
	_, err = appRoles{fakeSubjectSource{err: fmt.Errorf("读取: %w", pgErr)}}.AppRoleIDs(context.Background(), "crm", uuid.New())
	var got *pgconn.PgError
	assert.True(t, errors.As(err, &got), "保留原始 PG 错误")
}
