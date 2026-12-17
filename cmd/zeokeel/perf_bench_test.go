package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/run"
)

// perfManifest 是 test/perf/datagen 输出清单中本基准用到的字段。
type perfManifest struct {
	Users    []string `json:"users"`
	Password string   `json:"password"`
	Apps     []struct {
		Key       string   `json:"key"`
		Object    string   `json:"object"`
		SampleIDs []string `json:"sampleIds"`
	} `json:"apps"`
}

// BenchmarkPerfCallGet 在进程内运行 serve（生产装配），对已造好数据的性能测试部署并发调用 <app>.item.get 与 query，
// 用 go test -bench -cpuprofile 复现读取场景的应用进程热点（服务端不开放 pprof 路由，第 10.12 节；ADR-099）。
// 只在给出环境变量时运行（不用 ZEOKEEL_ 前缀：那是配置项，第 15.1.1 节）：
//
//	ZK_PERF_CONFIG   zeokeel 配置文件（监听地址不得与正在运行的实例冲突）
//	ZK_PERF_MANIFEST datagen 输出的清单
func BenchmarkPerfCallGet(b *testing.B) {
	cfg, mf := os.Getenv("ZK_PERF_CONFIG"), os.Getenv("ZK_PERF_MANIFEST")
	if cfg == "" || mf == "" {
		b.Skip("需要 ZK_PERF_CONFIG 与 ZK_PERF_MANIFEST（性能测试部署）")
	}
	raw, err := os.ReadFile(mf)
	if err != nil {
		b.Fatal(err)
	}
	var m perfManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		b.Fatal(err)
	}
	base := startServeB(b, cfg)
	const sessions = 32
	sids := make([]string, sessions)
	for i := range sids {
		sids[i] = perfLogin(b, base, m.Users[i], m.Password)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConnsPerHost = 256
	hc := &http.Client{Transport: tr}
	var seq atomic.Int64
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		sid := sids[int(seq.Add(1))%sessions]
		for pb.Next() {
			app := m.Apps[rand.IntN(len(m.Apps))]
			capID, body := app.Key+"."+app.Object+".get", fmt.Sprintf(`{"id":%q}`, app.SampleIDs[rand.IntN(len(app.SampleIDs))])
			if rand.IntN(5) == 0 {
				capID, body = app.Key+"."+app.Object+".query", `{"filter":{"field":"status","op":"eq","value":"open"},"sort":[{"field":"due_date","dir":"asc"}],"fields":["name","code","status","amount","due_date"],"limit":50}`
			}
			req, _ := http.NewRequest("POST", base+"/api/call/"+capID, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", testOriginFor(base))
			req.Header.Set("Cookie", "__Host-zeokeel_sid="+sid)
			resp, err := hc.Do(req)
			if err != nil {
				b.Error(err)
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 {
				b.Errorf("%s：HTTP %d", capID, resp.StatusCode)
				return
			}
		}
	})
}

// testOriginFor 返回 Origin：性能测试部署的 public_url 由环境变量 ZK_PERF_ORIGIN 给出（默认同 base）。
func testOriginFor(base string) string {
	if o := os.Getenv("ZK_PERF_ORIGIN"); o != "" {
		return o
	}
	return base
}

func startServeB(b *testing.B, cfg string) string {
	b.Helper()
	addr := make(chan net.Addr, 1)
	done := make(chan error, 1)
	hooks := productionHooks()
	hooks.onListening = func(api, _ net.Addr) { addr <- api }
	logs := &syncBuffer{}
	d := &deps{stdout: logs, stderr: logs, hooks: hooks, defaultConfigPath: "/nonexistent/zeokeel.yaml"}
	ctx, cancel := context.WithCancel(context.Background())
	b.Cleanup(cancel)
	root := newRootCmd(d)
	root.SetArgs([]string{"serve", "--config", cfg})
	run.Go(ctx, "serve-bench", func(ctx context.Context) error { done <- root.ExecuteContext(ctx); return nil }, nil)
	var base string
	select {
	case a := <-addr:
		base = "http://" + a.String()
	case err := <-done:
		b.Fatalf("serve 提前退出：%v\n%s", err, logs.String())
	case <-time.After(60 * time.Second):
		b.Fatalf("serve 未开始监听\n%s", logs.String())
	}
	for range 240 {
		if resp, err := http.Get(base + "/readyz"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return base
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	b.Fatalf("serve 未就绪\n%s", logs.String())
	return ""
}

func perfLogin(b *testing.B, base, user, pass string) string {
	b.Helper()
	req, _ := http.NewRequest("POST", base+"/auth/login", strings.NewReader(fmt.Sprintf(`{"username":%q,"password":%q}`, user, pass)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", testOriginFor(base))
	req.Header.Set("X-Forwarded-For", fmt.Sprintf("10.9.%d.%d", len(user)%250, rand.IntN(250)))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		b.Fatal(err)
	}
	defer resp.Body.Close()
	for _, c := range resp.Cookies() {
		if c.Name == "__Host-zeokeel_sid" {
			return c.Value
		}
	}
	body, _ := io.ReadAll(resp.Body)
	b.Fatalf("登录 %s 失败：HTTP %d %s", user, resp.StatusCode, body)
	return ""
}
