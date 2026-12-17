package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/httpapi"
)

// callEnv 以测试环境（ZeoKeel-Env: test）调用能力。
func (c *seedClient) callEnv(capability string, args any) (int, map[string]any) {
	c.t.Helper()
	b, _ := json.Marshal(args)
	return retryRateLimited(func() (int, map[string]any) {
		req, err := http.NewRequest("POST", c.base+"/api/call/"+capability, strings.NewReader(string(b)))
		require.NoError(c.t, err)
		req.Header.Set("Origin", testOrigin)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(httpapi.HeaderEnv, "test")
		req.AddCookie(&http.Cookie{Name: "__Host-zeokeel_sid", Value: c.sid})
		resp, err := http.DefaultClient.Do(req)
		require.NoError(c.t, err)
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		if out == nil {
			out = map[string]any{"_raw": string(raw)}
		}
		return resp.StatusCode, out
	})
}

// runtime、worker 池缓存语句描述（QueryExecModeCacheDescribe，第 4.3 节）：迁移改了过滤字段的类型后，
// 同一 SQL 文本缓存的参数类型会过期（internal/store TestRuntimePoolStaleDescribeAfterColumnTypeChange）。
// 端到端：查询编译器给参数加字段类型的显式转换（$n::<类型>），类型变化后 SQL 文本随之变化、不命中旧缓存；
// 快照变化时另有 ResetDescribeCache 兜底。改类型后的查询必须全部成功（ADR-028）。
func TestDescribeCacheResetAfterTypeChange(t *testing.T) {
	d := sharedDeploy(t)
	h := startServe(t, productionHooks(), "--config", d.configPath)
	defer func() { h.cancel(); _ = h.wait() }()
	c := &seedClient{t: t, d: d, base: h.base, sid: login(t, h.base, "admin", d.adminPass)}
	key := "dc" + runSuffix()
	c.draftApp(key, "")
	base, _ := c.ok(key+".dsl.get", map[string]any{})["source"].(string)
	require.NotEmpty(t, base)
	withProbe := func(field string) string {
		// 字段带固定稳定 ID；对象的稳定 ID 由草稿保存时分配
		return strings.TrimRight(base, "\n") + "\n" + fmt.Sprintf(`---
apiVersion: %s/v1
kind: Object
metadata:
  name: probe
  title: 探针
spec:
  titleField: name
  schema:
    $schema: https://json-schema.org/draft/2020-12/schema
    type: object
    properties:
      name: {type: string, title: 名称, x-zeokeel-id: fld_01HZX3K9Q5M2N7P4R6S8T0V1W2}
      v: {%s, title: 数值, x-zeokeel-id: fld_01HZX3K9Q5M2N7P4R6S8T0V1W3}
`, testAPIGroup, field)
	}
	save := func(src string) {
		t.Helper()
		saved := c.ok(key+".dsl.draft.save", map[string]any{"source": src})
		require.Equal(t, true, saved["valid"], "%v", saved["diagnostics"])
		c.waitInSync(key)
	}
	query := func(value any) {
		t.Helper()
		// 多次查询：尽量覆盖池中已缓存该语句描述的连接
		for i := 0; i < 20; i++ {
			code, out := c.callEnv(key+".probe.query", map[string]any{
				"fields": []string{"name", "v"},
				"filter": map[string]any{"field": "v", "op": "eq", "value": value},
			})
			require.Equal(t, 200, code, "第 %d 次查询：%v", i+1, out)
			items, _ := out["items"].([]any)
			require.Len(t, items, 1, "%v", out)
		}
	}
	save(withProbe("type: integer"))
	// inSync 是库中的状态；本实例的能力注册表经失效通知异步刷新（-race 下较慢），新对象的能力出现前继续等待
	var code int
	var out map[string]any
	c.eventually("探针对象的能力已注册", 60*time.Second, func() bool {
		code, out = c.callEnv(key+".probe.create", map[string]any{"name": "甲", "v": 7})
		return code != 404
	})
	require.Equal(t, 200, code, "%v", out)
	query(7)
	// integer → decimal(24,2)：无损类型变更（第 6 章白名单），switch 中 ALTER COLUMN … TYPE。
	// 在已保存的草稿（带平台分配的资源稳定 ID）上改字段类型，否则测试版视为 ID 变化
	cur, _ := c.ok(key+".dsl.draft.get", map[string]any{})["source"].(string)
	require.Contains(t, cur, "{type: integer, title: 数值")
	save(strings.Replace(cur, "{type: integer, title: 数值", "{type: string, x-zeokeel-type: decimal, x-zeokeel-precision: 24, x-zeokeel-scale: 2, title: 数值", 1))
	// 等本实例换上新快照：旧快照按整数校验输入（invalid_input）。语句描述过期是数据库错误，不是 invalid_input，不会被这里掩盖
	c.eventually("测试版能力换上新字段类型", 60*time.Second, func() bool {
		_, out := c.callEnv(key+".probe.query", map[string]any{"filter": map[string]any{"field": "v", "op": "eq", "value": "7.00"}})
		return out["code"] != "invalid_input"
	})
	query("7.00")
}
