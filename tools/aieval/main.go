// Command aieval 用真实模型跑规格第 14.4 节的 "新建应用" 评测集（test/fixtures/assistant/create/*.yaml）。
//
// 通过运行中实例的公开 HTTP 接口驱动与向导相同的流程：platform.app.create（stage: draft）→ <app>.assistant.chat（SSE，
// ≤ 1 轮追问以用例预置回答作答）→ 评估提议（无 error + 断言）→ 全部接受（draft.save）→ platform.app.discard。
// 任何返回 confirmation_required 的调用都不批准：只在报告中列出确认链接，由用户本人在浏览器中确认。
// 模型与密钥只在服务端；本工具不读取平台设置。
//
// 用法：
//
//	go run -tags ne ./tools/aieval -url https://maniac-server.lan:8443 -resolve maniac-server.lan:8443:127.0.0.1 -insecure \
//	  -user admin -password-file <文件> -out <目录> [-only create_crm,create_oa]
package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/assistant"
)

func randSuffix() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}

func main() {
	url := flag.String("url", "", "实例地址，例如 https://maniac-server.lan:8443")
	resolve := flag.String("resolve", "", "把 host:port 解析到指定 IP（host:port:ip，同 curl --resolve）")
	insecure := flag.Bool("insecure", false, "不校验 TLS 证书（自签名）")
	user := flag.String("user", "admin", "登录用户名")
	pwFile := flag.String("password-file", "", "登录密码文件（只读取，不输出）")
	casesDir := flag.String("cases", "test/fixtures/assistant/create", "用例目录")
	only := flag.String("only", "", "只跑这些用例（逗号分隔的 name）")
	outDir := flag.String("out", "aieval-out", "输出目录（report.md、results.json、每个用例的 JSON 与候选 DSL）")
	flag.Parse()
	if err := run(*url, *resolve, *insecure, *user, *pwFile, *casesDir, *only, *outDir); err != nil {
		fmt.Fprintln(os.Stderr, "aieval:", err)
		os.Exit(1)
	}
}

func run(url, resolve string, insecure bool, user, pwFile, casesDir, only, outDir string) error {
	if url == "" || pwFile == "" {
		return fmt.Errorf("需要 -url 与 -password-file")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	cases, err := assistant.LoadCreateCases(casesDir)
	if err != nil {
		return err
	}
	syn, err := LoadSynonyms(filepath.Join(casesDir, synonymsFile))
	if err != nil {
		return err
	}
	if only != "" {
		want := strings.Split(only, ",")
		cases = slices.DeleteFunc(cases, func(c *assistant.CreateCase) bool { return !slices.Contains(want, c.Name) })
	}
	pw, err := os.ReadFile(pwFile)
	if err != nil {
		return fmt.Errorf("读取密码文件: %w", err)
	}
	cl, err := NewClient(url, resolve, insecure)
	if err != nil {
		return err
	}
	if err := cl.Login(ctx, user, strings.TrimSpace(string(pw))); err != nil {
		return err
	}
	r := &Runner{Client: cl, OutDir: outDir, Poll: 2 * time.Second, RetryWait: 20 * time.Second, Suffix: randSuffix, Synonyms: syn}
	meta := ReportMeta{URL: url, Started: time.Now()}
	var results []*Result
	for i, c := range cases {
		fmt.Printf("[%d/%d] %s …\n", i+1, len(cases), c.Name)
		res := r.RunCase(ctx, i+1, c)
		results = append(results, res)
		if meta.Model == "" {
			meta.Model = res.Model
		}
		status := "通过"
		if !res.Pass {
			status = "失败：" + truncate(strings.Join(res.Reasons, "；"), 300)
		}
		discard := "已丢弃"
		if !res.Discarded {
			discard = "未丢弃"
			for _, p := range res.Pending {
				discard += "；待用户确认 " + p.Capability + " " + p.ConfirmURL
			}
		}
		fmt.Printf("    %s（追问 %d，修复 %d 轮，%.0f 秒，%s）\n", status, res.Questions, res.FixRounds, res.Duration.Seconds(), discard)
		if res.Stop || ctx.Err() != nil {
			break
		}
	}
	b, _ := json.MarshalIndent(results, "", "  ")
	if err := os.WriteFile(filepath.Join(outDir, "results.json"), b, 0o644); err != nil {
		return fmt.Errorf("保存 results.json: %w", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "report.md"), []byte(Report(results, meta)), 0o644); err != nil {
		return fmt.Errorf("保存报告: %w", err)
	}
	fmt.Println("报告：", filepath.Join(outDir, "report.md"))
	return nil
}
