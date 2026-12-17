package e2e

// 跨应用引用 x-zeokeel-ref.app（第 5.5.3 节，P1）：发布校验目标存在；uuid 列无 FK、写入不检查目标记录；
// expand 通过目标应用的 get 能力以当前用户身份取数，无权读取时为 null。

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const xhrDSL = `apiVersion: paas.example.com/v1alpha1
kind: Application
metadata: {name: xhr, title: 人事}
spec:
  timezone: Asia/Shanghai
---
apiVersion: paas.example.com/v1alpha1
kind: Object
metadata: {name: employee, title: 员工}
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 姓名}
---
apiVersion: paas.example.com/v1alpha1
kind: Role
metadata: {name: viewer, title: 查看}
spec:
  permissions:
    - objects: [employee]
      actions: [read]
      rows:
        - scope: all
`

const xcrmDSL = `apiVersion: paas.example.com/v1alpha1
kind: Application
metadata: {name: xcrm, title: 客户}
spec:
  timezone: Asia/Shanghai
---
apiVersion: paas.example.com/v1alpha1
kind: Object
metadata: {name: deal, title: 交易}
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 名称}
      contact: {type: string, format: uuid, title: 对接人, x-zeokeel-ref: {app: xhr, object: employee}}
---
apiVersion: paas.example.com/v1alpha1
kind: Role
metadata: {name: sales, title: 销售}
spec:
  permissions:
    - objects: [deal]
      actions: [read, create, update]
      rows:
        - scope: all
`

func TestCrossAppRef(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.login("admin", adminPass)
	for _, k := range []string{"ratelimit.write_rps", "ratelimit.read_rps"} {
		e.confirm(admin, "platform.settings.update", map[string]any{"key": k, "value": 1000})
	}
	e.createApp(admin, "xhr", "人事", xhrDSL)
	e.waitCapability(admin, "xhr.employee.query", map[string]any{})

	// 发布校验：目标对象不存在时草稿无效。
	e.confirm(admin, "platform.app.create", map[string]any{"key": "xcrm", "name": "客户"})
	e.eventually(60*time.Second, "应用 xcrm 变为 active", func() bool {
		_, out := e.call(admin, "platform.app.get", map[string]any{"key": "xcrm"})
		return out["status"] == "active"
	})
	e.waitCapability(admin, "xcrm.dsl.get", map[string]any{})
	appID := ""
	for _, r := range e.callOK(admin, "xcrm.dsl.get", map[string]any{})["content"].(map[string]any)["resources"].([]any) {
		if r := r.(map[string]any); r["kind"] == "Application" {
			appID = r["metadata"].(map[string]any)["id"].(string)
		}
	}
	src := strings.Replace(xcrmDSL, "metadata: {name: xcrm, title: 客户}", "metadata: {name: xcrm, id: "+appID+", title: 客户}", 1)
	bad := e.callOK(admin, "xcrm.dsl.draft.save", map[string]any{"source": strings.Replace(src, "object: employee}", "object: nope}", 1)})
	require.Equal(t, false, bad["valid"], "%v", bad)
	assert.Contains(t, fmt.Sprint(bad["diagnostics"]), "nope")
	e.publishDSL(admin, "xcrm", src)
	e.waitCapability(admin, "xcrm.deal.query", map[string]any{})

	// 物理模型：uuid 列，无 FK。
	conn, err := pgx.Connect(ctx, e.super)
	require.NoError(t, err)
	defer conn.Close(ctx)
	var typ string
	require.NoError(t, conn.QueryRow(ctx, `SELECT data_type FROM information_schema.columns WHERE table_schema = 'app_xcrm' AND table_name = 'deal' AND column_name = 'contact'`).Scan(&typ))
	assert.Equal(t, "uuid", typ)
	var fks int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM pg_constraint WHERE contype = 'f' AND conrelid = 'app_xcrm.deal'::regclass`).Scan(&fks))
	assert.Zero(t, fks)

	emp := e.callOK(admin, "xhr.employee.create", map[string]any{"name": "张三"})["id"].(string)
	deal := e.callOK(admin, "xcrm.deal.create", map[string]any{"name": "大单", "contact": emp})["id"].(string)
	// 写入时不检查目标记录是否存在。
	ghost := "01900000-0000-7000-8000-00000000dead"
	orphan := e.callOK(admin, "xcrm.deal.create", map[string]any{"name": "孤单", "contact": ghost})["id"].(string)

	t.Run("expand 按当前用户读取目标应用", func(t *testing.T) {
		got := e.callOK(admin, "xcrm.deal.get", map[string]any{"id": deal, "expand": []string{"contact"}})
		assert.Equal(t, map[string]any{"id": emp, "title": "张三"}, got["contact"])
		rows := items(t, e.callOK(admin, "xcrm.deal.query", map[string]any{"expand": []string{"contact"}, "sort": []any{map[string]any{"field": "created_at", "dir": "asc"}}}))
		require.Len(t, rows, 2)
		assert.Equal(t, map[string]any{"id": emp, "title": "张三"}, rows[0]["contact"])
		assert.Nil(t, rows[1]["contact"], "目标记录不存在时为 null")
		_, has := rows[1]["contact"]
		assert.True(t, has)
		// 不 expand 时为目标 ID。
		assert.Equal(t, ghost, e.callOK(admin, "xcrm.deal.get", map[string]any{"id": orphan})["contact"])
	})

	t.Run("无目标应用权限时展开为 null", func(t *testing.T) {
		uid := e.createUser(admin, "xsales", "销售甲", "Sales-pass-123", "")
		e.bindRole(admin, "xcrm", "sales", uid)
		sales := e.login("xsales", "Sales-pass-123")
		var got map[string]any
		e.eventually(30*time.Second, "sales 角色生效", func() bool {
			code, out := e.call(sales, "xcrm.deal.get", map[string]any{"id": deal, "expand": []string{"contact"}})
			got = out
			return code == 200
		})
		v, has := got["contact"]
		assert.True(t, has)
		assert.Nil(t, v, "无 xhr 读权限：%v", got)
		code, _ := e.call(sales, "xhr.employee.get", map[string]any{"id": emp})
		assert.Equal(t, 403, code)

		// 绑定目标应用的角色后可以展开。
		e.bindRole(admin, "xhr", "viewer", uid)
		e.eventually(30*time.Second, "xhr 读权限生效", func() bool {
			_, out := e.call(sales, "xcrm.deal.get", map[string]any{"id": deal, "expand": []string{"contact"}})
			c, _ := out["contact"].(map[string]any)
			return c != nil && c["title"] == "张三"
		})
	})

	t.Run("按目标字段过滤被拒绝", func(t *testing.T) {
		code, out := e.call(admin, "xcrm.deal.query", map[string]any{"filter": map[string]any{"field": "contact.name", "op": "eq", "value": "张三"}})
		assert.Equal(t, 400, code, "%v", out)
	})
}
