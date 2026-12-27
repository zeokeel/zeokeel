package platform

import (
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func TestDepartmentLifecycleAndClosure(t *testing.T) {
	e := newTestEnv(t)
	root := e.mustInvoke(t, e.admin, "platform.department.create", map[string]any{"name": uniq("总部"), "code": "HQ"})
	rootID := root["id"].(string)
	if root["status"] != "active" || root["parentId"] != nil {
		t.Fatalf("create root: %v", root)
	}
	a := e.mustInvoke(t, e.admin, "platform.department.create", map[string]any{"name": uniq("销售"), "parentId": rootID, "sort": 2})
	b := e.mustInvoke(t, e.admin, "platform.department.create", map[string]any{"name": uniq("华东"), "parentId": a["id"]})
	if n := e.count(t, `SELECT count(*) FROM platform.department_closure WHERE ancestor_id = $1 AND descendant_id = $2 AND depth = 2`, rootID, b["id"]); n != 1 {
		t.Fatal("闭包缺少 root→b")
	}
	// 环：把 a 移到其下级 b 下
	_, err := e.invoke(t, e.admin, "platform.department.move", map[string]any{"id": a["id"], "parentId": b["id"]})
	wantCode(t, err, contract.CodeValidationFailed)
	// 把 a（含 b）移为根
	moved := e.mustInvoke(t, e.admin, "platform.department.move", map[string]any{"id": a["id"], "parentId": nil})
	if moved["parentId"] != nil {
		t.Fatalf("move: %v", moved)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.department_closure WHERE ancestor_id = $1 AND descendant_id IN ($2, $3)`, rootID, a["id"], b["id"]); n != 0 {
		t.Fatal("移动后旧祖先路径应删除")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.department_closure WHERE ancestor_id = $1 AND descendant_id = $2 AND depth = 1`, a["id"], b["id"]); n != 1 {
		t.Fatal("子树内部路径应保留")
	}
	// update：清空 code、设置负责人
	leader := e.seedUser(t, uniq("leader"))
	up := e.mustInvoke(t, e.admin, "platform.department.update", map[string]any{"id": rootID, "name": "集团总部", "code": nil, "leaderId": leader.String()})
	if up["name"] != "集团总部" || up["code"] != nil || up["leaderId"] != leader.String() {
		t.Fatalf("update: %v", up)
	}
	_, err = e.invoke(t, e.admin, "platform.department.update", map[string]any{"id": rootID, "leaderId": uuid.NewString()})
	wantCode(t, err, contract.CodeValidationFailed)
	// archive：有 active 下级时拒绝
	_, err = e.invoke(t, e.admin, "platform.department.archive", map[string]any{"id": a["id"]})
	wantCode(t, err, contract.CodeValidationFailed)
	if r := e.mustInvoke(t, e.admin, "platform.department.archive", map[string]any{"id": b["id"]}); r["status"] != "archived" {
		t.Fatalf("archive: %v", r)
	}
	// 不能在已归档部门下新建
	_, err = e.invoke(t, e.admin, "platform.department.create", map[string]any{"name": "x", "parentId": b["id"]})
	wantCode(t, err, contract.CodeValidationFailed)
	_, err = e.invoke(t, e.admin, "platform.department.move", map[string]any{"id": uuid.NewString(), "parentId": nil})
	wantCode(t, err, contract.CodeNotFound)
}

func TestOrgTreeAndSearch(t *testing.T) {
	e := newTestEnv(t)
	root := e.seedDept(t, uniq("树根"), nil)
	// 名称每次唯一：共享部署中上次运行的同名用户、部门不影响搜索结果（-count>1）
	childName, ouyang := uniq("树枝"), uniq("欧阳锋")
	child := e.seedDept(t, childName, &root)
	u := e.seedUser(t, uniq("orgu"))
	e.exec(t, `UPDATE platform.users SET display_name = $3, email = $2, phone = '123' WHERE id = $1`, u, uniq("oy")+"@example.com", ouyang)
	e.exec(t, `INSERT INTO platform.user_department (user_id, dept_id, is_primary, title) VALUES ($1, $2, true, '主管')`, u, child)
	plain := principal(e.seedUser(t, uniq("plain"))) // 已登录普通用户即可

	tree := e.mustInvoke(t, plain, "platform.org.tree", map[string]any{"rootId": root.String(), "includeMembers": true})
	depts := tree["departments"].([]any)
	if len(depts) != 2 {
		t.Fatalf("tree: %v", tree)
	}
	var childNode map[string]any
	for _, d := range depts {
		if d.(map[string]any)["id"] == child.String() {
			childNode = d.(map[string]any)
		}
	}
	if childNode == nil || childNode["parentId"] != root.String() || childNode["depth"] != float64(1) {
		t.Fatalf("child node: %v", childNode)
	}
	members := childNode["members"].([]any)
	m := members[0].(map[string]any)
	if m["displayName"] != ouyang || m["title"] != "主管" {
		t.Fatalf("members: %v", members)
	}
	if _, ok := m["email"]; ok {
		t.Fatal("org.tree 不得返回 email")
	}

	res := e.mustInvoke(t, plain, "platform.org.search", map[string]any{"query": ouyang})
	users := res["users"].([]any)
	if len(users) != 1 {
		t.Fatalf("search: %v", res)
	}
	su := users[0].(map[string]any)
	if _, ok := su["phone"]; ok {
		t.Fatal("org.search 不得返回 phone")
	}
	if d := su["departments"].([]any); len(d) != 1 || d[0].(map[string]any)["title"] != "主管" {
		t.Fatalf("search departments: %v", su)
	}
	res = e.mustInvoke(t, plain, "platform.org.search", map[string]any{"query": childName})
	if len(res["departments"].([]any)) != 1 {
		t.Fatalf("部门搜索: %v", res)
	}
	// 未输入关键词（规格第 12.2 节，issue #3）：按姓名列在职人员前 limit 位，不含服务账号
	res = e.mustInvoke(t, plain, "platform.org.search", map[string]any{"query": "", "limit": 50})
	all := res["users"].([]any)
	if len(all) == 0 || len(all) > 50 {
		t.Fatalf("空关键词应列出在职人员: %v", res)
	}
	for i, x := range all {
		name := x.(map[string]any)["displayName"].(string)
		if name == "系统" {
			t.Fatal("空关键词不应列出服务账号")
		}
		if i > 0 && all[i-1].(map[string]any)["displayName"].(string) > name {
			t.Fatalf("应按姓名排序: %v", all)
		}
	}
	if res = e.mustInvoke(t, plain, "platform.org.search", map[string]any{}); len(res["users"].([]any)) == 0 {
		t.Fatalf("不带 query 时同空关键词: %v", res)
	}
	// 停用用户不出现在搜索中
	e.exec(t, `UPDATE platform.users SET status = 'disabled' WHERE id = $1`, u)
	res = e.mustInvoke(t, plain, "platform.org.search", map[string]any{"query": ouyang})
	if len(res["users"].([]any)) != 0 {
		t.Fatal("停用用户不应出现")
	}
}
