package search

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
)

// 全局记录搜索 platform.search（第 13.2.4 节，ADR-094）：对调用者可用的每个应用调用 <app>.search 的同一实现，
// 字段裁剪与行级过滤不变；并发上限 8、单应用 1.5 秒、总 3 秒超时，超时或出错的应用列入 skipped。不建跨应用索引。

const (
	globalConcurrency = 8
	globalPerApp      = 1500 * time.Millisecond
	globalTotal       = 3 * time.Second
)

// AppRef 是一个可检索的应用：正式版、active、调用者在其中有任一有效角色、有声明 search.fields 的对象。
type AppRef struct {
	Key     string
	Title   string
	Objects map[string]string // 对象名 → 显示名（取自快照）
}

// AppDirectory 返回调用者可检索的应用（cmd/zeokeel 用 platform 的应用访问判定与快照实现，规格 3.3 search → platform）。
type AppDirectory interface {
	SearchableApps(ctx context.Context, p *contract.Principal) ([]AppRef, error)
}

// GlobalQuery 是 platform.search 的输入。
type GlobalQuery struct {
	Query string   `json:"query"`
	Apps  []string `json:"apps,omitempty"`
	Limit int      `json:"limit,omitempty"`
}

// GlobalHit 是一条全局检索结果。
type GlobalHit struct {
	App         string    `json:"app"`
	AppTitle    string    `json:"appTitle"`
	Object      string    `json:"object"`
	ObjectTitle string    `json:"objectTitle"`
	ID          uuid.UUID `json:"id"`
	Title       string    `json:"title"`
	Snippet     string    `json:"snippet"`
	Score       float64   `json:"score"`
}

// Skipped 是没有返回结果的应用（timeout 超时，error 出错）。
type Skipped struct {
	App    string `json:"app"`
	Reason string `json:"reason"`
}

// GlobalResult 是 platform.search 的输出。
type GlobalResult struct {
	Results []GlobalHit `json:"results"`
	Partial bool        `json:"partial"`
	Skipped []Skipped   `json:"skipped"`
}

type appSearchFunc func(ctx context.Context, app string, p *contract.Principal, in Query) ([]Hit, error)

type globalSearcher struct {
	dir          AppDirectory
	search       appSearchFunc
	perApp       time.Duration
	total        time.Duration
	concurrency  int
	onAppFailure func(app string, err error)
}

type appOutcome struct {
	app  AppRef
	hits []Hit
	err  error
}

// SearchAll 执行 platform.search。
func (s *Service) SearchAll(ctx context.Context, p *contract.Principal, dir AppDirectory, in GlobalQuery) (*GlobalResult, error) {
	g := &globalSearcher{dir: dir, search: s.Search, perApp: globalPerApp, total: globalTotal, concurrency: globalConcurrency}
	return g.run(ctx, p, in)
}

func (g *globalSearcher) run(ctx context.Context, p *contract.Principal, in GlobalQuery) (*GlobalResult, error) {
	if in.Limit <= 0 {
		in.Limit = DefaultLimit
	}
	if in.Limit > MaxLimit {
		return nil, contract.Errorf(contract.CodeInvalidInput, "limit 取值 1–%d", MaxLimit)
	}
	apps, err := g.dir.SearchableApps(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("读取可检索的应用: %w", err)
	}
	apps = slices.Clone(apps) // 下面原地过滤，不改动目录返回的切片
	if p.Channel.External() { // 令牌调用：只检索 scope 覆盖的应用（app:<key>:read 或更高，第 8.2 节，ADR-523）
		apps = slices.DeleteFunc(apps, func(a AppRef) bool { return !contract.ScopeSatisfied(p.Scopes, []string{"app:" + a.Key + ":read"}) })
	}
	if len(in.Apps) > 0 { // apps 只能缩小范围
		apps = slices.DeleteFunc(apps, func(a AppRef) bool { return !slices.Contains(in.Apps, a.Key) })
	}
	res := &GlobalResult{Results: []GlobalHit{}, Skipped: []Skipped{}}
	if len(apps) == 0 {
		return res, nil
	}
	ctx, cancel := context.WithTimeout(ctx, g.total)
	defer cancel()
	sem := make(chan struct{}, max(g.concurrency, 1))
	out := make(chan appOutcome, len(apps))
	for _, a := range apps {
		run.Go(ctx, "platform.search:"+a.Key, func(ctx context.Context) error {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				out <- appOutcome{app: a, err: ctx.Err()}
				return nil
			}
			defer func() { <-sem }()
			actx, acancel := context.WithTimeout(ctx, g.perApp)
			defer acancel()
			hits, err := g.search(actx, a.Key, p, Query{Query: in.Query, Limit: in.Limit})
			if err == nil && actx.Err() != nil {
				err = actx.Err()
			}
			out <- appOutcome{app: a, hits: hits, err: err}
			return nil
		}, func(name string, err error) { out <- appOutcome{app: a, err: err} })
	}
	done := map[string]bool{}
	var firstErr error
collect:
	for range apps {
		select {
		case o := <-out:
			done[o.app.Key] = true
			if o.err != nil {
				if ce, ok := o.err.(*contract.Error); ok && ce.Code == contract.CodeInvalidInput {
					firstErr = ce // 关键词本身无效：各应用一致，直接返回
				}
				res.Skipped = append(res.Skipped, Skipped{App: o.app.Key, Reason: skipReason(o.err)})
				if g.onAppFailure != nil {
					g.onAppFailure(o.app.Key, o.err)
				}
				continue
			}
			for _, h := range o.hits {
				res.Results = append(res.Results, GlobalHit{App: o.app.Key, AppTitle: o.app.Title, Object: h.Object,
					ObjectTitle: cmp.Or(o.app.Objects[h.Object], h.Object), ID: h.ID, Title: h.Title, Snippet: h.Snippet, Score: h.Score})
			}
		case <-ctx.Done():
			break collect
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}
	for _, a := range apps {
		if !done[a.Key] {
			res.Skipped = append(res.Skipped, Skipped{App: a.Key, Reason: "timeout"})
		}
	}
	res.Partial = len(res.Skipped) > 0
	slices.SortStableFunc(res.Skipped, func(a, b Skipped) int { return cmp.Compare(a.App, b.App) })
	// 各应用的分数都是同一种 ts_rank，可以直接比较；同分按应用、记录 ID 稳定排序
	slices.SortStableFunc(res.Results, func(a, b GlobalHit) int {
		if c := cmp.Compare(b.Score, a.Score); c != 0 {
			return c
		}
		if c := cmp.Compare(a.App, b.App); c != 0 {
			return c
		}
		return cmp.Compare(a.ID.String(), b.ID.String())
	})
	if len(res.Results) > in.Limit {
		res.Results = res.Results[:in.Limit]
	}
	return res, nil
}

func skipReason(err error) string {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "timeout"
	}
	return "error"
}

var (
	globalInputSchema = json.RawMessage(fmt.Sprintf(`{
  "type": "object",
  "properties": {
    "query": {"type": "string", "minLength": 1, "maxLength": %d, "description": "关键词；中文按词切分，多个词之间为 AND"},
    "apps": {"type": "array", "maxItems": 50, "items": {"type": "string", "pattern": "^[a-z][a-z0-9]{1,23}$"}, "description": "可选：只在这些应用中检索（应用 key）"},
    "limit": {"type": "integer", "minimum": 1, "maximum": %d, "description": "返回条数，默认 %d"}
  },
  "required": ["query"],
  "additionalProperties": false
}`, MaxQueryRunes, MaxLimit, DefaultLimit))
	globalOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "results": {
      "type": "array",
      "items": {
        "type": "object",
        "properties": {
          "app": {"type": "string"}, "appTitle": {"type": "string"},
          "object": {"type": "string"}, "objectTitle": {"type": "string"},
          "id": {"type": "string", "format": "uuid"},
          "title": {"type": "string"},
          "snippet": {"type": "string", "description": "命中片段，命中词用【】标记"},
          "score": {"type": "number"}
        },
        "required": ["app", "object", "id", "title", "snippet", "score"]
      }
    },
    "partial": {"type": "boolean", "description": "有应用超时或出错，结果可能不完整"},
    "skipped": {"type": "array", "items": {"type": "object", "properties": {"app": {"type": "string"}, "reason": {"type": "string", "enum": ["timeout", "error"]}}}}
  },
  "required": ["results", "partial", "skipped"]
}`)
)

// PlatformSpecs 返回 platform.search（第 10.13 节，ADR-094）：已登录用户；能力级授权由平台授权器完成（RequireLoggedIn），
// 应用范围由 dir 决定，各应用内的字段与行级过滤同 <app>.search。dir 为空时不提供该能力。
func (s *Service) PlatformSpecs(dir AppDirectory) []contract.CapabilitySpec {
	if dir == nil {
		return nil
	}
	return []contract.CapabilitySpec{{
		ID: "platform.search", Scope: contract.ScopePlatform, Kind: contract.KindQuery, Verb: contract.VerbOther,
		Title: "全局搜索",
		Description: "在我能访问的所有应用中按关键词检索记录，按相关度合并排序，返回应用、对象、记录 ID、标题与命中片段。" +
			"只检索当前用户在各应用中可读的字段和可见的记录；个别应用超时或出错时 partial 为 true，并在 skipped 中列出。",
		Input: globalInputSchema, Output: globalOutputSchema,
		Examples: []contract.Example{
			{Title: "找合同", Input: json.RawMessage(`{"query":"服务器采购合同","limit":10}`)},
			{Title: "只在两个应用中找", Input: json.RawMessage(`{"query":"华东","apps":["crm","oa"]}`)},
		},
		Risk: contract.RiskLow, Confirm: contract.ConfirmNone, Scopes: []string{"platform:read"},
		RateClass: contract.RateHeavy, Tier: contract.TierCore,
		Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceStatic,
		Handler: func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			var q GlobalQuery
			if err := json.Unmarshal(c.Args, &q); err != nil {
				return nil, contract.Wrap(contract.CodeInvalidInput, err, "参数格式错误")
			}
			res, err := s.SearchAll(ctx, c.Principal, dir, q)
			if err != nil {
				return nil, err
			}
			return &contract.Result{Value: res}, nil
		},
	}}
}
