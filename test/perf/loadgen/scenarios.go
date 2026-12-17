package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

// 第 1.5 节延迟目标（毫秒），与 k6/lib.js 的 TARGET 相同。
const (
	targetGetP95   = 50
	targetQueryP95 = 150
	targetWriteP95 = 150
)

// Options 是一次运行的参数；零值取与 k6 脚本相同的默认值（见 withDefaults）。
type Options struct {
	Scenario  string
	Base      string // 覆盖清单中的服务地址
	Origin    string // 覆盖清单中的 Origin
	ResultDir string
	Label     string

	Rate     float64       // 恒定到达率（次/秒）：read 2000、write 300、mcp 300
	Duration time.Duration // read / write 5m，mcp 3m，concurrent 保持时长 10m
	PreVUs   int
	MaxVUs   int
	GetShare float64 // read 场景 get 的比例（默认 0.8）
	// QueryPages > 1 时 read 场景的 query 沿 nextCursor 继续翻页（keyset 分页，big-table 场景），后续页标签为 query_next。
	QueryPages int

	Online       int           // concurrent 在线 VU 数（默认 500）
	Ramp         time.Duration // concurrent 增加阶段（默认 2m）
	SessionIters int           // concurrent 每多少次迭代换用户重新登录（默认 20）
	ThinkMin     time.Duration // 思考时间下限（默认 1s）
	ThinkMax     time.Duration // 思考时间上限（默认 5s）

	XFF bool // 登录带每个 VU 不同的 X-Forwarded-For
	// PreLogin 为真时 read / write 场景预分配的 VU 在计时开始前登录，登录请求不计入结果（k6 脚本在第一次迭代中登录，
	// 登录的 argon2 开销会集中落在开头几秒，掩盖读写本身的延迟）。之后按需新建的 VU 仍在迭代中登录。
	PreLogin      bool
	AdminUser     string
	AdminPassword string
	PublishApps   int           // snapshot 场景发布的应用数（默认 5）
	PollInterval  time.Duration // snapshot 场景轮询新快照的间隔（默认 50ms）
}

func (o Options) withDefaults() Options {
	def := func(v *float64, d float64) {
		if *v <= 0 {
			*v = d
		}
	}
	defI := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	defD := func(v *time.Duration, d time.Duration) {
		if *v <= 0 {
			*v = d
		}
	}
	switch o.Scenario {
	case "read":
		def(&o.Rate, 2000)
		defD(&o.Duration, 5*time.Minute)
		defI(&o.PreVUs, 300)
		defI(&o.MaxVUs, 600)
	case "write":
		def(&o.Rate, 300)
		defD(&o.Duration, 5*time.Minute)
		defI(&o.PreVUs, 150)
		defI(&o.MaxVUs, 150)
	case "mcp":
		def(&o.Rate, 300)
		defD(&o.Duration, 3*time.Minute)
		defI(&o.PreVUs, 100)
		defI(&o.MaxVUs, 300)
	case "concurrent":
		defI(&o.Online, 500)
		defD(&o.Ramp, 2*time.Minute)
		defD(&o.Duration, 10*time.Minute)
	}
	def(&o.GetShare, 0.8)
	defI(&o.SessionIters, 20)
	defD(&o.ThinkMin, time.Second)
	defD(&o.ThinkMax, 5*time.Second)
	defI(&o.PublishApps, 5)
	defD(&o.PollInterval, 50*time.Millisecond)
	if o.AdminUser == "" {
		o.AdminUser = "admin"
	}
	if o.ResultDir == "" {
		o.ResultDir = "results"
	}
	return o
}

// thresholdsFor 返回场景的阈值（与 test/perf/k6/<场景>.js 的 options.thresholds 相同）。
func thresholdsFor(scenario string, o Options) map[string][]string {
	o = o.withDefaults()
	p95 := func(ms int) []string { return []string{fmt.Sprintf("p(95)<%d", ms)} }
	fail := []string{"rate<0.001"}
	switch scenario {
	case "read":
		return map[string][]string{
			"http_req_duration{cap:get}":   p95(targetGetP95),
			"http_req_duration{cap:query}": p95(targetQueryP95),
			"http_req_failed{cap:get}":     fail,
			"http_req_failed{cap:query}":   fail,
			"dropped_iterations":           {fmt.Sprintf("count<=%d", int(math.Ceil(o.Rate)))},
			"checks":                       {"rate>0.999"},
		}
	case "write":
		return map[string][]string{
			"http_req_duration{cap:create}": p95(targetWriteP95),
			"http_req_duration{cap:update}": p95(targetWriteP95),
			"http_req_failed{cap:create}":   fail,
			"http_req_failed{cap:update}":   fail,
			"dropped_iterations":            {fmt.Sprintf("count<=%d", int(math.Ceil(o.Rate)))},
			"checks":                        {"rate>0.999"},
		}
	case "concurrent":
		return map[string][]string{
			"http_req_duration{cap:get}":    p95(targetGetP95),
			"http_req_duration{cap:query}":  p95(targetQueryP95),
			"http_req_duration{cap:create}": p95(targetWriteP95),
			"http_req_duration{cap:update}": p95(targetWriteP95),
			"http_req_failed":               fail,
			"checks":                        {"rate>0.999"},
		}
	case "mcp":
		return map[string][]string{
			"http_req_duration{cap:tools_list}":       p95(targetQueryP95),
			"http_req_duration{cap:tools_call_query}": p95(targetQueryP95),
			"http_req_duration{cap:tools_call_get}":   p95(targetGetP95),
			"http_req_failed{cap:tools_list}":         fail,
			"http_req_failed{cap:tools_call_query}":   fail,
			"http_req_failed{cap:tools_call_get}":     fail,
			"checks":                                  {"rate>0.999"},
		}
	case "snapshot":
		return map[string][]string{
			"snapshot_first_list_ms":      {"p(95)<1000"},
			"snapshot_publish_visible_ms": {"p(95)<10000"},
			"checks":                      {"rate>0.99"},
		}
	}
	return nil
}

func pick[T any](s []T) T { return s[rand.IntN(len(s))] }

// newItem 返回一条新记录的字段（与 lib.js newItem、datagen.ItemRecord 的值域一致）。
func newItem() map[string]any {
	n := rand.IntN(1e9)
	return map[string]any{
		"name":     fmt.Sprintf("压测新建 %d", n),
		"code":     fmt.Sprintf("K%d", n),
		"status":   pick([]string{"open", "doing", "done", "closed"}),
		"amount":   fmt.Sprintf("%d.%02d", rand.IntN(100000), rand.IntN(100)),
		"qty":      rand.IntN(1000),
		"due_date": time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, rand.IntN(730)).Format(time.DateOnly),
	}
}

// queryArgs 是第 1.5 节 query：≤ 50 行、命中索引 (status, due_date)。
func queryArgs() map[string]any {
	return map[string]any{
		"filter": map[string]any{"field": "status", "op": "eq", "value": pick([]string{"open", "doing", "done", "closed"})},
		"sort":   []any{map[string]any{"field": "due_date", "dir": "asc"}},
		"fields": []string{"name", "code", "status", "amount", "due_date"},
		"limit":  50,
	}
}

// rotateUser 与 concurrent.js 相同：第 v 个 VU 依次使用用户 v、v+ONLINE、v+2·ONLINE…（调用方再对用户数取模）。
func rotateUser(vu, online, iters, sessionIters int) int {
	return (vu - 1) + online*(iters/sessionIters)
}

type runner struct {
	m   *Manifest
	o   Options
	c   *client
	reg *registry
	seq atomic.Int64
}

func (r *runner) user(i int) string { return r.m.Users[i%len(r.m.Users)] }

func (r *runner) think(ctx context.Context) {
	d := r.o.ThinkMin
	if span := r.o.ThinkMax - r.o.ThinkMin; span > 0 {
		d += time.Duration(rand.Int64N(int64(span)))
	}
	sleepCtx(ctx, d)
}

func (r *runner) ensureLogin(ctx context.Context, vu *vuState) bool {
	if vu.SID != "" {
		return true
	}
	sid, err := r.c.login(ctx, vu.ID, r.user(vu.ID-1), r.m.Password)
	if err != nil {
		return false
	}
	vu.SID = sid
	return true
}

func (r *runner) readIter(ctx context.Context, vu *vuState) {
	if !r.ensureLogin(ctx, vu) {
		return
	}
	app := pick(r.m.Apps)
	prefix := app.Key + "." + app.Object
	if rand.Float64() < r.o.GetShare {
		r.c.call(ctx, vu.SID, prefix+".get", map[string]any{"id": pick(app.SampleIDs)}, "get")
		return
	}
	args := queryArgs()
	res := r.c.call(ctx, vu.SID, prefix+".query", args, "query")
	for page := 2; page <= r.o.QueryPages && res.status == 200; page++ {
		j := res.json()
		cur, _ := j["nextCursor"].(string)
		if cur == "" || j["hasMore"] == false {
			return
		}
		args["cursor"] = cur
		res = r.c.call(ctx, vu.SID, prefix+".query", args, "query_next")
	}
}

func num(v any) float64 {
	f, _ := v.(float64)
	return f
}

func (r *runner) writeIter(ctx context.Context, vu *vuState) {
	if !r.ensureLogin(ctx, vu) {
		return
	}
	if len(vu.Mine) > 0 && rand.Float64() < 0.5 {
		rec := &vu.Mine[rand.IntN(len(vu.Mine))]
		res := r.c.call(ctx, vu.SID, rec.Prefix+".update", map[string]any{"id": rec.ID, "row_version": rec.RowVersion, "status": "doing", "qty": rand.IntN(1000)}, "update")
		if res.status == 200 {
			if rv := num(res.json()["row_version"]); rv > 0 {
				rec.RowVersion = rv
			} else {
				rec.RowVersion++
			}
		}
		return
	}
	app := pick(r.m.Apps)
	prefix := app.Key + "." + app.Object
	res := r.c.call(ctx, vu.SID, prefix+".create", newItem(), "create")
	if res.status == 200 && len(vu.Mine) < 200 {
		j := res.json()
		id, _ := j["id"].(string)
		rv := num(j["row_version"])
		if rv == 0 {
			rv = 1
		}
		vu.Mine = append(vu.Mine, ownRecord{Prefix: prefix, ID: id, RowVersion: rv})
	}
}

func (r *runner) concurrentIter(ctx context.Context, vu *vuState) {
	iters := vu.Iter
	if vu.SID == "" || iters%r.o.SessionIters == 0 {
		vu.UserIndex = rotateUser(vu.ID, r.o.Online, iters, r.o.SessionIters)
		sid, err := r.c.login(ctx, vu.ID, r.user(vu.UserIndex), r.m.Password)
		if err != nil {
			vu.SID = ""
			sleepCtx(ctx, r.o.ThinkMin) // 登录失败后不立即重试，避免空转
			return
		}
		vu.SID = sid
	}
	iters++
	app := pick(r.m.Apps)
	prefix := app.Key + "." + app.Object
	if iters%r.o.SessionIters == 1 {
		r.c.capabilities(ctx, vu.SID, app.Key)
	}
	list := r.c.call(ctx, vu.SID, prefix+".query", queryArgs(), "query")
	r.think(ctx)
	var items []any
	if list.status == 200 {
		items, _ = list.json()["items"].([]any)
	}
	target := map[string]any{"id": pick(app.SampleIDs)}
	if len(items) > 0 {
		if it, ok := pick(items).(map[string]any); ok {
			target = it
		}
	}
	r.c.call(ctx, vu.SID, prefix+".get", map[string]any{"id": target["id"]}, "get")
	r.think(ctx)
	x := rand.Float64()
	switch {
	case x < 0.1:
		r.c.call(ctx, vu.SID, prefix+".create", newItem(), "create")
		r.think(ctx)
	case x < 0.2 && num(target["row_version"]) > 0:
		r.c.call(ctx, vu.SID, prefix+".update", map[string]any{"id": target["id"], "row_version": target["row_version"], "qty": rand.IntN(1000)}, "update", 200, 409)
		r.think(ctx)
	}
}

func (r *runner) mcpApps() []ManifestApp {
	var out []ManifestApp
	for _, a := range r.m.Apps {
		if a.MCPToken != "" {
			out = append(out, a)
		}
	}
	return out
}

func (r *runner) mcpIter(apps []ManifestApp) iterFunc {
	return func(ctx context.Context, vu *vuState) {
		app := pick(apps)
		x := rand.Float64()
		switch {
		case x < 0.3:
			r.c.mcp(ctx, r.seq.Add(1), app.MCPToken, app.Key, "tools/list", nil, "tools_list")
		case x < 0.65:
			r.c.mcp(ctx, r.seq.Add(1), app.MCPToken, app.Key, "tools/call", map[string]any{"name": app.Object + "_query", "arguments": queryArgs()}, "tools_call_query")
		default:
			r.c.mcp(ctx, r.seq.Add(1), app.MCPToken, app.Key, "tools/call", map[string]any{"name": app.Object + "_get", "arguments": map[string]any{"id": pick(app.SampleIDs)}}, "tools_call_get")
		}
	}
}

// 已发布的 DSL 中 metadata 在 name 与 title 之间有稳定 ID（id: obj_…）。
var reItemTitle = regexp.MustCompile(`(name: item\n(?:\s+id: [^\n]*\n)?\s+title: )[^\n]*`)

// snapshotIter 与 snapshot.js 相同：冷启动后每个应用第一次 tools/list 的耗时，以及发布到新快照可见的延迟。
func (r *runner) snapshotIter(ctx context.Context, vu *vuState) {
	for _, app := range r.m.Apps {
		if app.MCPToken == "" {
			continue
		}
		t0 := time.Now()
		r.c.mcp(ctx, r.seq.Add(1), app.MCPToken, app.Key, "tools/list", nil, "tools_list_cold")
		r.reg.trendAdd("snapshot_first_list_ms", ms(time.Since(t0)))
	}
	if r.o.AdminPassword == "" {
		fmt.Fprintln(os.Stderr, "未提供管理员密码：跳过发布延迟")
		return
	}
	sid, err := r.c.login(ctx, 0, r.o.AdminUser, r.o.AdminPassword)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	for _, app := range r.m.Apps[:min(r.o.PublishApps, len(r.m.Apps))] {
		stamp := fmt.Sprintf("压测 %d", time.Now().UnixMilli())
		cur := r.c.call(ctx, sid, app.Key+".dsl.get", map[string]any{}, "dsl_get")
		if cur.status != 200 {
			continue
		}
		src, _ := cur.json()["source"].(string)
		src = reItemTitle.ReplaceAllString(src, "${1}工单 "+stamp)
		saved := r.c.call(ctx, sid, app.Key+".dsl.draft.save", map[string]any{"source": src}, "dsl_save")
		sj := saved.json()
		if saved.status != 200 || sj["valid"] != true {
			fmt.Fprintf(os.Stderr, "保存草稿失败：%s\n", saved.body)
			r.reg.checkNamed("保存草稿", false)
			return
		}
		t0 := time.Now()
		pub := r.c.call(ctx, sid, app.Key+".dsl.publish", map[string]any{"contentHash": sj["contentHash"]}, "dsl_publish", 200, 428)
		if pub.status == 428 {
			r.c.call(ctx, sid, "platform.confirmation.decide", map[string]any{"id": pub.json()["confirmationId"], "decision": "approve"}, "confirm")
		}
		visible := false
		for time.Since(t0) < time.Minute && ctx.Err() == nil {
			caps := r.c.capabilities(ctx, sid, app.Key)
			if caps.status == 200 && strings.Contains(string(caps.body), stamp) {
				visible = true
				break
			}
			sleepCtx(ctx, r.o.PollInterval)
		}
		r.reg.checkNamed("新快照可见", visible)
		if visible {
			r.reg.trendAdd("snapshot_publish_visible_ms", ms(time.Since(t0)))
		}
	}
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// Run 执行一个场景，写出 <ResultDir>/<场景>.json，返回指标、未通过的阈值数。
func Run(ctx context.Context, m *Manifest, o Options) (*registry, int, error) {
	o = o.withDefaults()
	base := o.Base
	if base == "" {
		base = m.BaseURL
	}
	origin := o.Origin
	if origin == "" {
		origin = m.Origin
	}
	if origin == "" {
		origin = base
	}
	reg := newRegistry()
	maxConns := max(o.MaxVUs, o.Online, 16)
	r := &runner{m: m, o: o, reg: reg, c: newClient(base, origin, reg, maxConns, o.XFF)}
	arr := arrivalOpts{Rate: o.Rate, Duration: o.Duration, PreVUs: o.PreVUs, MaxVUs: o.MaxVUs}
	if o.PreLogin && (o.Scenario == "read" || o.Scenario == "write") {
		pre := &runner{m: m, o: o, reg: newRegistry()}
		pre.c = newClient(base, origin, pre.reg, maxConns, o.XFF)
		arr.Setup = func(ctx context.Context, vu *vuState) { pre.ensureLogin(ctx, vu) }
	}
	start := time.Now()
	var err error
	switch o.Scenario {
	case "read":
		err = constantArrivalRate(ctx, reg, arr, r.readIter)
	case "write":
		err = constantArrivalRate(ctx, reg, arr, r.writeIter)
	case "concurrent":
		err = rampingVUs(ctx, reg, rampOpts{Target: o.Online, Ramp: o.Ramp, Hold: o.Duration}, r.concurrentIter)
	case "mcp":
		apps := r.mcpApps()
		if len(apps) == 0 {
			return nil, 0, errors.New("清单中没有 MCP 令牌：用 datagen -mcp 生成")
		}
		err = constantArrivalRate(ctx, reg, arr, r.mcpIter(apps))
	case "snapshot":
		err = once(ctx, reg, r.snapshotIter)
	default:
		return nil, 0, fmt.Errorf("未知场景 %q（read | write | concurrent | mcp | snapshot）", o.Scenario)
	}
	if st := reg.startedAt(); !st.IsZero() {
		start = st
	}
	elapsed := time.Since(start)
	if err != nil && !errors.Is(err, context.Canceled) {
		return reg, 0, err
	}
	if err := os.MkdirAll(o.ResultDir, 0o755); err != nil {
		return reg, 0, fmt.Errorf("创建结果目录：%w", err)
	}
	path := filepath.Join(o.ResultDir, o.Scenario+".json")
	f, err := os.Create(path)
	if err != nil {
		return reg, 0, fmt.Errorf("创建结果文件：%w", err)
	}
	defer f.Close()
	ths := thresholdsFor(o.Scenario, o)
	failed, err := reg.writeSummary(f, o.Scenario, o.Label, elapsed, ths)
	if err != nil {
		return reg, failed, err
	}
	printSummary(reg, o.Scenario, elapsed, ths)
	return reg, failed, nil
}

// printSummary 在标准输出打印与 lib.js summary() 相同风格的概要（带标签的子指标与主要指标）。
func printSummary(reg *registry, scenario string, elapsed time.Duration, ths map[string][]string) {
	metrics := reg.snapshot(elapsed)
	names := make([]string, 0, len(metrics))
	for n := range metrics {
		if strings.Contains(n, "{") || n == "http_req_duration" || n == "http_reqs" || n == "iterations" || n == "checks" || n == "http_req_failed" || n == "dropped_iterations" || strings.HasSuffix(n, "_ms") {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	fmt.Printf("场景 %s（loadgen，用时 %v）\n", scenario, elapsed.Round(time.Millisecond))
	for _, n := range names {
		v := metrics[n].Values
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%.2f", k, v[k]))
		}
		status := "ok  "
		for _, e := range ths[n] {
			if ok, _ := evalThreshold(e, v); !ok {
				status = "FAIL"
			}
		}
		fmt.Printf("  %s %s: %s\n", status, n, strings.Join(parts, " "))
	}
	if fc := reg.failedChecks(); len(fc) > 0 {
		fmt.Printf("  失败的检查：%v\n", fc)
	}
}
