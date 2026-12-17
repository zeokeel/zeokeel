package e2e

import (
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/dsl/templates"
)

// pendingSample 是一条待写入的示例记录。
type pendingSample struct {
	object string
	idx    int
	s      templates.Sample
}

var tzRe = regexp.MustCompile(`(?m)^\s*timezone:\s*['"]?([A-Za-z_/+-]+)['"]?\s*$`)

// TestTemplatesEndToEnd：以真实二进制从每个内置模板新建应用（第 14.8 节），对每个对象调用 create，
// 并把模板的全部示例数据（samples/）经写入管道写入（第 14.8.1 节："samples 能通过写入管道"）。
func TestTemplatesEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := setup(t)
	admin := e.login("admin", adminPass)
	for _, k := range []string{"ratelimit.write_rps", "ratelimit.read_rps"} {
		e.confirm(admin, "platform.settings.update", map[string]any{"key": k, "value": 1000})
	}
	me, _ := e.callOK(admin, "platform.user.me", map[string]any{})["id"].(string)
	require.NotEmpty(t, me)

	names := templates.Names()
	if only := os.Getenv("E2E_TEMPLATES"); only != "" { // 本地调试：只跑列出的模板（逗号分隔）
		names = strings.Split(only, ",")
	} else {
		require.GreaterOrEqual(t, len(names), 12, "第 14.8.2 节列出 12 个模板")
	}
	for _, name := range names {
		meta, err := templates.MetaOf(name)
		require.NoError(t, err)
		samples, err := templates.Samples(name)
		require.NoError(t, err)
		require.NotEmpty(t, samples, "%s 没有示例数据", name)
		src, err := templates.Source(name)
		require.NoError(t, err)
		loc := time.UTC
		if m := tzRe.FindSubmatch(src); m != nil {
			loc, err = time.LoadLocation(string(m[1]))
			require.NoError(t, err)
		}

		// 应用 key 与模板名不同，覆盖 RewriteAppKey（第 6.19.1 节）。
		key := "t" + strings.ReplaceAll(name, "_", "")
		objs := make([]string, 0, len(samples))
		for o := range samples {
			objs = append(objs, o)
		}
		sort.Strings(objs)
		e.createFromTemplate(admin, key, meta.Title, name, key+"."+objs[0]+".query")

		// 按引用依赖写入：引用的示例记录都已写入的记录才写（不依赖对象顺序，也支持对象自引用）。
		var pending []pendingSample
		for _, o := range objs {
			for i, s := range samples[o] {
				pending = append(pending, pendingSample{o, i, s})
			}
		}
		ids := map[string]string{}
		created := map[string]int{}
		now := time.Now()
		for len(pending) > 0 {
			var rest []pendingSample
			for _, p := range pending {
				args, ok := resolveSample(t, p.s.Fields, ids, me, now, loc)
				if !ok {
					rest = append(rest, p)
					continue
				}
				out := e.writeSample(admin, key+"."+p.object+".create", args)
				id, _ := out["id"].(string)
				require.NotEmpty(t, id, "%s %s[%d]: %v", name, p.object, p.idx, out)
				if p.s.ID != "" {
					ids[p.s.ID] = id
				}
				created[p.object]++
			}
			require.Less(t, len(rest), len(pending), "%s：示例数据有无法解析的引用 %v", name, rest)
			pending = rest
		}
		for _, o := range objs {
			require.Equal(t, len(samples[o]), created[o], "%s.%s", name, o)
			got := e.callOK(admin, key+"."+o+".query", map[string]any{"limit": 1})
			require.NotEmpty(t, items(t, got), "%s.%s 写入后查询为空", name, o)
		}
		if name == "crm" {
			// 自定义动作 "领取"（ADR-050）：动作 → 同步流程 → customer.assign，负责人改为调用者；能力 ID 已随应用 key 改写。
			cus := ids["cus1"]
			require.NotEmpty(t, cus)
			e.writeSample(admin, key+".customer.claim", map[string]any{"id": cus})
			got := e.callOK(admin, key+".customer.get", map[string]any{"id": cus})
			require.Equal(t, me, got["owner_id"], "领取后负责人应为调用者")
		}
	}
}

// resolveSample 把示例记录换成 create 参数：'@<_id>' 换成已写入的记录 ID（未写入时返回 false），
// '$me' 换成写入者，相对时间按应用时区换算。
func resolveSample(t *testing.T, fields map[string]any, ids map[string]string, me string, now time.Time, loc *time.Location) (map[string]any, bool) {
	t.Helper()
	ref := func(v any) (any, bool) {
		if id, ok := templates.SampleRef(v); ok {
			real, ok := ids[id]
			return real, ok
		}
		if v == "$me" {
			return me, true
		}
		r, err := templates.ResolveSampleValue(v, now, loc)
		require.NoError(t, err)
		return r, true
	}
	out := map[string]any{}
	for k, v := range fields {
		if arr, isArr := v.([]any); isArr {
			res := make([]any, len(arr))
			for i, x := range arr {
				r, ok := ref(x)
				if !ok {
					return nil, false
				}
				res[i] = r
			}
			out[k] = res
			continue
		}
		r, ok := ref(v)
		if !ok {
			return nil, false
		}
		out[k] = r
	}
	return out, true
}

// writeSample 调用 create：容忍限流，需要人工确认时由本人确认。
func (e *env) writeSample(sid, capability string, args map[string]any) map[string]any {
	e.t.Helper()
	for i := 0; i < 50; i++ {
		code, out := e.call(sid, capability, args)
		if code == http.StatusTooManyRequests {
			time.Sleep(200 * time.Millisecond)
			continue
		}
		if code == http.StatusOK {
			return out
		}
		return e.confirm(sid, capability, args)
	}
	e.t.Fatalf("%s 持续被限流", capability)
	return nil
}
