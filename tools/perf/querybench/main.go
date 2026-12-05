// querybench 在进程内直接量 `ctx.sessionQuery` 的耗时（不经 HTTP/RPC/gateway）。
//
// 为什么要单独一段：`session/list`、`session/events`、`session/search` 都会经过
// gateway（JSON 编解码 + 鉴权 + 套接字），把查询引擎本身的成本盖住了；性能基线里
// 「sessionQuery 的耗时」指的是这台引擎在真实会话库上的读数，所以这里按宿主完全
// 相同的装配方式（session + 投影 + jsonl 持久化 + sqlite 派生索引）在进程内 mount
// 一次，然后逐项计时。
//
//	go run ./tools/perf/querybench -home <ZeoKeel HOME> -session <session id> [-runs 10] [-out out.json]
//
// 计时口径：每次调用前记 performance 时间，调用返回即停；样本全量保留，median/p90
// 由 tools/perf/report.py 统一算（本工具只输出原始样本 + 一份粗算，便于单跑时看）。
//
// 注意：本工具会打开同一份会话库（读+派生索引写）。宿主进程必须先退出，否则两边
// 同时持有 jsonl 写租约/索引文件会产生等待或冲突——baseline.sh 里就是先停宿主再跑它。
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sqlite "github.com/zeokeel/zeokeel/packages/session-query/session-query-sqlite"
	jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// 每种调用跑多少次；样本原样落盘。
const (
	actionListSessions = "listSessions"
	actionReadSession  = "readSession"
	actionListEvents   = "listEvents"
	actionReadSurface  = "readSurface"
	actionSearchSess   = "searchSessions"
	actionSearchEvents = "searchEvents"
)

type sample struct {
	Action  string  `json:"action"`
	Index   int     `json:"index"`
	Ms      float64 `json:"ms"`
	Items   int     `json:"items"`
	Stage   string  `json:"stage"` // cold | warm
	Failure string  `json:"failure,omitempty"`
}

func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	return sorted[(len(sorted)-1)/2]
}

func p90(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	rank := int(float64(len(sorted))*0.9+0.9999) - 1
	if rank < 0 {
		rank = 0
	}
	if rank >= len(sorted) {
		rank = len(sorted) - 1
	}
	return sorted[rank]
}

func main() {
	home := flag.String("home", "", "ZeoKeel HOME（含 .zeokeel/sessions）")
	sessionID := flag.String("session", "", "目标会话 id（1000 条事件那个）")
	runs := flag.Int("runs", 10, "暖调用重复次数")
	out := flag.String("out", "", "可选：把 JSON 结果写到这个文件（同时打到 stdout）")
	flag.Parse()
	if *home == "" || *sessionID == "" {
		fmt.Fprintln(os.Stderr, "querybench: -home 与 -session 都是必填")
		os.Exit(2)
	}

	// 会话库根：ZEOKEEL_HOME=<dir> 时是 <dir>/sessions；只设 HOME 时是 ~/.zeokeel/sessions。
	// 两种布局都认，避免调用方还要知道宿主是怎么解析 home 的。
	sessionsRoot := filepath.Join(*home, "sessions")
	if _, err := os.Stat(sessionsRoot); err != nil {
		sessionsRoot = filepath.Join(*home, ".zeokeel", "sessions")
	}
	if _, err := os.Stat(sessionsRoot); err != nil {
		fmt.Fprintf(os.Stderr, "querybench: 找不到会话库（试过 %s 与 %s）\n", filepath.Join(*home, "sessions"), filepath.Join(*home, ".zeokeel", "sessions"))
		os.Exit(2)
	}
	indexPath := filepath.Join(*home, "perf-query-index.db")

	root := cordis.Root()
	defer func() { _ = root.DisposeAll() }()
	mounts := []struct {
		name   string
		plugin cordis.Plugin
		config map[string]any
	}{
		{"session", session.Plugin{}, nil},
		{"session-projection", sp.Plugin{}, nil},
		{"session-persistence-jsonl", jsonl.Plugin{}, map[string]any{"root": sessionsRoot}},
		// 与「启用内容搜索」的部署一致：openAt=first-search + 持久派生索引。
		// 首次 Search* 会把建库成本算进冷样本，正是我们要报的数。
		{"session-query-sqlite", &sqlite.Plugin{}, map[string]any{"path": indexPath, "openAt": "first-search"}},
	}
	for _, mount := range mounts {
		fiber, err := root.Plugin(mount.plugin, mount.config)
		if err != nil {
			fmt.Fprintf(os.Stderr, "querybench: mount %s: %v\n", mount.name, err)
			os.Exit(1)
		}
		if fiber != nil {
			if err := fiber.Error(); err != nil {
				fmt.Fprintf(os.Stderr, "querybench: activate %s: %v\n", mount.name, err)
				os.Exit(1)
			}
		}
	}
	engine, ok := root.Get(sq.Key)
	if !ok || engine == nil {
		fmt.Fprintln(os.Stderr, "querybench: sessionQuery 服务没有挂载起来")
		os.Exit(1)
	}

	id := session.SessionID(*sessionID)
	ctx := context.Background()
	samples := []sample{}

	// ---- 冷调用：本进程的第一次（派生索引尚未建好，读的是原始 jsonl 日志） ----
	cold := func(action string, fn func() (int, error)) {
		startedAt := time.Now()
		count, err := fn()
		ms := float64(time.Since(startedAt).Microseconds()) / 1000
		entry := sample{Action: action, Index: 0, Ms: ms, Items: count, Stage: "cold"}
		if err != nil {
			entry.Failure = err.Error()
		}
		samples = append(samples, entry)
	}
	var sessionCount int
	cold(actionListSessions, func() (int, error) {
		records, err := engine.ListSessions(ctx)
		sessionCount = len(records)
		return len(records), err
	})
	var eventCount int
	cold(actionReadSession, func() (int, error) {
		snapshot, err := engine.ReadSession(id)
		if snapshot != nil {
			eventCount = len(snapshot.Events)
		}
		return eventCount, err
	})
	cold(actionListEvents, func() (int, error) {
		records, err := engine.ListEvents(id)
		return len(records), err
	})
	cold(actionReadSurface, func() (int, error) {
		surface, err := engine.ReadSurface(id)
		if surface != nil {
			return 1, err
		}
		return 0, err
	})
	cold(actionSearchSess, func() (int, error) {
		page, err := engine.SearchSessions(ctx, sq.SessionSearchRequest{Query: "PERF-BASELINE"})
		if err != nil {
			return 0, err
		}
		return len(page.Items), nil
	})
	cold(actionSearchEvents, func() (int, error) {
		page, err := engine.SearchEvents(ctx, sq.SessionEventSearchRequest{SessionID: id, Query: "PERF-BASELINE"})
		if err != nil {
			return 0, err
		}
		return len(page.Items), nil
	})

	// ---- 暖调用：同一进程内重复，量稳态 ----
	warm := []struct {
		action string
		fn     func() (int, error)
	}{
		{actionListSessions, func() (int, error) {
			records, err := engine.ListSessions(ctx)
			return len(records), err
		}},
		{actionReadSession, func() (int, error) {
			snapshot, err := engine.ReadSession(id)
			if snapshot != nil {
				return len(snapshot.Events), err
			}
			return 0, err
		}},
		{actionListEvents, func() (int, error) {
			records, err := engine.ListEvents(id)
			return len(records), err
		}},
		{actionReadSurface, func() (int, error) {
			surface, err := engine.ReadSurface(id)
			if surface != nil {
				return 1, err
			}
			return 0, err
		}},
		{actionSearchSess, func() (int, error) {
			page, err := engine.SearchSessions(ctx, sq.SessionSearchRequest{Query: "PERF-BASELINE"})
			if err != nil {
				return 0, err
			}
			return len(page.Items), nil
		}},
		{actionSearchEvents, func() (int, error) {
			page, err := engine.SearchEvents(ctx, sq.SessionEventSearchRequest{SessionID: id, Query: "PERF-BASELINE"})
			if err != nil {
				return 0, err
			}
			return len(page.Items), nil
		}},
	}
	for _, entry := range warm {
		for index := 0; index < *runs; index++ {
			startedAt := time.Now()
			items, err := entry.fn()
			ms := float64(time.Since(startedAt).Microseconds()) / 1000
			row := sample{Action: entry.action, Index: index, Ms: ms, Items: items, Stage: "warm"}
			if err != nil {
				row.Failure = err.Error()
			}
			samples = append(samples, row)
		}
	}

	// 分组粗算（report.py 会用同一批样本按同样口径重算，这里只为单跑可读）。
	type summary struct {
		Action string  `json:"action"`
		Stage  string  `json:"stage"`
		N      int     `json:"n"`
		Median float64 `json:"median"`
		P90    float64 `json:"p90"`
	}
	groups := map[string][]float64{}
	order := []string{}
	for _, entry := range samples {
		if entry.Failure != "" {
			continue
		}
		key := entry.Stage + "/" + entry.Action
		if _, seen := groups[key]; !seen {
			order = append(order, key)
		}
		groups[key] = append(groups[key], entry.Ms)
	}
	summaries := make([]summary, 0, len(groups))
	for _, key := range order {
		values := groups[key]
		stage, action := "", key
		for index := 0; index < len(key); index++ {
			if key[index] == '/' {
				stage, action = key[:index], key[index+1:]
				break
			}
		}
		summaries = append(summaries, summary{Action: action, Stage: stage, N: len(values), Median: median(values), P90: p90(values)})
	}

	payload := map[string]any{
		"summary":      summaries,
		"metric":       "session-query-engine",
		"measuredAt":   time.Now().UTC().Format(time.RFC3339),
		"sessionsRoot": sessionsRoot,
		"indexPath":    indexPath,
		"sessionId":    *sessionID,
		"sessions":     sessionCount,
		"events":       eventCount,
		"runs":         *runs,
		"samples":      samples,
	}
	text, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "querybench: %v\n", err)
		os.Exit(1)
	}
	fmt.Println(string(text))
	if *out != "" {
		if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "querybench: %v\n", err)
			os.Exit(1)
		}
		if err := os.WriteFile(*out, append(text, '\n'), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "querybench: %v\n", err)
			os.Exit(1)
		}
	}
}
