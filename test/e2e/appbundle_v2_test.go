package e2e

import (
	"encoding/base64"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/schema/bundle"
)

// bv2DSL：加密字段、附件字段、自引用与跨对象引用，用于验证 v2 导出包往返。
const bv2DSL = `apiVersion: paas.example.com/v1alpha1
kind: Application
metadata: {name: bvs, title: 往返来源}
spec:
  timezone: Asia/Shanghai
---
apiVersion: paas.example.com/v1alpha1
kind: Object
metadata: {name: customer, title: 客户}
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 名称}
      phone: {type: string, title: 手机, x-zeokeel-type: phone, x-zeokeel-sensitive: true, x-zeokeel-encrypted: true}
      parent: {type: string, format: uuid, title: 上级, x-zeokeel-ref: {object: customer}}
      doc:
        type: string
        format: uuid
        title: 合同
        x-zeokeel-type: file
        x-zeokeel-file: {accept: [text/plain]}
---
apiVersion: paas.example.com/v1alpha1
kind: Object
metadata: {name: visit, title: 拜访}
spec:
  titleField: title
  search: {fields: [title]}
  schema:
    type: object
    required: [title]
    properties:
      title: {type: string, title: 摘要}
      customer: {type: string, format: uuid, title: 客户, x-zeokeel-ref: {object: customer}}
`

// download 取得附件内容（file.get 的下载地址 + 下载令牌）。
func (e *env) download(sid, app, fileID string) string {
	e.t.Helper()
	g := e.callOK(sid, app+".file.get", map[string]any{"fileId": fileID})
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
	require.Equal(e.t, 200, resp.StatusCode, "%s", b)
	return string(b)
}

// 应用导出包 v2（第 15.2 节）往返：platform.app.export 生成 .zeokeel.tar.zst（DSL + 数据 + 附件），platform.app.import
// 以 fileId 导入后，建库完成即由 app.import_data 导入数据；CLI zeokeel app export / import 走同一实现。
// 导入的应用中记录 ID、字段值（含加密字段的明文、引用）与附件内容与来源一致。
func TestAppBundleV2RoundTrip(t *testing.T) {
	e := setup(t)
	admin := e.login("admin", adminPass)
	for _, k := range []string{"ratelimit.write_rps", "ratelimit.read_rps"} {
		e.confirm(admin, "platform.settings.update", map[string]any{"key": k, "value": 1000})
	}
	e.createApp(admin, "bvs", "往返来源", bv2DSL)
	e.waitCapability(admin, "bvs.customer.query", map[string]any{})

	docText := "合同正文：往返测试"
	up := e.callOK(admin, "bvs.file.upload", map[string]any{"object": "customer", "field": "doc", "name": "合同.txt",
		"size": len(docText), "mime": "text/plain", "contentBase64": base64.StdEncoding.EncodeToString([]byte(docText))})
	fileID := up["fileId"].(string)
	a := e.callOK(admin, "bvs.customer.create", map[string]any{"name": "总部", "phone": "13800000001", "doc": fileID})
	b := e.callOK(admin, "bvs.customer.create", map[string]any{"name": "分部", "phone": "13900000002", "parent": a["id"]})
	v := e.callOK(admin, "bvs.visit.create", map[string]any{"title": "首次拜访", "customer": b["id"]})

	exp := e.confirm(admin, "platform.app.export", map[string]any{"key": "bvs"})
	job := e.waitJob(admin, exp["jobId"].(string))
	require.Equal(t, "succeeded", job["status"], "%v", job)
	res := job["result"].(map[string]any)
	assert.Equal(t, bundle.FormatV2, res["format"])
	require.NotEmpty(t, res["fileId"])
	assert.NotEmpty(t, res["sha256"])
	assert.Contains(t, res["content"], bundle.Format, "content 为只含 DSL 的 v1 兼容包")

	verify := func(key string) {
		t.Helper()
		e.eventually(120*time.Second, "应用 "+key+" 变为 active", func() bool {
			_, out := e.call(admin, "platform.app.get", map[string]any{"key": key})
			return out["status"] == "active"
		})
		e.waitCapability(admin, key+".customer.query", map[string]any{})
		var jobID string
		e.eventually(30*time.Second, key+" 的数据导入任务", func() bool {
			jobs := items(t, e.callOK(admin, "platform.job.list", map[string]any{"app": key, "kind": "app.import_data"}))
			if len(jobs) > 0 {
				jobID, _ = jobs[0]["id"].(string)
			}
			return jobID != ""
		})
		var job map[string]any
		for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
			job = e.callOK(admin, "platform.job.get", map[string]any{"id": jobID})
			if s := job["status"]; s == "succeeded" || s == "failed" || s == "dead" || s == "cancelled" {
				break
			}
		}
		require.Equal(t, "succeeded", job["status"], "%v", job)
		for _, src := range []map[string]any{a, b} {
			got := e.callOK(admin, key+".customer.get", map[string]any{"id": src["id"]})
			want := e.callOK(admin, "bvs.customer.get", map[string]any{"id": src["id"]})
			for _, f := range []string{"id", "name", "phone", "parent", "doc", "createdAt", "createdBy", "ownerId"} {
				assert.Equal(t, want[f], got[f], "%s.customer.%s", key, f)
			}
		}
		gv := e.callOK(admin, key+".visit.get", map[string]any{"id": v["id"]})
		assert.Equal(t, b["id"], gv["customer"])
		assert.Equal(t, "13800000001", e.callOK(admin, key+".customer.get", map[string]any{"id": a["id"]})["phone"], "加密字段以新应用的密钥加密，读取为明文")
		assert.Equal(t, docText, e.download(admin, key, fileID), "附件内容一致")
		// 导入完成后为全部记录重建检索索引（app.search_reindex）：按导入的文本能检索到记录。
		e.eventually(60*time.Second, key+" 按导入的文本检索到记录", func() bool {
			code, out := e.call(admin, key+".search", map[string]any{"query": "首次拜访"})
			res, _ := out["results"].([]any)
			if code != 200 || len(res) != 1 {
				return false
			}
			r, _ := res[0].(map[string]any)
			return r["id"] == v["id"]
		})
	}

	// 能力：fileId 导入。
	e.confirm(admin, "platform.app.import", map[string]any{"key": "bvd", "name": "往返副本", "fileId": res["fileId"]})
	verify("bvd")

	// CLI：zeokeel app export / import（任务由运行中的 serve 执行）。
	pkg := filepath.Join(e.dir, "bvs.zeokeel.tar.zst")
	out, err := exec.Command(e.bin, "app", "export", "bvs", "--config", e.cfg, "--out", pkg).CombinedOutput()
	require.NoError(t, err, string(out))
	raw, err := os.ReadFile(pkg)
	require.NoError(t, err)
	assert.True(t, bundle.IsV2(raw))
	// --admin：该用户成为新应用的管理员（建库任务以其身份执行）。
	out, err = exec.Command(e.bin, "app", "import", pkg, "--key", "bvc", "--admin", "admin", "--config", e.cfg).CombinedOutput()
	require.NoError(t, err, string(out))
	verify("bvc")
}
