// Command datagen 为性能测试（规格第 1.5 节、第 18 章 M4 验收 "5000 用户、50 个应用"）在真实部署中批量造数据，
// 并输出 k6 脚本使用的清单（test/perf/k6，环境变量 MANIFEST）。
//
// 全部通过 HTTP 能力入口完成（第 10.11 节）：以平台管理员会话登录，创建用户组与压测用户、创建应用并发布压测 DSL、
// 把角色 member 绑定到用户组；需要人工确认的能力由同一会话调用 platform.confirmation.decide 确认。
// 记录默认经 <app>.item.create 写入；-seed-dsn 给出超级用户 DSN 时改为直接写库（大表）。
// 幂等：重复运行沿用已有的用户、组与应用，只补足记录数；-mcp 时每次运行新建服务账号客户端并重新签发令牌。
//
// 用法：
//
//	ZEOKEEL_PERF_ADMIN_PASSWORD=… go run ./test/perf/datagen -base http://127.0.0.1:8080 \
//	    -apps 50 -users 5000 -rows 20000 -mcp -out test/perf/results/manifest.json
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "datagen：", err)
		os.Exit(1)
	}
}

func run() error {
	var cfg Config
	base := flag.String("base", "http://127.0.0.1:8080", "服务地址")
	origin := flag.String("origin", "", "server.public_url（默认同 -base）")
	adminUser := flag.String("admin-user", "admin", "平台管理员用户名")
	seedDSN := flag.String("seed-dsn", "", "直接写库的超级用户 DSN（连接 zeokeel 库）；为空时经 item.create 写入")
	out := flag.String("out", "manifest.json", "清单输出路径")
	flag.IntVar(&cfg.Apps, "apps", 50, "应用数")
	flag.IntVar(&cfg.Users, "users", 5000, "压测用户数")
	flag.IntVar(&cfg.RowsPerApp, "rows", 10000, "每个应用的记录数")
	flag.IntVar(&cfg.Workers, "workers", 16, "并发数")
	flag.StringVar(&cfg.KeyPrefix, "key-prefix", "perf", "应用 key 前缀")
	flag.StringVar(&cfg.UserPrefix, "user-prefix", "perfu", "压测用户名前缀")
	flag.StringVar(&cfg.Password, "password", "Perf-pass-2026", "压测用户的初始密码")
	flag.StringVar(&cfg.Group, "group", "perf-users", "压测用户组")
	flag.BoolVar(&cfg.MCP, "mcp", false, "创建服务账号客户端并为每个应用签发 MCP 令牌")
	flag.IntVar(&cfg.Samples, "samples", 200, "清单中每个应用的样本记录数")
	flag.Float64Var(&cfg.RateLimitRead, "ratelimit-read", 0, "把平台设置 ratelimit.read_rps 改为该值（0 表示不改）")
	flag.Float64Var(&cfg.RateLimitWrite, "ratelimit-write", 0, "把平台设置 ratelimit.write_rps 改为该值（0 表示不改）")
	flag.DurationVar(&cfg.PollTimeout, "poll-timeout", 10*time.Minute, "等待建库与迁移的超时")
	flag.Parse()
	password := os.Getenv("ZEOKEEL_PERF_ADMIN_PASSWORD")
	if password == "" {
		return fmt.Errorf("请用环境变量 ZEOKEEL_PERF_ADMIN_PASSWORD 提供管理员密码")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	c := NewClient(*base, *origin)
	if err := c.Login(ctx, *adminUser, password); err != nil {
		return fmt.Errorf("登录：%w", err)
	}
	var seeder Seeder = &HTTPSeeder{Client: c, Workers: cfg.Workers}
	if *seedDSN != "" {
		pool, err := pgxpool.New(ctx, *seedDSN)
		if err != nil {
			return err
		}
		defer pool.Close()
		var me struct{ ID string }
		if err := c.Call(ctx, "platform.user.me", map[string]any{}, &me); err != nil {
			return fmt.Errorf("读取当前用户：%w", err)
		}
		seeder = &SQLSeeder{Pool: pool, Actor: me.ID}
	}
	start := time.Now()
	m, err := Generate(ctx, c, cfg, seeder)
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(*out, b, 0o600); err != nil {
		return err
	}
	fmt.Printf("完成：%d 个应用、%d 个用户、每个应用 %d 条记录，用时 %v；清单 %s\n", cfg.Apps, cfg.Users, cfg.RowsPerApp, time.Since(start).Round(time.Second), *out)
	return nil
}
