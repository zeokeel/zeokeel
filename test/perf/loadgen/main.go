// Command loadgen 是没有 k6 时的压测驱动（ADR-099）：读取 test/perf/datagen 输出的同一份清单，按 test/perf/k6
// 脚本的同一套请求、标签、检查与阈值运行 read / write / concurrent / mcp / snapshot 场景，输出与 k6/lib.js summary()
// 结构相同的 JSON（<结果目录>/<场景>.json），由 go run ./test/perf/perfresult check / ingest 判定与入库。
//
// 执行模型与 k6 对应：read / write / mcp 为恒定到达率（开放模型，VU 不足时丢弃并计入 dropped_iterations），
// concurrent 为 ramping-vus（闭合模型，带思考时间与用户轮转），snapshot 为单次迭代。只用标准库，不新增依赖。
//
// 用法：
//
//	go run ./test/perf/loadgen -scenario read -manifest test/perf/results/manifest.json -rate 1000 -duration 5m -xff
//	ADMIN_PASSWORD=… go run ./test/perf/loadgen -scenario snapshot -manifest …
//
// 阈值未通过时退出码为 99（与 k6 相同），其他错误为 1。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
)

func main() {
	os.Exit(run())
}

func run() int {
	var o Options
	manifest := flag.String("manifest", "test/perf/results/manifest.json", "datagen 输出的清单")
	flag.StringVar(&o.Scenario, "scenario", "", "场景：read | write | concurrent | mcp | snapshot")
	flag.StringVar(&o.Base, "base", "", "覆盖清单中的服务地址")
	flag.StringVar(&o.Origin, "origin", "", "覆盖清单中的 Origin（server.public_url）")
	flag.StringVar(&o.ResultDir, "result-dir", "test/perf/results", "结果目录")
	flag.StringVar(&o.Label, "label", "", "本次运行的标签")
	flag.Float64Var(&o.Rate, "rate", 0, "恒定到达率（次/秒；默认 read 2000、write 300、mcp 300）")
	flag.DurationVar(&o.Duration, "duration", 0, "持续时间（默认 read / write 5m、mcp 3m、concurrent 保持 10m）")
	flag.IntVar(&o.PreVUs, "vus", 0, "预分配 VU 数（默认 read 300、write 150、mcp 100）")
	flag.IntVar(&o.MaxVUs, "max-vus", 0, "最多 VU 数（默认 read 600、write 150、mcp 300）")
	flag.Float64Var(&o.GetShare, "get-share", 0, "read 场景中 get 的比例（默认 0.8）")
	flag.IntVar(&o.QueryPages, "query-pages", 0, "read 场景的 query 沿 nextCursor 翻页的总页数（keyset 分页，默认 1）")
	flag.IntVar(&o.Online, "online", 0, "concurrent 在线 VU 数（默认 500）")
	flag.DurationVar(&o.Ramp, "ramp", 0, "concurrent 增加阶段时长（默认 2m）")
	flag.IntVar(&o.SessionIters, "session-iters", 0, "concurrent 每多少次迭代换用户（默认 20）")
	flag.DurationVar(&o.ThinkMin, "think-min", 0, "思考时间下限（默认 1s）")
	flag.DurationVar(&o.ThinkMax, "think-max", 0, "思考时间上限（默认 5s）")
	flag.BoolVar(&o.PreLogin, "prelogin", false, "read / write 场景在计时前让预分配的 VU 登录，登录不计入结果")
	flag.BoolVar(&o.XFF, "xff", false, "登录请求带每个 VU 不同的 X-Forwarded-For（需要 server.trusted_proxies 包含压测机）")
	flag.StringVar(&o.AdminUser, "admin-user", "admin", "snapshot 场景发布用的平台管理员")
	flag.IntVar(&o.PublishApps, "publish-apps", 0, "snapshot 场景发布的应用数（默认 5）")
	flag.Parse()
	o.AdminPassword = os.Getenv("ADMIN_PASSWORD")

	m, err := loadManifest(*manifest)
	if err != nil {
		fmt.Fprintln(os.Stderr, "loadgen：", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	_, failed, err := Run(ctx, m, o)
	if err != nil {
		fmt.Fprintln(os.Stderr, "loadgen：", err)
		return 1
	}
	if failed > 0 {
		fmt.Fprintf(os.Stderr, "loadgen：%d 个阈值未通过\n", failed)
		return 99
	}
	return 0
}
