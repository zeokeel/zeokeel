package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 容器启动准备命令（隐藏的内部命令，由镜像入口脚本调用；不作为用户文档入口）：
//   - runtime cgroup-setup：把 /host-cgroup 的宿主 cgroup 根委派到 /sys/fs/cgroup 并隐藏 /host-cgroup
//   - runtime rootfs-mount：把内置 rootfs.img 只读 loop 挂载到 /run/zeokeel/rootfs/<sha>，输出 sha256
func newRuntimeCgroupSetupCmd() *cobra.Command {
	hostDir := sandbox.DefaultHostCgroupDir
	target := sandbox.DefaultCgroupTarget
	c := &cobra.Command{
		Use:    "cgroup-setup",
		Short:  "容器启动：委派宿主 cgroup v2 子树并隐藏宿主 cgroup 根",
		Hidden: true,
		Args:   noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ok, err := sandbox.PrepareHostCgroup(hostDir, target)
			if err != nil {
				return err
			}
			if !ok {
				fmt.Fprintln(cmd.ErrOrStderr(), "未找到宿主 cgroup 挂载（非容器/本地测试），跳过 cgroup 委派初始化")
			}
			return nil
		},
	}
	c.Flags().StringVar(&hostDir, "host-cgroup", hostDir, "宿主 cgroup 根在容器内的挂载点")
	c.Flags().StringVar(&target, "target", target, "容器内 cgroup2 挂载点")
	return c
}

func newRuntimeRootfsMountCmd() *cobra.Command {
	image := sandbox.DefaultRootfsImage
	rootfsDir := sandbox.DefaultRootfsMountDir
	c := &cobra.Command{
		Use:    "rootfs-mount",
		Short:  "容器启动：只读 loop 挂载内置 rootfs.img 并输出 sha256",
		Hidden: true,
		Args:   noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sha, err := sandbox.MountRootfsImage(image, rootfsDir)
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), sha)
			return nil
		},
	}
	c.Flags().StringVar(&image, "image", image, "rootfs ext4 镜像路径")
	c.Flags().StringVar(&rootfsDir, "rootfs-dir", rootfsDir, "rootfs 镜像挂载父目录")
	return c
}
