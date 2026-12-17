package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/zeokeel/zeokeel/cmd/zeokeel/internal/adapt"
	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/bundle"
	"github.com/zeokeel/zeokeel/internal/store"
)

// readBundleDSL 读取导出包文件（v1 JSON 或 v2 .zeokeel.tar.zst），返回只含 DSL 的 v1 包文本（升级导入不搬运数据）。
func readBundleDSL(file string) (*bundle.Bundle, []byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, nil, fmt.Errorf("读取导出包: %w", err)
	}
	defer f.Close()
	br := bufio.NewReader(f)
	if head, _ := br.Peek(4); bundle.IsV2(head) {
		r, err := bundle.NewReader(br)
		if err != nil {
			return nil, nil, err
		}
		defer r.Close()
		m, src, err := r.ReadHead()
		if err != nil {
			return nil, nil, err
		}
		b := m.Bundle(src)
		raw, err := bundle.Encode(b)
		return b, raw, err
	}
	raw, err := io.ReadAll(io.LimitReader(br, bundle.MaxBytes+1))
	if err != nil {
		return nil, nil, fmt.Errorf("读取导出包: %w", err)
	}
	b, err := bundle.Decode(raw)
	return b, raw, err
}

// runAppImportInto 实现 zeokeel app import --into（升级导入，第 6.19 节、ADR-097）：以 --admin 指定的用户执行
// platform.app.import {targetApp}，把导出包的 DSL 存为已有应用的草稿并打印迁移计划。不导入数据、不发布。
func runAppImportInto(ctx context.Context, d *deps, g *globalFlags, file, into, admin string, replace bool) error {
	if admin == "" {
		return fmt.Errorf("必须用 --admin <用户名> 指定执行升级的用户（平台管理员或该应用的管理员）")
	}
	b, raw, err := readBundleDSL(file)
	if err != nil {
		return err
	}
	return withCLIPools(ctx, d, g, "cli-app-import", func(ctx context.Context, cfg *config.Config, p *store.Pools) error {
		group, err := readAPIGroup(ctx, p.Runtime)
		if err != nil {
			return err
		}
		user, err := cliUserID(ctx, p.Runtime, admin)
		if err != nil {
			return err
		}
		eng := expr.NewEngine(expr.EngineOptions{})
		svc := schema.New(schema.Deps{Runtime: p.Runtime, Migrator: p.Migrator, APIGroup: group, Features: dslFeatures,
			Expr: adapt.NewExprChecker(eng), Policies: &adapt.PolicyCompiler{Engine: eng}, Timezone: cfg.Server.Timezone})
		lc := appLifecycle{apiGroup: group, drafts: func() draftImporter { return svc }}
		res, err := cliCallWith(ctx, p, lc, user, "platform.app.import",
			map[string]any{"targetApp": into, "content": string(raw), "replaceDraft": replace})
		if err != nil {
			return err
		}
		fmt.Fprintf(d.stdout, "已把导出包（来自 %s 的应用 %s，版本 %d）存为应用 %s 的草稿\n", b.APIGroup, b.App.Key, b.VersionNo, into)
		return printRelease(d.stdout, res)
	})
}

// printRelease 打印升级导入 / 回滚的结果：草稿诊断与迁移计划。
func printRelease(w io.Writer, res map[string]any) error {
	raw, _ := json.Marshal(res)
	var r schema.ReleaseResult
	if err := json.Unmarshal(raw, &r); err != nil {
		return err
	}
	if r.Draft != nil && !r.Draft.Valid {
		fmt.Fprintln(w, "草稿有错误，修正后才能发布：")
		printDiagnostics(w, r.Draft.Diagnostics)
		return nil
	}
	if r.Plan == nil {
		return nil
	}
	fmt.Fprintf(w, "迁移计划：%s\n风险：%s\n%s\n", r.Plan.Summary, r.Plan.Risk, strings.TrimRight(r.Plan.Text, "\n"))
	fmt.Fprintf(w, "被删除的字段与对象进入回收站，%d 天内可恢复。确认后在构建工作室中发布，或调用 <应用>.dsl.publish\n", r.TrashDays)
	return nil
}
