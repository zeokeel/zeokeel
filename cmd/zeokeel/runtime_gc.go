package main

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/store"
)

// `zeokeel runtime gc [--dry-run]`：回收用户隔离运行时的过期/残留目录与过期出网记录（第 15.2 节、第 20.2 节）。
//
// 行为：调用 platform.Service.RuntimeGC（与 platform.runtime.gc 能力同一实现）：
//   - 过期/僵死运行时：取消在途执行、删除会话 upper（保留 workspace）、state → stopped/failed、写 expire/fail 事件；
//   - 终态运行时残留的 upper：幂等删除；
//   - 用户级 workspace：仅当该用户无活跃运行时且 last_active_at 超过 runtime.egress.retention_days 保留期时删除；
//   - 过期出网记录（first_at 早于保留期）：删除 platform.sandbox_egress 行；
//   - --dry-run：只统计并打印将删除的路径/字节数，不修改 DB 与文件系统。
//
// 说明：GC 不依赖 runtime.enabled（可在关闭/自检失败后清理遗留目录）；只操作配置的 users/rootfs 路径与
// platform.user_runtime / user_runtime_event / sandbox_egress 表，不触碰其它目录。

// runtimeGCer 是 runRuntimeGC 依赖的最小接口（*platform.Service 实现；测试可注入 fake）。
type runtimeGCer interface {
	RuntimeGC(ctx context.Context, dryRun bool) (*platform.RuntimeGCResult, error)
}

func newRuntimeGCCmd(d *deps, g *globalFlags) *cobra.Command {
	var dryRun bool
	c := &cobra.Command{
		Use:   "gc [--dry-run]",
		Short: "回收过期/已停止运行时的会话 upper 与超过保留期的 workspace（第 15.2 节）",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			return withCLIPools(ctx, d, g, "runtime-gc", func(ctx context.Context, cfg *config.Config, pools *store.Pools) error {
				svc, err := newRuntimeGCService(cfg, pools)
				if err != nil {
					return err
				}
				return runRuntimeGC(ctx, d.stdout, svc, dryRun)
			})
		},
	}
	c.Flags().BoolVar(&dryRun, "dry-run", false, "只打印将删除的路径与统计，不删除任何文件/记录")
	return c
}

// newRuntimeGCService 构造 GC 用的最小平台服务 + 真实沙箱引擎（仅文件系统回收；不需要 cgroup/代理/flush）。
// 说明：GC 不需要 cgroup 限额，因此引擎以 DisableCgroup=true 构建；这不影响任何运行中的沙箱（仅用于目录清理与占用统计）。
func newRuntimeGCService(cfg *config.Config, pools *store.Pools) (*platform.Service, error) {
	settings, err := runtimeSettingsFromConfig(cfg, [16]byte{})
	if err != nil {
		return nil, err
	}
	eng, err := platform.NewSandboxEngine(settings, nil, platform.SandboxEngineOptions{DisableCgroup: true})
	if err != nil {
		return nil, fmt.Errorf("初始化运行时回收引擎失败: %w", err)
	}
	svc, err := platform.New(platform.Deps{DB: pools.Runtime})
	if err != nil {
		return nil, fmt.Errorf("初始化平台服务失败: %w", err)
	}
	svc.SetRuntimeEngine(eng)
	return svc, nil
}

// runRuntimeGC 执行 GC 并输出可读结果（测试可注入 fake；非 dry-run 输出「已删除」，dry-run 输出「将删除」）。
func runRuntimeGC(ctx context.Context, out io.Writer, svc runtimeGCer, dryRun bool) error {
	res, err := svc.RuntimeGC(ctx, dryRun)
	if err != nil {
		return err
	}
	mode := "实际回收"
	if dryRun {
		mode = "dry-run（只统计，不删除）"
	}
	fmt.Fprintf(out, "用户隔离运行时回收（%s）：\n", mode)
	verb := "已删除"
	if dryRun {
		verb = "将删除"
	}
	for _, p := range res.Paths {
		fmt.Fprintf(out, "  %s %s\n", verb, p)
	}
	fmt.Fprintf(out, "合计：deleted=%d，freedBytes=%d；过期出网记录（sandbox_egress）%s %d 行\n", res.Deleted, res.FreedBytes, verb, res.EgressDeleted)
	return nil
}
