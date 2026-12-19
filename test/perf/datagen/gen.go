package main

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	irun "github.com/zeokeel/zeokeel/internal/run"
)

// PerfObject 是压测应用中的业务对象名。
const PerfObject = "item"

// PerfRole 是压测用户在每个应用中的角色（读写全部 item）。
const PerfRole = "member"

// PerfDSL 返回压测应用的 DSL：Application（MCP 阶段 write，渐进暴露）、对象 item（常用逻辑类型与两个索引，
// query 场景按 status 过滤、按 due_date 排序命中索引）与角色 member。appID 是首次发布时生成的应用稳定 ID。
// 组名写占位组名，保存草稿时由平台改写为本部署组名（第 5.2.4 节）。
func PerfDSL(key, appID string) string {
	return fmt.Sprintf(`apiVersion: zeokeel.com/v1
kind: Application
metadata:
  name: %[1]s
  id: %[2]s
  title: 压测应用 %[1]s
spec:
  timezone: Asia/Shanghai
  mcp:
    stage: write
    exposure: progressive
---
apiVersion: zeokeel.com/v1
kind: Object
metadata:
  name: item
  title: 工单
  description: 压测数据
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 名称, maxLength: 200}
      code: {type: string, title: 编号, maxLength: 50}
      status:
        type: string
        title: 状态
        default: open
        oneOf:
          - {const: open, title: 待处理}
          - {const: doing, title: 处理中}
          - {const: done, title: 已完成}
          - {const: closed, title: 已关闭}
      amount: {type: string, title: 金额, x-zeokeel-type: money}
      qty: {type: integer, title: 数量}
      due_date: {type: string, format: date, title: 截止日期}
      note: {type: string, title: 备注, maxLength: 2000}
  indexes:
    - fields: [status, due_date]
    - fields: [code]
---
apiVersion: zeokeel.com/v1
kind: Role
metadata:
  name: member
  title: 成员
spec:
  permissions:
    - objects: [item]
      actions: [read, create, update, delete, history]
`, key, appID)
}

// Config 是数据规模与行为参数。
type Config struct {
	Apps       int    // 应用数（第 18 章 M4 验收：50）
	Users      int    // 用户数（5000）
	RowsPerApp int    // 每个应用的 item 记录数
	Workers    int    // 并发数
	KeyPrefix  string // 应用 key 前缀，key = 前缀 + 两位序号
	UserPrefix string // 用户名前缀，用户名 = 前缀 + 五位序号
	Password   string // 压测用户的初始密码
	Group      string // 压测用户所在的用户组（角色绑定到该组）
	MCP        bool   // 创建服务账号客户端并为每个应用签发 MCP 令牌
	Samples    int    // 清单中每个应用的样本记录 ID 数
	// RateLimitRead / RateLimitWrite > 0 时把平台设置 ratelimit.read_rps / write_rps 改为该值（第 8.12 节，按用户计，
	// 默认读 20、写 5 次/秒）：数据生成与 MCP 场景都只用少数几个身份，不提高时压测工具本身会被限流。
	RateLimitRead  float64
	RateLimitWrite float64
	// PollInterval 是等待建库与迁移完成的轮询间隔；PollTimeout 是单个应用的等待上限。
	PollInterval time.Duration
	PollTimeout  time.Duration
}

// AppKeys 返回全部应用 key。
func (c Config) AppKeys() []string {
	out := make([]string, c.Apps)
	for i := range out {
		out[i] = fmt.Sprintf("%s%02d", c.KeyPrefix, i+1)
	}
	return out
}

// Usernames 返回全部压测用户名。
func (c Config) Usernames() []string {
	out := make([]string, c.Users)
	for i := range out {
		out[i] = fmt.Sprintf("%s%05d", c.UserPrefix, i+1)
	}
	return out
}

// Manifest 是生成结果，供 k6 脚本读取（MANIFEST 环境变量）。
type Manifest struct {
	BaseURL     string        `json:"baseUrl"`
	Origin      string        `json:"origin"`
	Users       []string      `json:"users"`
	Password    string        `json:"password"`
	Object      string        `json:"object"`
	Apps        []ManifestApp `json:"apps"`
	GeneratedAt time.Time     `json:"generatedAt"`
}

// ManifestApp 是一个压测应用。
type ManifestApp struct {
	Key       string   `json:"key"`
	Object    string   `json:"object"`
	SampleIDs []string `json:"sampleIds"`
	MCPToken  string   `json:"mcpToken,omitempty"`
	Rows      int      `json:"rows"`
}

// Seeder 为应用 key 补足 n 条 item 记录（已有 existing 条）。
type Seeder interface {
	Seed(ctx context.Context, key string, existing, n int) error
}

// Generate 按 cfg 在部署中造数据（幂等：已有的用户、组、应用沿用，记录只补足差额），返回清单。
func Generate(ctx context.Context, c *Client, cfg Config, seeder Seeder) (*Manifest, error) {
	if cfg.Workers <= 0 {
		cfg.Workers = 8
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = time.Second
	}
	if cfg.PollTimeout <= 0 {
		cfg.PollTimeout = 10 * time.Minute
	}
	for key, v := range map[string]float64{"ratelimit.read_rps": cfg.RateLimitRead, "ratelimit.write_rps": cfg.RateLimitWrite} {
		if v > 0 {
			if err := c.Call(ctx, "platform.settings.update", map[string]any{"key": key, "value": v}, nil); err != nil {
				return nil, fmt.Errorf("修改 %s：%w", key, err)
			}
		}
	}
	groupID, err := ensureGroup(ctx, c, cfg.Group)
	if err != nil {
		return nil, err
	}
	userIDs, err := ensureUsers(ctx, c, cfg)
	if err != nil {
		return nil, err
	}
	var svc struct {
		ID            string `json:"id"`
		ServiceUserID string `json:"serviceUserId"`
	}
	var akey *AssertionKey
	var issuer string
	if cfg.MCP {
		if akey, err = NewAssertionKey(); err != nil {
			return nil, err
		}
		if issuer, err = c.Issuer(ctx); err != nil {
			return nil, err
		}
		args := map[string]any{"kind": "service", "name": "perf-mcp-" + time.Now().Format("20060102150405"), "jwks": akey.JWKS()}
		if err := c.Call(ctx, "platform.oauth.client.create", args, &svc); err != nil {
			return nil, fmt.Errorf("创建服务账号客户端：%w", err)
		}
		if svc.ServiceUserID == "" { // 确认后执行的结果只保存标识性字段（第 10.7 节）
			if err := c.Call(ctx, "platform.oauth.client.get", map[string]any{"id": svc.ID}, &svc); err != nil {
				return nil, fmt.Errorf("读取服务账号客户端：%w", err)
			}
		}
		if svc.ServiceUserID == "" {
			return nil, fmt.Errorf("服务账号客户端 %s 没有服务用户", svc.ID)
		}
		userIDs = append(userIDs, svc.ServiceUserID)
	}
	for i := 0; i < len(userIDs); i += 100 {
		chunk := userIDs[i:min(i+100, len(userIDs))]
		if err := c.Call(ctx, "platform.group.add_member", map[string]any{"id": groupID, "userIds": chunk}, nil); err != nil {
			return nil, fmt.Errorf("加入用户组：%w", err)
		}
	}
	m := &Manifest{BaseURL: c.Base, Origin: c.Origin, Users: cfg.Usernames(), Password: cfg.Password, Object: PerfObject, GeneratedAt: time.Now().UTC()}
	m.Apps = make([]ManifestApp, cfg.Apps)
	err = forEach(ctx, cfg.AppKeys(), min(cfg.Workers, 8), func(ctx context.Context, i int, key string) error {
		if err := ensureApp(ctx, c, cfg, key, groupID); err != nil {
			return fmt.Errorf("应用 %s：%w", key, err)
		}
		n, err := countItems(ctx, c, key)
		if err != nil {
			return err
		}
		if n < cfg.RowsPerApp {
			if err := seeder.Seed(ctx, key, n, cfg.RowsPerApp-n); err != nil {
				return fmt.Errorf("应用 %s 写入记录：%w", key, err)
			}
		}
		app := ManifestApp{Key: key, Object: PerfObject, Rows: max(n, cfg.RowsPerApp)}
		if app.SampleIDs, err = sampleIDs(ctx, c, key, cfg.Samples); err != nil {
			return err
		}
		m.Apps[i] = app
		return nil
	})
	if err != nil {
		return nil, err
	}
	if cfg.MCP {
		// MCP 令牌有效期 10 分钟：全部应用造完数后统一签发，避免先造完的应用的令牌在压测开始前过期
		for i := range m.Apps {
			key := m.Apps[i].Key
			if m.Apps[i].MCPToken, err = c.TokenWithAssertion(ctx, svc.ID, akey, issuer, c.Origin+"/mcp/apps/"+key, "app:"+key+":write"); err != nil {
				return nil, fmt.Errorf("应用 %s 的 MCP 令牌：%w", key, err)
			}
		}
	}
	return m, nil
}

func isCode(err error, code string) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Code == code
}

func ensureGroup(ctx context.Context, c *Client, name string) (string, error) {
	var list struct {
		Items []struct{ ID, Name string } `json:"items"`
	}
	if err := c.Call(ctx, "platform.group.list", map[string]any{"query": name, "limit": 200}, &list); err != nil {
		return "", fmt.Errorf("查询用户组：%w", err)
	}
	for _, g := range list.Items {
		if g.Name == name {
			return g.ID, nil
		}
	}
	var g struct{ ID string }
	if err := c.Call(ctx, "platform.group.create", map[string]any{"name": name, "description": "压测用户"}, &g); err != nil {
		return "", fmt.Errorf("创建用户组：%w", err)
	}
	return g.ID, nil
}

// listUsers 返回用户名前缀为 prefix 的已有用户（username → id），按 nextCursor 翻页。
func listUsers(ctx context.Context, c *Client, prefix string) (map[string]string, error) {
	out := map[string]string{}
	cursor := ""
	for {
		args := map[string]any{"query": prefix, "limit": 200}
		if cursor != "" {
			args["cursor"] = cursor
		}
		var page struct {
			Items      []struct{ ID, Username string } `json:"items"`
			NextCursor string                          `json:"nextCursor"`
		}
		if err := c.Call(ctx, "platform.user.list", args, &page); err != nil {
			return nil, fmt.Errorf("查询用户：%w", err)
		}
		for _, u := range page.Items {
			if strings.HasPrefix(u.Username, prefix) {
				out[u.Username] = u.ID
			}
		}
		if page.NextCursor == "" || len(page.Items) == 0 {
			return out, nil
		}
		cursor = page.NextCursor
	}
}

// ensureUsers 创建缺少的压测用户，返回全部压测用户 ID（按用户名排序）。
func ensureUsers(ctx context.Context, c *Client, cfg Config) ([]string, error) {
	existing, err := listUsers(ctx, c, cfg.UserPrefix)
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, u := range cfg.Usernames() {
		if _, ok := existing[u]; !ok {
			missing = append(missing, u)
		}
	}
	var mu sync.Mutex
	err = forEach(ctx, missing, cfg.Workers, func(ctx context.Context, _ int, u string) error {
		var out struct{ ID string }
		err := c.Call(ctx, "platform.user.create", map[string]any{"username": u, "displayName": "压测用户 " + u, "password": cfg.Password}, &out)
		if err != nil && !isCode(err, "conflict") {
			return fmt.Errorf("创建用户 %s：%w", u, err)
		}
		if out.ID != "" {
			mu.Lock()
			existing[u] = out.ID
			mu.Unlock()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(existing) < cfg.Users { // 并发冲突（其他进程同时创建）时重新查询
		if existing, err = listUsers(ctx, c, cfg.UserPrefix); err != nil {
			return nil, err
		}
	}
	ids := make([]string, 0, cfg.Users)
	for _, u := range cfg.Usernames() {
		if id, ok := existing[u]; ok {
			ids = append(ids, id)
		}
	}
	if len(ids) != cfg.Users {
		return nil, fmt.Errorf("只找到 %d/%d 个压测用户", len(ids), cfg.Users)
	}
	return ids, nil
}

var reAppID = regexp.MustCompile(`app_[0-9A-HJKMNP-TV-Z]{26}`)

// ensureApp 创建应用（第 6.19.1 节）、等待建库完成、发布压测 DSL 并等待迁移完成，把角色 member 绑定到用户组。
func ensureApp(ctx context.Context, c *Client, cfg Config, key, groupID string) error {
	var app struct{ Status string }
	err := c.Call(ctx, "platform.app.get", map[string]any{"key": key}, &app)
	if isCode(err, "not_found") {
		err = c.Call(ctx, "platform.app.create", map[string]any{"key": key, "name": "压测应用 " + key}, &app)
	}
	if err != nil {
		return err
	}
	if err := poll(ctx, cfg, "建库", func() (bool, error) {
		if err := c.Call(ctx, "platform.app.get", map[string]any{"key": key}, &app); err != nil {
			return false, err
		}
		return app.Status == "active", nil
	}); err != nil {
		return err
	}
	// 建库完成后各实例异步注册应用能力（快照替换事件）：注册前 dsl.get 返回 not_found，轮询等待。
	var cur struct{ Source string }
	if err := poll(ctx, cfg, "应用 "+key+" 的能力注册", func() (bool, error) {
		err := c.Call(ctx, key+".dsl.get", map[string]any{}, &cur)
		if isCode(err, "not_found") {
			return false, nil
		}
		return err == nil, err
	}); err != nil {
		return fmt.Errorf("读取 DSL：%w", err)
	}
	if !strings.Contains(cur.Source, "name: "+PerfObject+"\n") {
		appID := reAppID.FindString(cur.Source)
		if appID == "" {
			return fmt.Errorf("当前 DSL 中没有 Application ID")
		}
		var saved struct {
			ContentHash string `json:"contentHash"`
			Valid       bool   `json:"valid"`
			Diagnostics []any  `json:"diagnostics"`
		}
		if err := c.Call(ctx, key+".dsl.draft.save", map[string]any{"source": PerfDSL(key, appID)}, &saved); err != nil {
			return fmt.Errorf("保存草稿：%w", err)
		}
		if !saved.Valid {
			return fmt.Errorf("压测 DSL 校验失败：%v", saved.Diagnostics)
		}
		var pub struct {
			MigrationID string `json:"migrationId"`
		}
		if err := c.Call(ctx, key+".dsl.publish", map[string]any{"contentHash": saved.ContentHash}, &pub); err != nil {
			return fmt.Errorf("发布：%w", err)
		}
		if pub.MigrationID == "" { // 经确认执行时结果只保存标识性字段（第 10.7 节），取最近的一次迁移
			var list struct {
				Items []struct {
					ID string `json:"id"`
				} `json:"items"`
			}
			if err := c.Call(ctx, key+".migration.list", map[string]any{"limit": 1}, &list); err != nil {
				return fmt.Errorf("查询迁移列表：%w", err)
			}
			if len(list.Items) == 0 {
				return fmt.Errorf("发布后没有迁移记录")
			}
			pub.MigrationID = list.Items[0].ID
		}
		if err := poll(ctx, cfg, "迁移", func() (bool, error) {
			var mig struct {
				Status string  `json:"status"`
				Error  *string `json:"error"`
			}
			if err := c.Call(ctx, key+".migration.get", map[string]any{"id": pub.MigrationID}, &mig); err != nil {
				return false, fmt.Errorf("查询迁移 %q：%w", pub.MigrationID, err)
			}
			switch mig.Status {
			case "completed":
				return true, nil
			case "failed", "aborted", "paused":
				return false, fmt.Errorf("迁移 %s 状态 %s：%v", pub.MigrationID, mig.Status, deref(mig.Error))
			}
			return false, nil
		}); err != nil {
			return err
		}
	}
	// 迁移完成后各实例异步加载新快照（快照替换事件）：加载前压测对象的能力不存在、角色也还没有，轮询等待。
	if err := poll(ctx, cfg, "应用 "+key+" 的能力加载", func() (bool, error) {
		_, err := countItems(ctx, c, key)
		if isCode(err, "not_found") {
			return false, nil
		}
		return err == nil, err
	}); err != nil {
		return err
	}
	return c.Call(ctx, key+".role.bind", map[string]any{"role": PerfRole, "subjectType": "group", "subjectId": groupID}, nil)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func poll(ctx context.Context, cfg Config, what string, done func() (bool, error)) error {
	deadline := time.Now().Add(cfg.PollTimeout)
	for {
		ok, err := done()
		if err != nil || ok {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待%s超时（%v）", what, cfg.PollTimeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(cfg.PollInterval):
		}
	}
}

func countItems(ctx context.Context, c *Client, key string) (int, error) {
	var out struct {
		Items []map[string]any `json:"items"`
	}
	if err := c.Call(ctx, key+"."+PerfObject+".aggregate", map[string]any{"metrics": []map[string]any{{"fn": "count", "as": "n"}}}, &out); err != nil {
		return 0, fmt.Errorf("统计记录数：%w", err)
	}
	if len(out.Items) == 0 {
		return 0, nil
	}
	n, _ := out.Items[0]["n"].(float64)
	return int(n), nil
}

func sampleIDs(ctx context.Context, c *Client, key string, n int) ([]string, error) {
	if n <= 0 {
		return []string{}, nil
	}
	var out struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := c.Call(ctx, key+"."+PerfObject+".query", map[string]any{"fields": []string{"name"}, "limit": min(n, 200)}, &out); err != nil {
		return nil, fmt.Errorf("读取样本记录：%w", err)
	}
	ids := make([]string, 0, len(out.Items))
	for _, it := range out.Items {
		ids = append(ids, it.ID)
	}
	sort.Strings(ids)
	return ids, nil
}

// HTTPSeeder 通过 <app>.item.create 能力并发写入记录（走完整写入管道，速度受写入吞吐限制）。
type HTTPSeeder struct {
	Client  *Client
	Workers int
}

// Seed 实现 Seeder。
func (s *HTTPSeeder) Seed(ctx context.Context, key string, existing, n int) error {
	idx := make([]int, n)
	for i := range idx {
		idx[i] = existing + i + 1
	}
	return forEach(ctx, idx, max(s.Workers, 1), func(ctx context.Context, _ int, i int) error {
		return s.Client.Call(ctx, key+"."+PerfObject+".create", ItemRecord(i), nil)
	})
}

var statuses = []string{"open", "doing", "done", "closed"}

// ItemRecord 返回第 i 条记录的字段（确定性，便于复现）。
func ItemRecord(i int) map[string]any {
	r := rand.New(rand.NewPCG(uint64(i), 42))
	return map[string]any{
		"name":     fmt.Sprintf("工单 %07d", i),
		"code":     fmt.Sprintf("C%07d", i),
		"status":   statuses[r.IntN(len(statuses))],
		"amount":   fmt.Sprintf("%d.%02d", r.IntN(100000), r.IntN(100)),
		"qty":      r.IntN(1000),
		"due_date": time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, r.IntN(730)).Format(time.DateOnly),
		"note":     strings.Repeat("压测备注 ", 1+r.IntN(10)),
	}
}

// forEach 以 workers 个并发对 items 执行 fn；第一个错误取消其余并返回。
func forEach[T any](ctx context.Context, items []T, workers int, fn func(ctx context.Context, i int, item T) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan int)
	var (
		wg       sync.WaitGroup
		once     sync.Once
		firstErr error
	)
	for w := 0; w < max(workers, 1); w++ {
		wg.Add(1)
		goWorker(ctx, func() {
			defer wg.Done()
			for i := range jobs {
				if err := fn(ctx, i, items[i]); err != nil {
					once.Do(func() { firstErr = err; cancel() })
				}
			}
		})
	}
	for i := range items {
		select {
		case jobs <- i:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
	}
	close(jobs)
	wg.Wait()
	if firstErr == nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return firstErr
}

func goWorker(ctx context.Context, f func()) {
	irun.Go(ctx, "datagen-worker", func(context.Context) error { f(); return nil }, nil)
}
