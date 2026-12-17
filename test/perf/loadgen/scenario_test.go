package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeServer 与 test/perf/k6/smoke/run.mjs 的假服务端遵循同一份接口约定（Origin、会话 Cookie、Content-Type、MCP 头、
// 能力入参），用于对照 k6 脚本检查本驱动发出的请求。
type fakeServer struct {
	origin    string
	mu        sync.Mutex
	created   int
	stamp     string
	xffSeen   map[string]bool
	confirmed int
	pages     int
}

var reStamp = regexp.MustCompile(`title: 工单 (压测 \d+)`)

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reply := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	isJSON := r.Header.Get("Content-Type") == "application/json"
	var body map[string]any
	if r.Method == http.MethodPost {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	switch {
	case r.URL.Path == "/auth/login":
		if r.Header.Get("Origin") != f.origin || !isJSON {
			reply(403, map[string]any{"code": "forbidden"})
			return
		}
		if x := r.Header.Get("X-Forwarded-For"); x != "" {
			f.mu.Lock()
			f.xffSeen[x] = true
			f.mu.Unlock()
		}
		http.SetCookie(w, &http.Cookie{Name: "__Host-zeokeel_sid", Value: fmt.Sprintf("sid-%v", body["username"]), Path: "/", Secure: true, HttpOnly: true})
		reply(200, map[string]any{})
	case strings.HasPrefix(r.URL.Path, "/api/"):
		c, err := r.Cookie("__Host-zeokeel_sid")
		if r.Header.Get("Origin") != f.origin || err != nil || !strings.HasPrefix(c.Value, "sid-") {
			reply(401, map[string]any{"code": "unauthenticated"})
			return
		}
		if r.URL.Path == "/api/capabilities" {
			f.mu.Lock()
			title := "查询工单"
			if f.stamp != "" {
				title = "查询工单 " + f.stamp
			}
			f.mu.Unlock()
			reply(200, map[string]any{"items": []any{map[string]any{"title": title}}})
			return
		}
		if r.Method != http.MethodPost || !isJSON {
			reply(400, map[string]any{"code": "invalid_input"})
			return
		}
		capID := strings.TrimPrefix(r.URL.Path, "/api/call/")
		parts := strings.SplitN(capID, ".", 2)
		verb := ""
		if len(parts) == 2 {
			verb = strings.TrimPrefix(parts[1], "item.")
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case capID == "platform.confirmation.decide":
			f.confirmed++
			reply(200, map[string]any{"id": body["id"], "status": "executed"})
		case verb == "get":
			if body["id"] == nil {
				reply(400, map[string]any{"code": "invalid_input"})
				return
			}
			reply(200, map[string]any{"id": body["id"], "row_version": 1})
		case verb == "query":
			lim, _ := body["limit"].(float64)
			if lim <= 0 || lim > 50 || body["filter"] == nil {
				reply(400, map[string]any{"code": "invalid_input"})
				return
			}
			if c, _ := body["cursor"].(string); c != "" {
				f.pages++
				if c != "c1" {
					reply(400, map[string]any{"code": "invalid_input"})
					return
				}
				reply(200, map[string]any{"items": []any{map[string]any{"id": "r2", "row_version": 1}}, "hasMore": false})
				return
			}
			reply(200, map[string]any{"items": []any{map[string]any{"id": "r1", "row_version": 2}}, "hasMore": true, "nextCursor": "c1"})
		case verb == "create":
			if body["name"] == nil || body["due_date"] == nil {
				reply(400, map[string]any{"code": "validation_failed"})
				return
			}
			f.created++
			reply(200, map[string]any{"id": fmt.Sprintf("n%d", f.created), "row_version": 1})
		case verb == "update":
			rv, _ := body["row_version"].(float64)
			if body["id"] == nil || rv == 0 {
				reply(400, map[string]any{"code": "invalid_input"})
				return
			}
			reply(200, map[string]any{"id": body["id"], "row_version": rv + 1})
		case verb == "dsl.get":
			reply(200, map[string]any{"source": "kind: Object\nmetadata:\n  name: item\n  id: obj_01M9NQSHET71R03YPEHJHKZ3WY\n  title: 工单\n"})
		case verb == "dsl.draft.save":
			src, _ := body["source"].(string)
			m := reStamp.FindStringSubmatch(src)
			if m == nil {
				reply(200, map[string]any{"valid": false})
				return
			}
			f.stamp = m[1]
			reply(200, map[string]any{"valid": true, "contentHash": "h"})
		case verb == "dsl.publish":
			reply(428, map[string]any{"code": "confirmation_required", "confirmationId": "c1"})
		default:
			reply(404, map[string]any{"code": "not_found", "message": capID})
		}
	case strings.HasPrefix(r.URL.Path, "/mcp/apps/"):
		if r.Header.Get("Authorization") == "" || r.Header.Get("MCP-Protocol-Version") == "" || !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			w.WriteHeader(400)
			return
		}
		params, _ := body["params"].(map[string]any)
		name, _ := params["name"].(string)
		if body["method"] == "tools/call" && !regexp.MustCompile(`^item_(query|get)$`).MatchString(name) {
			reply(200, map[string]any{"jsonrpc": "2.0", "id": body["id"], "error": map[string]any{"code": -32602}})
			return
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": body["id"], "result": map[string]any{"tools": []any{}}})
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "event: message\ndata: %s\n\n", b)
	default:
		w.WriteHeader(404)
	}
}

func smokeManifest(t *testing.T) *Manifest {
	t.Helper()
	m, err := loadManifest(filepath.Join("..", "k6", "smoke", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// 每个场景在假服务端上短时运行：没有失败的检查与请求，阈值引用的每个子指标都有样本，结果 JSON 写入目录。
func TestScenariosAgainstFakeServer(t *testing.T) {
	m := smokeManifest(t)
	for _, name := range []string{"read", "write", "concurrent", "mcp", "snapshot"} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeServer{origin: m.Origin, xffSeen: map[string]bool{}}
			srv := httptest.NewServer(fake)
			defer srv.Close()
			dir := t.TempDir()
			o := Options{
				Scenario: name, Base: srv.URL, Origin: m.Origin, ResultDir: dir, Label: "test",
				Rate: 100, Duration: 400 * time.Millisecond, PreVUs: 5, MaxVUs: 20, GetShare: 0.5,
				Online: 6, Ramp: 50 * time.Millisecond, SessionIters: 3, ThinkMin: time.Millisecond, ThinkMax: 2 * time.Millisecond,
				XFF: true, AdminUser: "admin", AdminPassword: "admin-pass", PublishApps: 2, PollInterval: time.Millisecond,
			}
			reg, failed, err := Run(context.Background(), m, o)
			if err != nil {
				t.Fatal(err)
			}
			if reg.checkFails() != 0 {
				t.Errorf("检查失败 %d 次：%v", reg.checkFails(), reg.failedChecks())
			}
			if reg.httpFails() != 0 {
				t.Errorf("请求失败 %d 次", reg.httpFails())
			}
			if failed != 0 {
				t.Errorf("未通过阈值 %d 个", failed)
			}
			b, err := os.ReadFile(filepath.Join(dir, name+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var out struct {
				Scenario string                     `json:"scenario"`
				Metrics  map[string]json.RawMessage `json:"metrics"`
			}
			if err := json.Unmarshal(b, &out); err != nil || out.Scenario != name {
				t.Fatalf("结果文件不对：%v %s", err, b)
			}
			for metric := range thresholdsFor(name, o) {
				if _, ok := out.Metrics[metric]; !ok {
					t.Errorf("阈值指标 %s 没有样本", metric)
				}
			}
			if name == "concurrent" && len(fake.xffSeen) < 2 {
				t.Errorf("XFF 应按 VU 区分，实际 %v", fake.xffSeen)
			}
			if name == "snapshot" && fake.confirmed != 2 {
				t.Errorf("发布确认次数 = %d，期望 2", fake.confirmed)
			}
		})
	}
}

// concurrent 场景轮转用户：第 v 个 VU 依次使用用户 v、v+ONLINE…（与 concurrent.js 相同）。
func TestRotateUser(t *testing.T) {
	if got := rotateUser(3, 500, 0, 20); got != 2 {
		t.Errorf("首次登录用户序号 = %d", got)
	}
	if got := rotateUser(3, 500, 40, 20); got != 1002 {
		t.Errorf("第 41 次迭代用户序号 = %d", got)
	}
}

func TestParseRPC(t *testing.T) {
	if m := parseRPC([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`)); m == nil {
		t.Error("JSON 响应应可解析")
	}
	if m := parseRPC([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\"error\":{\"code\":1}}\n\n")); m == nil || m.Error == nil {
		t.Error("SSE 响应应可解析出错误")
	}
	if m := parseRPC([]byte("garbage")); m != nil {
		t.Error("非法响应应返回 nil")
	}
}

// big-table 场景的 keyset 分页：query 之后沿 nextCursor 继续翻页（标签 query_next），没有更多时停止。
func TestReadQueryPages(t *testing.T) {
	m := smokeManifest(t)
	fake := &fakeServer{origin: m.Origin, xffSeen: map[string]bool{}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	o := Options{Scenario: "read", Base: srv.URL, ResultDir: t.TempDir(), Rate: 50, Duration: 200 * time.Millisecond, PreVUs: 2, MaxVUs: 5, GetShare: 0.0001, QueryPages: 3}
	reg, _, err := Run(context.Background(), m, o) // 几乎没有 get，get 的阈值没有样本，不看阈值
	if err != nil || reg.checkFails() != 0 || reg.httpFails() != 0 {
		t.Fatalf("err=%v checks=%v", err, reg.failedChecks())
	}
	snap := reg.snapshot(time.Second)
	q, next := snap["http_reqs{cap:query}"], snap["http_reqs{cap:query_next}"]
	if q == nil || next == nil || next.Values["count"] != q.Values["count"] {
		t.Fatalf("每次 query 应翻页一次（第二页 hasMore=false）：query=%v next=%v", q, next)
	}
	if fake.pages == 0 {
		t.Error("没有带 cursor 的请求")
	}
}

// -prelogin：预分配的 VU 在计时前登录，登录请求不计入结果。
func TestPreLoginExcluded(t *testing.T) {
	m := smokeManifest(t)
	srv := httptest.NewServer(&fakeServer{origin: m.Origin, xffSeen: map[string]bool{}})
	defer srv.Close()
	o := Options{Scenario: "read", Base: srv.URL, ResultDir: t.TempDir(), Rate: 50, Duration: 200 * time.Millisecond, PreVUs: 5, MaxVUs: 5, PreLogin: true}
	reg, _, err := Run(context.Background(), m, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.snapshot(time.Second)["http_reqs{cap:login}"]; ok {
		t.Error("预登录的请求不应计入结果")
	}
}
