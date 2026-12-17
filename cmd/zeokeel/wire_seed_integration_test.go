package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/dsl/templates"
)

// seedClient 是以浏览器会话调用 /api/call 的测试客户端。
type seedClient struct {
	t    *testing.T
	d    *testDeploy
	base string
	sid  string
	run  string // 应用 key 的后缀：共享部署中每次运行唯一（已删除应用的 key 不可复用，支持 -count>1）
}

func (c *seedClient) call(capability string, args any) (int, map[string]any) {
	c.t.Helper()
	b, _ := json.Marshal(args)
	return retryRateLimited(func() (int, map[string]any) {
		code, _, body := doReq(c.t, "POST", c.base+"/api/call/"+capability, c.sid, string(b))
		var out map[string]any
		_ = json.Unmarshal([]byte(body), &out)
		if out == nil {
			out = map[string]any{"_raw": body}
		}
		return code, out
	})
}

// retryRateLimited 在 rate_limited（第 10.6.3 节频率限制，可重试）时按 retryAfterMs 等待后重试。
func retryRateLimited(do func() (int, map[string]any)) (int, map[string]any) {
	code, out := do()
	for i := 0; i < 50 && out["code"] == "rate_limited"; i++ {
		wait, _ := out["retryAfterMs"].(float64)
		time.Sleep(time.Duration(max(wait, 100)) * time.Millisecond)
		code, out = do()
	}
	return code, out
}

func (c *seedClient) ok(capability string, args any) map[string]any {
	c.t.Helper()
	code, out := c.call(capability, args)
	require.Equal(c.t, 200, code, "%s: %v", capability, out)
	return out
}

// confirm 调用需要人工确认的能力并批准。
func (c *seedClient) confirm(capability string, args any) map[string]any {
	c.t.Helper()
	code, out := c.call(capability, args) // rate_limited 已在 call 中重试
	if code == 200 {
		return out
	}
	require.Equal(c.t, "confirmation_required", out["code"], "%s: %v", capability, out)
	res := c.ok("platform.confirmation.decide", map[string]any{"id": out["confirmationId"], "decision": "approve"})
	require.Equal(c.t, "executed", res["status"], "%v", res)
	r, _ := res["result"].(map[string]any)
	return r
}

func (c *seedClient) eventually(what string, timeout time.Duration, fn func() bool) {
	c.t.Helper()
	deadline := time.Now().Add(timeout)
	for !fn() {
		if time.Now().After(deadline) {
			c.t.Fatalf("超时：%s", what)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// draftApp 以 stage: draft 新建应用并等待测试环境就绪且已同步到当前草稿（第 6.19.1、6.20.2 节）。
func (c *seedClient) draftApp(key, template string) {
	c.t.Helper()
	args := map[string]any{"key": key, "name": key, "stage": "draft"}
	if template != "" {
		args["template"] = template
	}
	c.confirm("platform.app.create", args)
	c.waitInSync(key)
}

func (c *seedClient) waitInSync(key string) {
	c.t.Helper()
	var last map[string]any
	defer func() {
		if c.t.Failed() {
			jobs := superQuery[string](c.t, c.d, `SELECT coalesce(string_agg(kind || ' ' || status || ' ' || coalesce(last_error, ''), E'\n' ORDER BY created_at), '')
 FROM platform.job WHERE app_key = $1`, key)
			c.t.Logf("最后一次 testenv.get：%v\n应用状态：%s\n任务：\n%s", last,
				superQuery[string](c.t, c.d, `SELECT status || '/' || test_env_status FROM platform.app WHERE key = $1`, key), jobs)
		}
	}()
	c.eventually("测试环境就绪："+key, 180*time.Second, func() bool {
		code, out := c.call(key+".testenv.get", map[string]any{})
		last = out
		if out["status"] == "failed" || out["status"] == "blocked" {
			// 执行出错时 failed 是暂时状态：任务按第 11.1 节重试（第 6.20.2 节）。仍有排队或运行中的 testenv.* 任务时继续等待。
			pending := superQuery[int64](c.t, c.d, `SELECT count(*) FROM platform.job WHERE app_key = $1 AND kind LIKE 'testenv.%' AND status IN ('queued', 'running')`, key)
			if out["status"] == "failed" && pending > 0 {
				return false
			}
			jobs := superQuery[string](c.t, c.d, `SELECT coalesce(string_agg(kind || ' ' || status || ' ' || coalesce(last_error, '') || ' ' || coalesce(result::text, ''), E'\n' ORDER BY created_at), '')
 FROM platform.job WHERE app_key = $1 AND kind LIKE 'testenv.%'`, key)
			c.t.Fatalf("测试环境同步失败：%v\n任务：\n%s", out, jobs)
		}
		return code == 200 && out["status"] == "ready" && out["inSync"] == true
	})
}

// job 等待任务结束并返回 (status, result)。
func (c *seedClient) job(id string) (string, map[string]any) {
	c.t.Helper()
	var status string
	c.eventually("任务 "+id, 180*time.Second, func() bool {
		status = superQuery[string](c.t, c.d, `SELECT status FROM platform.job WHERE id = $1`, id)
		return status != "queued" && status != "running"
	})
	raw := superQuery[[]byte](c.t, c.d, `SELECT coalesce(result, 'null'::jsonb) FROM platform.job WHERE id = $1`, id)
	var res map[string]any
	_ = json.Unmarshal(raw, &res)
	return status, res
}

func (c *seedClient) seed(key string, args map[string]any) map[string]any {
	c.t.Helper()
	out := c.ok(key+".testenv.seed", args)
	id, _ := out["jobId"].(string)
	require.NotEmpty(c.t, id, "%v", out)
	status, res := c.job(id)
	require.Equal(c.t, "succeeded", status, "%v %s", res, superQuery[string](c.t, c.d, `SELECT coalesce(last_error, '') FROM platform.job WHERE id = $1`, id))
	return res
}

func count(t *testing.T, d *testDeploy, table string) int {
	t.Helper()
	return superQuery[int](t, d, `SELECT count(*)::int FROM `+table)
}

// WP3 验收（第 18.2 节）：CRM 模板每对象 20 条全部写入、skipped = 0、runAutomations: false 时 outbox 无新行、
// 只写测试版；带 minimum 与跨字段规则的对象 skipped/total < 5%；runAutomations: true 照常产生事件；
// reset {seed: true} 重建后生成示例数据。
func TestSeedTestEnv(t *testing.T) {
	d := sharedDeploy(t)
	h := startServe(t, productionHooks(), "--config", d.configPath)
	defer func() { h.cancel(); _ = h.wait() }()
	c := &seedClient{t: t, d: d, base: h.base, sid: login(t, h.base, "admin", d.adminPass), run: runSuffix()}

	t.Run("CRM 模板", func(t *testing.T) {
		c.t = t
		key := "seedcrm" + c.run
		c.draftApp(key, "crm")
		outbox := count(t, d, "app_"+key+"_test_sys.outbox")
		res := c.seed(key, map[string]any{})
		created, _ := res["created"].(map[string]any)
		skipped, _ := res["skipped"].(map[string]any)
		require.NotEmpty(t, created, "%v", res)
		for _, obj := range []string{"customer", "contact", "opportunity", "opportunity_line", "followup", "contract"} {
			assert.GreaterOrEqual(t, created[obj], 20.0, "%s：%v", obj, res)
			assert.Equal(t, 0.0, skipped[obj], "%s：%v", obj, res["errors"])
			n := count(t, d, "app_"+key+"_test."+obj+" WHERE deleted_at IS NULL")
			assert.Equal(t, int(created[obj].(float64)), n, obj)
			// 构建中应用的正式版只有空白 Application（第 6.19.1 节）：没有业务表，示例数据只写测试版。
			assert.True(t, superQuery[bool](t, d, `SELECT to_regclass($1) IS NULL`, "app_"+key+"."+obj), "正式版不应有 %s", obj)
		}
		assert.Equal(t, outbox, count(t, d, "app_"+key+"_test_sys.outbox"), "runAutomations: false 时不写 outbox")
		// 模板示例数据优先：第一条客户来自 samples/customer.yaml。
		assert.Equal(t, 1, count(t, d, "app_"+key+"_test.customer WHERE name = '华东精密机械有限公司'"))

		// reset {seed: true}：重建测试环境后生成示例数据。
		out := c.ok(key+".testenv.reset", map[string]any{"seed": true})
		status, _ := c.job(out["jobId"].(string))
		require.Equal(t, "succeeded", status)
		var seedID string
		c.eventually("reset 后入队示例数据", 60*time.Second, func() bool {
			seedID = superQuery[string](t, d, `SELECT coalesce(max(id::text), '') FROM platform.job WHERE app_key = $1 AND kind = 'testenv.seed' AND created_at > (SELECT created_at FROM platform.job WHERE id = $2)`, key, out["jobId"])
			return seedID != ""
		})
		status, res = c.job(seedID)
		require.Equal(t, "succeeded", status, "%v", res)
		assert.Equal(t, 20, count(t, d, "app_"+key+"_test.contact WHERE deleted_at IS NULL"), "%v", res)
	})

	t.Run("最小值与跨字段规则", func(t *testing.T) {
		c.t = t
		key := "seedrule" + c.run
		c.draftApp(key, "")
		cur := c.ok(key+".dsl.get", map[string]any{})
		base, _ := cur["source"].(string)
		require.NotEmpty(t, base, "%v", cur)
		src := strings.TrimRight(base, "\n") + "\n" + fmt.Sprintf(`---
apiVersion: %[1]s/v1
kind: Object
metadata:
  name: booking
  title: 预订
spec:
  titleField: subject
  schema:
    $schema: https://json-schema.org/draft/2020-12/schema
    type: object
    required: [subject, start_date, end_date, amount, guests]
    properties:
      subject: {type: string, title: 主题, maxLength: 100}
      start_date: {type: string, format: date, title: 开始日期}
      end_date: {type: string, format: date, title: 结束日期}
      amount:
        type: string
        title: 金额
        x-zeokeel-type: money
        x-zeokeel-validations:
          - {rule: "self >= 500.0", message: 金额至少 500}
      guests: {type: integer, title: 人数, minimum: 2, maximum: 8}
      code: {type: string, title: 编码, pattern: '^BK-[0-9]{4}$'}
    x-zeokeel-validations:
      - rule: "self.end_date > self.start_date"
        message: 结束日期必须晚于开始日期
        fieldPath: .end_date
`, testAPIGroup)
		saved := c.ok(key+".dsl.draft.save", map[string]any{"source": src})
		require.Equal(t, true, saved["valid"], "%v", saved["diagnostics"])
		c.waitInSync(key)
		res := c.seed(key, map[string]any{"perObject": 100})
		created, _ := res["created"].(map[string]any)
		skipped, _ := res["skipped"].(map[string]any)
		total := created["booking"].(float64) + skipped["booking"].(float64)
		require.Equal(t, 100.0, total, "%v", res)
		assert.Less(t, skipped["booking"].(float64)/total, 0.05, "%v", res)
		assert.Zero(t, count(t, d, "app_"+key+"_test.booking WHERE amount < 500 OR guests < 2 OR guests > 8 OR end_date <= start_date OR code !~ '^BK-[0-9]{4}$'"))

		// runAutomations: true：写入照常产生事件。
		before := count(t, d, "app_"+key+"_test_sys.outbox")
		res = c.seed(key, map[string]any{"perObject": 3, "runAutomations": true, "objects": []string{"booking"}})
		created, _ = res["created"].(map[string]any)
		assert.Equal(t, before+int(created["booking"].(float64)), count(t, d, "app_"+key+"_test_sys.outbox"), "%v", res)
		assert.True(t, strings.Contains(fmt.Sprint(res), "booking"))
	})

	// 12 个模板的 samples/ 均能经写入管道写入（与 WP9 联合验收）：示例记录全部写入、没有跳过。
	t.Run("全部模板的示例数据", func(t *testing.T) {
		c.t = t
		for i, name := range templates.Names() {
			t.Run(name, func(t *testing.T) {
				c.t = t
				key := fmt.Sprintf("seedtp%02d%s", i, c.run)
				c.draftApp(key, name)
				raw, err := templates.Samples(name)
				require.NoError(t, err)
				require.NotEmpty(t, raw)
				res := c.seed(key, map[string]any{"perObject": 1})
				created, _ := res["created"].(map[string]any)
				skipped, _ := res["skipped"].(map[string]any)
				for obj, recs := range raw {
					assert.Equal(t, float64(len(recs)), created[obj], "%s.%s：%v", name, obj, res["errors"])
				}
				for obj, n := range skipped {
					assert.Zero(t, n, "%s.%s：%v", name, obj, res["errors"])
				}
			})
		}
	})
}
