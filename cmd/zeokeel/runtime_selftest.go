package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// runtime selftest：在真实沙箱（userns/overlay/cgroup/pivot_root）中执行 python3/node 版本命令，
// 验证 sandbox.img 只读挂载、cgroup 委派、overlay upper 等完整执行链；不依赖模型或数据库。
// 用于容器本地验收/发布验证（runtime doctor 只做能力探测，不执行用户命令）。
func newRuntimeSelftestCmd(d *deps, g *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "selftest",
		Short: "在真实沙箱中执行 python3 --version 与 node --version（完整执行链自检）",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadRuntimeCLIConfig(d, g)
			if err != nil {
				return err
			}
			settings, err := runtimeSettingsFromConfig(cfg, [16]byte{})
			if err != nil {
				return err
			}
			if !settings.Enabled {
				return fmt.Errorf("runtime.enabled=false，无法执行沙箱自检")
			}
			if settings.BaseImage == "" {
				return fmt.Errorf("未找到基础镜像（rootfs_dir=%s）；请检查 sandbox.img 只读 loop 挂载日志", settings.RootfsDir)
			}
			mgr, err := sandbox.New(sandboxConfigFromSettings(settings, false))
			if err != nil {
				return fmt.Errorf("构造沙箱管理器失败: %w", err)
			}
			ctx := cmd.Context()
			uid := settings.UIDBounds.Max
			session := sandbox.Session{
				UserID:    "runtime-selftest",
				RuntimeID: fmt.Sprintf("runtime-selftest-%d", time.Now().UnixNano()),
				BaseImage: settings.BaseImage,
				HostUID:   uid,
				HostGID:   uid,
			}
			res, err := mgr.Exec(ctx, sandbox.ExecRequest{
				Session: session,
				Command: []string{"/bin/sh", "-c", "python3 --version && node --version"},
				Timeout: 60 * time.Second,
			})
			if err != nil {
				return fmt.Errorf("沙箱自检执行失败: %w", err)
			}
			out := strings.TrimSpace(string(res.StdoutHead))
			if res.ExitCode != 0 {
				return fmt.Errorf("沙箱自检命令退出码 %d：stdout=%q stderr=%q", res.ExitCode, out, strings.TrimSpace(string(res.StderrHead)))
			}
			if !strings.Contains(out, "Python 3") || !strings.Contains(out, "v26.") {
				return fmt.Errorf("沙箱自检输出不符合预期（需要 python3 与 node）：%q", out)
			}
			fmt.Fprintln(cmd.OutOrStdout(), out)
			// 清理自检 workspace/session；退出码已确定，清理失败不覆盖结果。
			_ = mgr.DestroySession(context.Background(), session.UserID, session.RuntimeID)
			_ = mgr.DestroyWorkspace(context.Background(), session.UserID)
			return nil
		},
	}
}
