package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/search"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// dictState 是本实例分词器的自定义词来源（第 13.2.1 节、ADR-057）：企业分词词典（平台设置 search.custom_words）
// 与各正式版应用的业务词。apply 把两者的并集交给 Segmenter.SetWords（词集不变时为空操作）。
type dictState struct {
	seg      *search.Segmenter
	setWords func(words []string) error // 把词集交给分词器（默认 seg.SetWords；测试替换）

	mu     sync.Mutex
	custom []string
	apps   map[string][]string // 应用 key → 业务词
	grown  map[string]bool     // 业务词比上一次增加、尚未处理的应用

	bg      sync.Mutex    // 后台重建（applyLater）的状态
	running bool          // 后台重建进行中
	again   bool          // 进行中又有变化：完成后再重建一次
	idle    chan struct{} // 本次后台重建全部完成时关闭
}

func newDictState(seg *search.Segmenter) *dictState {
	d := &dictState{seg: seg, apps: map[string][]string{}, grown: map[string]bool{}}
	d.setWords = func(words []string) error {
		_, err := seg.SetWords(words)
		return err
	}
	return d
}

func (d *dictState) setCustom(words []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.custom = words
}

// setApp 记录应用的业务词，返回是否比上一次增加了词（同时记为待处理，见 takeGrown）。
func (d *dictState) setApp(app string, words []string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	prev := d.apps[app]
	d.apps[app] = words
	for _, w := range words {
		if !slices.Contains(prev, w) {
			d.grown[app] = true
			return true
		}
	}
	return false
}

func (d *dictState) removeApp(app string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.apps, app)
	delete(d.grown, app)
}

// takeGrown 返回并清除应用 "业务词增加" 的标记。
func (d *dictState) takeGrown(app string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	g := d.grown[app]
	delete(d.grown, app)
	return g
}

// clearGrown 清除全部标记（启动时初次加载的应用不算增加）。
func (d *dictState) clearGrown() {
	d.mu.Lock()
	defer d.mu.Unlock()
	clear(d.grown)
}

func (d *dictState) words() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := append([]string{}, d.custom...)
	for _, ws := range d.apps {
		out = append(out, ws...)
	}
	return out
}

// apply 把当前词集交给分词器（变化时重建，约 1 秒）。
func (d *dictState) apply() error {
	return d.setWords(d.words())
}

// applyLater 在后台把当前词集交给分词器（重建约 1 秒，不阻塞事件分发：否则其后的测试环境与其他应用的能力注册被推迟）。
// 重建进行中再次调用时合并为完成后再重建一次，最终使用最新词集。onErr 接收重建错误。
func (d *dictState) applyLater(ctx context.Context, onErr func(err error)) {
	d.bg.Lock()
	if d.running {
		d.again = true
		d.bg.Unlock()
		return
	}
	d.running, d.idle = true, make(chan struct{})
	idle := d.idle
	d.bg.Unlock()
	run.Go(ctx, "dict.apply", func(context.Context) error {
		defer close(idle)
		done := false
		defer func() { // panic 时也结束 "进行中"，下一次变化可重新启动
			if !done {
				d.bg.Lock()
				d.running, d.again = false, false
				d.bg.Unlock()
			}
		}()
		for {
			if err := d.apply(); err != nil {
				onErr(err)
			}
			d.bg.Lock()
			if !d.again { // 判断与结束 "进行中" 在同一临界区，不丢失期间的变化
				d.running, done = false, true
				d.bg.Unlock()
				return nil
			}
			d.again = false
			d.bg.Unlock()
		}
	}, func(_ string, err error) { onErr(err) })
}

// wait 等待进行中的后台重建完成（测试用）。
func (d *dictState) wait() {
	d.bg.Lock()
	idle := d.idle
	d.bg.Unlock()
	if idle != nil {
		<-idle
	}
}

// businessWords 返回应用 DSL 中的业务词（第 13.2.1 节）：应用、对象、字段、枚举选项、流转的显示名，
// 去掉首尾空白后 2–32 个字符、含汉字、不含空白字符。排序去重。
func businessWords(a *dsl.App) []string {
	if a == nil {
		return []string{}
	}
	set := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if utf8.RuneCountInString(s) >= 2 && search.ValidCustomWord(s) && hasHan(s) {
			set[s] = true
		}
	}
	if a.Application != nil {
		add(a.Application.Metadata.Title)
	}
	var walk func(s *dsl.Schema)
	walk = func(s *dsl.Schema) {
		if s == nil {
			return
		}
		add(s.Title)
		for _, o := range s.OneOf {
			add(o.Title)
		}
		walk(s.Items)
		for _, p := range s.Properties {
			walk(p.Schema)
		}
	}
	for _, o := range a.Objects {
		add(o.Metadata.Title)
		walk(o.Spec.Schema)
		if sm := o.Spec.StateMachine; sm != nil {
			for _, t := range sm.Transitions {
				add(t.Title)
			}
		}
	}
	out := make([]string, 0, len(set))
	for w := range set {
		out = append(out, w)
	}
	sort.Strings(out)
	return out
}

func hasHan(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0
}

// customWords 读取平台设置 search.custom_words；未设置或无法解析时为空（无法解析时记录警告）。
func (w *wiring) customWords(ctx context.Context) ([]string, error) {
	var raw json.RawMessage
	err := w.platformTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		raw, err = store.GetSetting(ctx, tx, platform.SettingSearchCustomWords)
		if errors.Is(err, store.ErrNotFound) {
			raw, err = nil, nil
		}
		return err
	})
	if err != nil || len(raw) == 0 || string(raw) == "null" {
		return nil, err
	}
	l, err := platform.ParseCustomWords(raw)
	if err != nil {
		w.log().Warn("忽略无法解析的设置", "key", platform.SettingSearchCustomWords, "err", err)
		return nil, nil
	}
	return l, nil
}

// syncDict 重新读取企业分词词典并更新本实例的分词器（settings_changed、检索重建任务开始前）。
func (w *wiring) syncDict(ctx context.Context) error {
	if w.dict == nil {
		return nil
	}
	words, err := w.customWords(ctx)
	if err != nil {
		return fmt.Errorf("读取企业分词词典: %w", err)
	}
	w.dict.setCustom(words)
	if err := w.dict.apply(); err != nil {
		return fmt.Errorf("更新分词词典: %w", err)
	}
	return nil
}

// dictAppChanged 在应用快照加载或发布后在后台更新分词器（applyLater）；发布使该应用的业务词增加时入队检索重建
// （已有索引按旧分词建立，第 13.2.1 节；重建任务执行前先同步本实例分词器）。
func (w *wiring) dictAppChanged(ctx context.Context, app string, published bool) {
	if w.dict == nil {
		return
	}
	grown := w.dict.takeGrown(app)
	w.dict.applyLater(ctx, func(err error) {
		w.log().Warn("更新分词词典", "app", app, "err", err)
	})
	if !published || !grown {
		return
	}
	if err := w.enqueueAppReindex(ctx, app); err != nil {
		w.log().Warn("入队检索重建", "app", app, "err", err)
	}
}

// enqueueAppReindex 为应用入队 app.search_reindex（backfill 队列；已有排队或执行中的任务时不重复）。
func (w *wiring) enqueueAppReindex(ctx context.Context, app string) error {
	b, _ := json.Marshal(appReindexPayload{App: app})
	return w.platformTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		_, _, err := queue.Enqueue(ctx, tx, queue.NewJob{Queue: queue.QueueBackfill, Kind: platform.SearchReindexJobKind, AppKey: app,
			Payload: b, UniqueKey: platform.SearchReindexJobKind + ":" + app})
		return err
	})
}
