package platform

import (
	"encoding/json"
	"testing"
)

// ADR-076、070：组织同步配置的 handoverTo 与 managerFrom。
func TestNormalizeSyncHandoverManagerFrom(t *testing.T) {
	ok := []struct{ kind, raw string }{
		{IdPKindLDAP, `{"provider":"ldap","enabled":true,"handoverTo":"manager","managerFrom":"deptLeader"}`},
		{IdPKindLDAP, `{"provider":"ldap","enabled":true,"handoverTo":"none","managerFrom":"explicit"}`},
		{IdPKindOIDC, `{"provider":"wecom","enabled":true,"corpId":"ww1","handoverTo":"manager"}`},
	}
	for _, c := range ok {
		if _, err := normalizeSync(c.kind, json.RawMessage(c.raw)); err != nil {
			t.Errorf("%s: %v", c.raw, err)
		}
	}
	bad := []struct{ kind, raw string }{
		{IdPKindLDAP, `{"provider":"ldap","enabled":true,"handoverTo":"boss"}`},
		{IdPKindLDAP, `{"provider":"ldap","enabled":true,"managerFrom":"hr"}`},
	}
	for _, c := range bad {
		if _, err := normalizeSync(c.kind, json.RawMessage(c.raw)); err == nil {
			t.Errorf("%s 应拒绝", c.raw)
		}
	}
}

// ADR-078：LDAP IdP 配置中的组织同步映射字段。
func TestNormalizeLDAPSyncFields(t *testing.T) {
	base := `"url":"ldaps://ldap.example.com","baseDn":"dc=x"`
	ok := []string{
		`{` + base + `,"departmentFrom":"group","groupFilter":"(objectClass=group)","pageSize":200,"positionMap":{"总监":"DIRECTOR"},` +
			`"attributes":{"manager":"manager","title":"title","department":"dept","leader":"managedBy","disabled":"employeeLeft"}}`,
		`{` + base + `,"syncUserFilter":"(&(objectCategory=person)(objectClass=user))","departmentFrom":"attribute"}`,
	}
	for _, raw := range ok {
		if _, err := normalizeIdPConfig(IdPKindLDAP, json.RawMessage(raw)); err != nil {
			t.Errorf("%s: %v", raw, err)
		}
	}
	bad := []string{
		`{` + base + `,"departmentFrom":"tree"}`,
		`{` + base + `,"syncUserFilter":"(uid={username})"}`,
		`{` + base + `,"pageSize":5000}`,
		`{` + base + `,"attributes":{"unknown":"x"}}`,
	}
	for _, raw := range bad {
		if _, err := normalizeIdPConfig(IdPKindLDAP, json.RawMessage(raw)); err == nil {
			t.Errorf("%s 应拒绝", raw)
		}
	}
}
