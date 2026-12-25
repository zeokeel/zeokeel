package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

// BenchmarkPerfCallMix 与 BenchmarkPerfCallGet 相同的进程内部署上跑读写混合负载（get 60%、query 15%、create 15%、
// update 10%，update 改本 goroutine 新建的记录），用 -cpuprofile 采集写路径与读取的热点（ADR-540）。
// 环境变量同 BenchmarkPerfCallGet。
func BenchmarkPerfCallMix(b *testing.B) {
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
		n := seq.Add(1)
		sid := sids[int(n)%sessions]
		type mine struct {
			prefix, id string
			version    float64
		}
		var own []mine
		i := 0
		for pb.Next() {
			i++
			app := m.Apps[rand.IntN(len(m.Apps))]
			prefix := app.Key + "." + app.Object
			var capID, body string
			var created bool
			switch p := rand.IntN(100); {
			case p < 60:
				capID, body = prefix+".get", fmt.Sprintf(`{"id":%q}`, app.SampleIDs[rand.IntN(len(app.SampleIDs))])
			case p < 75:
				capID, body = prefix+".query", `{"filter":{"field":"status","op":"eq","value":"open"},"sort":[{"field":"due_date","dir":"asc"}],"fields":["name","code","status","amount","due_date"],"limit":50}`
			case p < 90 || len(own) == 0:
				capID, created = prefix+".create", true
				body = fmt.Sprintf(`{"name":"压测 %d-%d","code":"B%d-%d","status":"open","amount":"12.50","qty":%d,"due_date":"2026-06-01","note":"bench"}`, n, i, n, i, rand.IntN(1000))
			default:
				r := own[rand.IntN(len(own))]
				capID = r.prefix + ".update"
				body = fmt.Sprintf(`{"id":%q,"row_version":%v,"status":"doing","qty":%d}`, r.id, r.version, rand.IntN(1000))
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
			out, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 {
				b.Errorf("%s：HTTP %d %s", capID, resp.StatusCode, out)
				return
			}
			if created || strings.HasSuffix(capID, ".update") {
				var v struct {
					ID         string  `json:"id"`
					RowVersion float64 `json:"row_version"`
				}
				if json.Unmarshal(out, &v) == nil && v.ID != "" {
					if created && len(own) < 200 {
						own = append(own, mine{prefix, v.ID, v.RowVersion})
					} else {
						for k := range own {
							if own[k].id == v.ID {
								own[k].version = v.RowVersion
							}
						}
					}
				}
			}
		}
	})
}
