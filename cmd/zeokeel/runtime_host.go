package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 容器启动准备命令（隐藏的内部命令，由镜像入口脚本调用；不作为用户文档入口）：
//   - runtime cgroup-setup：在容器自己的 cgroup namespace 内创建委派子树 /sys/fs/cgroup/zeokeel（ADR-457）
//   - runtime sandbox-mount：把内置 sandbox.img 只读 loop 挂载到 /run/zeokeel/sandbox/<sha>，输出 sha256（ADR-461）
func newRuntimeCgroupSetupCmd() *cobra.Command {
	target := sandbox.DefaultCgroupTarget
	c := &cobra.Command{
		Use:    "cgroup-setup",
		Short:  "容器启动：在容器 cgroup 内委派沙箱子树",
		Hidden: true,
		Args:   noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return sandbox.PrepareCgroup(cmd.Context(), target)
		},
	}
	c.Flags().StringVar(&target, "target", target, "容器内 cgroup2 挂载点")
	return c
}

func newRuntimeSandboxMountCmd() *cobra.Command {
	image := sandbox.DefaultSandboxImage
	mountDir := sandbox.DefaultSandboxMountDir
	c := &cobra.Command{
		Use:    "sandbox-mount",
		Short:  "容器启动：只读 loop 挂载内置 sandbox.img 并输出 sha256",
		Hidden: true,
		Args:   noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sha, err := sandbox.MountSandboxImage(cmd.Context(), image, mountDir)
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), sha)
			return nil
		},
	}
	c.Flags().StringVar(&image, "image", image, "沙箱基础镜像（SquashFS + zstd）路径")
	c.Flags().StringVar(&mountDir, "mount-dir", mountDir, "沙箱基础镜像挂载父目录")
	return c
}
