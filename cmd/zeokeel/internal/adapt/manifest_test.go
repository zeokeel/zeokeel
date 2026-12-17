package adapt

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/uimanifest"
)

var _ uimanifest.Permissions = (*ManifestPerms)(nil)

func newManifestPerms(t *testing.T) *ManifestPerms {
	t.Helper()
	d := newDecider(t)
	return &ManifestPerms{Policies: d.Policies, Subjects: d.Subjects}
}

func TestManifestPermsSales(t *testing.T) {
	m := newManifestPerms(t)
	v, err := m.Viewer(context.Background(), fixtureKey, &contract.Principal{UserID: userSales})
	require.NoError(t, err)
	assert.Equal(t, []string{salesRole}, v.RoleIDs)
	assert.Equal(t, uimanifest.User{ID: userSales.String(), Roles: []string{"sales"}, Departments: []string{deptA}, PrimaryDepartment: deptA}, v.User)
	assert.True(t, v.Perms.Readable("customer"))
	assert.True(t, v.Perms.Readable("opportunity"))
	assert.False(t, v.Perms.Readable("nope"))
	for f, want := range map[string]uimanifest.Access{
		"customer.name":      uimanifest.AccessRead, // 只授予 read
		"opportunity.name":   uimanifest.AccessWrite,
		"opportunity.amount": uimanifest.AccessRead, // fields.readOnly
		"opportunity.secret": uimanifest.AccessNone, // fields.deny
	} {
		obj, field, _ := strings.Cut(f, ".")
		assert.Equal(t, want, v.Perms.FieldAccess(obj, field), f)
	}
}

func TestManifestPermsAdminAndSystem(t *testing.T) {
	m := newManifestPerms(t)
	v, err := m.Viewer(context.Background(), fixtureKey, &contract.Principal{UserID: userAdmin})
	require.NoError(t, err)
	assert.Equal(t, []string{"admin"}, v.User.Roles)
	assert.Equal(t, uimanifest.AccessWrite, v.Perms.FieldAccess("opportunity", "secret"))

	v, err = m.Viewer(context.Background(), fixtureKey, &contract.Principal{UserID: contract.SystemUserID})
	require.NoError(t, err)
	assert.Equal(t, []string{authz.AdminRoleID}, v.RoleIDs)
	assert.True(t, v.Perms.Readable("opportunity"))
}

func TestManifestPermsStaleRoleNamesSkipped(t *testing.T) {
	m := newManifestPerms(t)
	v, err := m.Viewer(context.Background(), fixtureKey, &contract.Principal{UserID: userBoth})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"sales", "manager"}, v.User.Roles, "已删除的角色不出现在 user.roles 中")
}

func TestManifestPermsErrors(t *testing.T) {
	m := newManifestPerms(t)
	_, err := m.Viewer(context.Background(), fixtureKey, &contract.Principal{UserID: userNone})
	assert.Equal(t, contract.CodeForbidden, contract.AsError(err).Code, "没有任何有效角色")
	_, err = m.Viewer(context.Background(), "other", &contract.Principal{UserID: userSales})
	assert.Equal(t, contract.CodeUnavailable, contract.AsError(err).Code, "应用快照未加载")
	_, err = m.Viewer(context.Background(), fixtureKey, nil)
	assert.Equal(t, contract.CodeForbidden, contract.AsError(err).Code)
}

// 第 6.20.3 节：测试环境的 manifest 按测试环境的权限快照与有效角色生成（应用引用 "<key>@test"）。
func TestManifestPermsTestEnv(t *testing.T) {
	var asked []string
	base := newManifestPerms(t)
	m := &ManifestPerms{Policies: func(app string) (*authz.Policy, bool) {
		asked = append(asked, app)
		return base.Policies(fixtureKey)
	}, Subjects: base.Subjects}
	_, _ = m.Viewer(context.Background(), fixtureKey, &contract.Principal{UserID: userAdmin, Env: contract.EnvTest})
	assert.Equal(t, []string{fixtureKey + "@test"}, asked, "测试环境取 <key>@test 的权限快照")
	asked = nil
	_, err := m.Viewer(context.Background(), fixtureKey, &contract.Principal{UserID: userAdmin})
	require.NoError(t, err)
	assert.Equal(t, []string{fixtureKey}, asked)
}

// TestManifestPermsActions：动作授权与 registry 第 ⑤ 步一致（ADR-050）。
func TestManifestPermsActions(t *testing.T) {
	m := newManifestPerms(t)
	v, err := m.Viewer(context.Background(), fixtureKey, &contract.Principal{UserID: userSales})
	require.NoError(t, err)
	assert.False(t, v.Perms.ActionAllowed("opportunity", "recalc"), "销售没有 recalc")
	assert.True(t, v.Perms.ActionAllowed("", "sync_all"), "appActions 授予 sync_all")
	assert.False(t, v.Perms.ActionAllowed("", "nope"))
	assert.False(t, v.Perms.ActionAllowed("opportunity", "nope"))

	v, err = m.Viewer(context.Background(), fixtureKey, &contract.Principal{UserID: userAdmin})
	require.NoError(t, err)
	assert.True(t, v.Perms.ActionAllowed("opportunity", "recalc"))
	assert.True(t, v.Perms.ActionAllowed("", "sync_all"))
}

// TestManifestPermsVerbs：对象级动词授权（组成明细可编辑、转换按钮的目标 create，ADR-060 / 066）。
func TestManifestPermsVerbs(t *testing.T) {
	m := newManifestPerms(t)
	v, err := m.Viewer(context.Background(), fixtureKey, &contract.Principal{UserID: userSales})
	require.NoError(t, err)
	assert.True(t, v.Perms.VerbAllowed("customer", "read"))
	assert.False(t, v.Perms.VerbAllowed("customer", "update"), "销售对客户只有 read")
	assert.False(t, v.Perms.VerbAllowed("customer", "create"))
	assert.False(t, v.Perms.VerbAllowed("nope", "read"))

	v, err = m.Viewer(context.Background(), fixtureKey, &contract.Principal{UserID: userAdmin})
	require.NoError(t, err)
	assert.True(t, v.Perms.VerbAllowed("customer", "update"))
	assert.True(t, v.Perms.VerbAllowed("customer", "create"))
}
