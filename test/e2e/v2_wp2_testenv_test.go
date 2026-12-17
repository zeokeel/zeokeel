package e2e

// WP2 验收（第 6.20.3–6.20.4 节、第 10.11 节）：同一能力 ID 在两个环境中互相看不到对方的读写；
// ZeoKeel-Act-As 只对测试环境的应用管理员有效，按该角色裁剪查询结果；附件不能跨环境下载。
// （流程拦截、跨应用调用与审批改派在 internal/workflow 的集成测试中覆盖。）

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func wp2DSL(appID string) string {
	return fmt.Sprintf(`apiVersion: paas.example.com/v1
kind: Application
metadata: {name: iso2, id: %s, title: 隔离二}
spec:
  timezone: Asia/Shanghai
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: ticket, title: 工单}
spec:
  titleField: subject
  search: {fields: [subject]}
  schema:
    type: object
    required: [subject]
    properties:
      subject: {type: string, title: 主题}
      note: {type: string, title: 备注}
      doc:
        type: string
        format: uuid
        title: 附件
        x-zeokeel-type: file
        x-zeokeel-file: {accept: [text/plain]}
---
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: reader, title: 只读}
spec:
  permissions:
    - objects: [ticket]
      actions: [read]
      rows:
        - scope: all
      fields:
        deny: [note]
`, appID)
}

// downloadStatus 以 file.get 的下载地址与令牌下载附件，返回状态码与内容。
func (e *env) downloadStatus(g map[string]any) (int, string) {
	e.t.Helper()
	u, _ := g["downloadUrl"].(string)
	if strings.HasPrefix(u, "/") {
		u = e.base + u
	}
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("Authorization", "Download "+g["downloadToken"].(string))
	resp, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestV2WP2TestEnvRuntime(t *testing.T) {
	e := setupV2(t, v2Options{})
	e.needInput(t, e.admin, "WP5", "", "platform.app.create", "stage")
	const app = "iso2"
	e.createDraftApp(e.admin, app, "隔离二", "", "")
	src := wp2DSL(appResourceID(t, e.callOK(e.admin, app+".dsl.get", map[string]any{})))
	saved := e.callOK(e.admin, app+".dsl.draft.save", map[string]any{"source": src})
	require.Equal(t, true, saved["valid"], "%v", saved["diagnostics"])
	e.publishDraft(e.admin, app)
	e.waitTestEnv(e.admin, app, "就绪", testEnvReady)
	e.waitCapability(e.admin, app+".ticket.query", map[string]any{})

	t.Run("同一能力 ID 两个环境互不可见", func(t *testing.T) {
		e.callOK(e.admin, app+".ticket.create", map[string]any{"subject": "正式"})
		e.callTestOK(e.admin, app+".ticket.create", map[string]any{"subject": "测试", "note": "内部备注"}, "")
		prod := items(t, e.callOK(e.admin, app+".ticket.query", map[string]any{}))
		test := items(t, e.callTestOK(e.admin, app+".ticket.query", map[string]any{}, ""))
		require.Len(t, prod, 1)
		require.Len(t, test, 1)
		assert.Equal(t, "正式", prod[0]["subject"])
		assert.Equal(t, "测试", test[0]["subject"])
		// 按 ID 跨环境读取：不存在
		code, _ := e.callTest(e.admin, app+".ticket.get", map[string]any{"id": prod[0]["id"]}, "")
		assert.Equal(t, http.StatusNotFound, code)
		code, _ = e.call(e.admin, app+".ticket.get", map[string]any{"id": test[0]["id"]})
		assert.Equal(t, http.StatusNotFound, code)
	})

	t.Run("全文检索按环境隔离", func(t *testing.T) {
		e.callTestOK(e.admin, app+".ticket.create", map[string]any{"subject": "孔雀蓝专属关键词"}, "")
		e.eventually(60*time.Second, "测试环境检索到新记录", func() bool {
			code, out := e.callTest(e.admin, app+".search", map[string]any{"query": "孔雀蓝"}, "")
			return code == 200 && len(asSlice(out["results"])) == 1
		})
		out := e.callOK(e.admin, app+".search", map[string]any{"query": "孔雀蓝"})
		assert.Empty(t, asSlice(out["results"]), "正式版检索不到测试环境的记录")
	})

	t.Run("以角色视角试用", func(t *testing.T) {
		full := items(t, e.callTestOK(e.admin, app+".ticket.query", map[string]any{}, ""))
		require.NotEmpty(t, full)
		assert.Equal(t, "内部备注", full[0]["note"])
		asReader := items(t, e.callTestOK(e.admin, app+".ticket.query", map[string]any{}, "reader"))
		require.Len(t, asReader, len(full))
		assert.NotContains(t, asReader[0], "note", "按 reader 角色裁剪字段")
		// 以 reader 视角不能写
		code, out := e.callTest(e.admin, app+".ticket.create", map[string]any{"subject": "x"}, "reader")
		assert.Equal(t, http.StatusForbidden, code, "%v", out)
		// 正式版带 ZeoKeel-Act-As → forbidden
		code, out = e.callH(e.admin, app+".ticket.query", map[string]any{}, map[string]string{headerActAs: "reader"})
		assert.Equal(t, http.StatusForbidden, code, "%v", out)
		// 非应用管理员 → forbidden
		_, user := e.makeEndUser("wp2user")
		code, out = e.callTest(user, app+".ticket.query", map[string]any{}, "reader")
		assert.Equal(t, http.StatusForbidden, code, "%v", out)
	})

	t.Run("附件不能跨环境下载", func(t *testing.T) {
		text := "测试版附件"
		up := e.callTestOK(e.admin, app+".file.upload", map[string]any{"object": "ticket", "field": "doc", "name": "a.txt",
			"size": len(text), "mime": "text/plain", "contentBase64": base64.StdEncoding.EncodeToString([]byte(text))}, "")
		fileID := up["fileId"].(string)
		e.callTestOK(e.admin, app+".ticket.create", map[string]any{"subject": "带附件", "doc": fileID}, "")
		g := e.callTestOK(e.admin, app+".file.get", map[string]any{"fileId": fileID}, "")
		code, body := e.downloadStatus(g)
		require.Equal(t, 200, code, body)
		assert.Equal(t, text, body)
		code, _ = e.call(e.admin, app+".file.get", map[string]any{"fileId": fileID})
		assert.Equal(t, http.StatusNotFound, code, "正式版看不到测试环境的附件")
		// 测试环境的下载地址换到正式版路径：不存在
		u := strings.Replace(g["downloadUrl"].(string), "/"+app+"@test/", "/"+app+"/", 1)
		g2 := map[string]any{"downloadUrl": u, "downloadToken": g["downloadToken"]}
		code, _ = e.downloadStatus(g2)
		assert.Equal(t, http.StatusNotFound, code)
	})
}
