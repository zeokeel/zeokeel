package main

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/auth"
	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/oauth"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/store"
)

// oauthConsent 是 *oauth.Server 的授权请求方法。
type oauthConsent interface {
	ConsentRequest(ctx context.Context, p *contract.Principal, id string) (*oauth.ConsentView, error)
	DecideConsent(ctx context.Context, p *contract.Principal, id string, approve bool) (string, error)
}

// platformConsent 把 oauth.Server 适配为 platform.ConsentBackend（注入边 platform → oauth）。
// oauth 在挂载路由时才构造，晚于 platform，因此在调用时取得。
type platformConsent struct{ get func() oauthConsent }

func (c platformConsent) backend() (oauthConsent, error) {
	if b := c.get(); b != nil {
		return b, nil
	}
	return nil, contract.Errorf(contract.CodeUnavailable, "授权服务尚未就绪")
}

func (c platformConsent) ConsentRequest(ctx context.Context, p *contract.Principal, id string) (*platform.ConsentView, error) {
	b, err := c.backend()
	if err != nil {
		return nil, err
	}
	v, err := b.ConsentRequest(ctx, p, id)
	if err != nil || v == nil {
		return nil, err
	}
	out := platform.ConsentView(*v)
	return &out, nil
}

func (c platformConsent) DecideConsent(ctx context.Context, p *contract.Principal, id string, approve bool) (string, error) {
	b, err := c.backend()
	if err != nil {
		return "", err
	}
	return b.DecideConsent(ctx, p, id, approve)
}

// authRevoker 把 auth / oauth 的吊销函数适配为 platform.AuthRevoker（在调用方事务中执行）。
type authRevoker struct{}

func (authRevoker) RevokeUserSessions(ctx context.Context, db store.DBTX, userID string) error {
	return auth.RevokeUserSessions(ctx, db, userID)
}

func (authRevoker) RevokeUserGrants(ctx context.Context, db store.DBTX, userID string, now time.Time) error {
	return oauth.RevokeUserGrants(ctx, db, userID, now)
}

func (authRevoker) RevokeConsent(ctx context.Context, db store.DBTX, userID, clientID, resource string, now time.Time) error {
	return oauth.RevokeConsent(ctx, db, userID, clientID, resource, now)
}

func (authRevoker) RevokeClient(ctx context.Context, db store.DBTX, clientID string, now time.Time) error {
	return oauth.RevokeClient(ctx, db, clientID, now)
}

// subjectSource 是 *authz.Subjects。
type subjectSource interface {
	Subject(ctx context.Context, app string, user uuid.UUID) (authz.Subject, error)
}

// appRoles 把 authz.Subjects 适配为 platform.AppRoles（错误原样包装，保留 PG 错误）。
type appRoles struct{ s subjectSource }

func (a appRoles) AppRoleIDs(ctx context.Context, app string, user uuid.UUID) ([]string, error) {
	sub, err := a.s.Subject(ctx, app, user)
	if err != nil {
		return nil, fmt.Errorf("读取用户在应用 %s 中的角色: %w", app, err)
	}
	return sub.RoleIDs, nil
}
