package e2e

import (
	"regexp"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// waitJob 等待平台任务结束，返回 platform.job.get 的输出。
func (e *env) waitJob(sid, id string) map[string]any {
	e.t.Helper()
	var job map[string]any
	e.eventually(120*time.Second, "任务 "+id+" 结束", func() bool {
		job = e.callOK(sid, "platform.job.get", map[string]any{"id": id})
		s, _ := job["status"].(string)
		return s == "succeeded" || s == "failed" || s == "dead" || s == "cancelled"
	})
	return job
}

var stableObjID = regexp.MustCompile(`obj_[0-9A-Z]{26}`)

func objectIDs(src string) []string {
	ids := stableObjID.FindAllString(src, -1)
	sort.Strings(ids)
	return ids
}

// 导出→导入往返（platform.app.export / import，第 10.13 节）：导入的应用发布同一份 DSL（对象与稳定 ID 相同，
// 应用 key 改为新 key）；content 与 fileId 两种方式都可导入。
func TestAppExportImportRoundTrip(t *testing.T) {
	e := setup(t)
	admin := e.login("admin", adminPass)
	for _, k := range []string{"ratelimit.write_rps", "ratelimit.read_rps"} {
		e.confirm(admin, "platform.settings.update", map[string]any{"key": k, "value": 1000})
	}
	e.createFromTemplate(admin, "src", "来源", "crm", "src.customer.query")
	srcDSL := e.callOK(admin, "src.dsl.get", map[string]any{})["source"].(string)

	exp := e.confirm(admin, "platform.app.export", map[string]any{"key": "src"})
	jobID, _ := exp["jobId"].(string)
	require.NotEmpty(t, jobID, "%v", exp)
	job := e.waitJob(admin, jobID)
	require.Equal(t, "succeeded", job["status"], "%v", job)
	res, _ := job["result"].(map[string]any)
	content, _ := res["content"].(string)
	fileID, _ := res["fileId"].(string)
	require.NotEmpty(t, content, "%v", res)
	assert.Equal(t, "zeokeel.app-bundle/v2", res["format"], "fileId 为 v2 导出包（appbundle_v2_test.go）")
	assert.Contains(t, content, `"format": "zeokeel.app-bundle/v1"`, "content 为只含 DSL 的 v1 兼容包")

	check := func(key string) {
		e.eventually(120*time.Second, "应用 "+key+" 变为 active", func() bool {
			_, out := e.call(admin, "platform.app.get", map[string]any{"key": key})
			return out["status"] == "active"
		})
		e.waitCapability(admin, key+".customer.query", map[string]any{})
		dst := e.callOK(admin, key+".dsl.get", map[string]any{})["source"].(string)
		assert.Equal(t, objectIDs(srcDSL), objectIDs(dst), "导入的 DSL 保持对象稳定 ID")
		assert.Regexp(t, `(?m)^  name: `+key+`$`, dst, "应用 key 已改写")
		e.callOK(admin, key+".customer.query", map[string]any{})
	}
	e.confirm(admin, "platform.app.import", map[string]any{"key": "dst", "name": "副本", "content": content})
	check("dst")
	require.NotEmpty(t, fileID, "导出包同时保存为发起人的文件：%v", res)
	e.confirm(admin, "platform.app.import", map[string]any{"key": "dst2", "name": "副本 2", "fileId": fileID})
	check("dst2")

	// 无效导出包：同步返回 validation_failed，不登记应用。
	code, out := e.call(admin, "platform.app.import", map[string]any{"key": "bad", "name": "坏", "content": `{"format":"x"}`})
	if out["code"] == "confirmation_required" {
		id, _ := out["confirmationId"].(string)
		_, out = e.call(admin, "platform.confirmation.decide", map[string]any{"id": id, "decision": "approve"})
		assert.NotEqual(t, "executed", out["status"], "%v", out)
	} else {
		assert.NotEqual(t, 200, code, "%v", out)
	}
	_, got := e.call(admin, "platform.app.get", map[string]any{"key": "bad"})
	assert.NotEqual(t, "provisioning", got["status"], "无效导出包不应登记应用")
}
