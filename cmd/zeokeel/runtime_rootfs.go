package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// `zeokeel runtime rootfs import|list`：离线导入与查看沙箱基础镜像（第 15.2 节、20.9.1；ADR-225）。
// 运行时自研、不依赖 docker：rootfs 是平台发布物（tar），客户机拷入后导入即可，不需要网络。

func newRuntimeRootfsCmd(d *deps, g *globalFlags) *cobra.Command {
	c := &cobra.Command{Use: "rootfs", Short: "沙箱基础镜像（rootfs 发布物）的导入与查看（ADR-225）", Args: noArgs}
	c.AddCommand(newRuntimeRootfsImportCmd(d, g), newRuntimeRootfsListCmd(d, g))
	return c
}

func loadRuntimeCLIConfig(d *deps, g *globalFlags) (*config.Config, error) {
	return config.Load(config.Options{File: g.configFile, DefaultPath: d.defaultConfigPath, Environ: d.env()})
}

func newRuntimeRootfsImportCmd(d *deps, g *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "import <zeokeel-rootfs-日期.tar>",
		Short: "导入沙箱基础镜像发布物到 runtime.rootfs_dir/<sha256>/（离线，不需要 docker）",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadRuntimeCLIConfig(d, g)
			if err != nil {
				return err
			}
			if os.Geteuid() != 0 {
				return errors.New("导入 rootfs 需要以 root 运行（基础镜像必须归 root 所有、对沙箱用户只读）")
			}
			img, err := sandbox.ImportRootfs(cmd.Context(), sandbox.RootfsImportOptions{RootfsDir: cfg.Runtime.RootfsDir, TarPath: args[0]})
			if err != nil {
				if errors.Is(err, sandbox.ErrRootfsInvalid) {
					return fmt.Errorf("rootfs 包不安全或已损坏，已拒绝导入（未改动现有镜像）: %w", err)
				}
				return fmt.Errorf("导入 rootfs 失败: %w", err)
			}
			images, err := sandbox.ListRootfs(cfg.Runtime.RootfsDir)
			if err != nil {
				return err
			}
			printRootfsImport(d.stdout, img, cfg.Runtime.BaseImage, len(images))
			return nil
		},
	}
}

func newRuntimeRootfsListCmd(d *deps, g *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "列出已导入的沙箱基础镜像，标出当前使用的一个",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadRuntimeCLIConfig(d, g)
			if err != nil {
				return err
			}
			images, err := sandbox.ListRootfs(cfg.Runtime.RootfsDir)
			if err != nil {
				return err
			}
			printRootfsList(d.stdout, cfg.Runtime.RootfsDir, cfg.Runtime.BaseImage, images)
			return nil
		},
	}
}

// rootfsSummary 把镜像版本说明压成一行：版本 · Debian · Python · Node。
func rootfsSummary(img sandbox.RootfsImage) string {
	var parts []string
	r := img.Release
	if v := r["ZEOKEEL_ROOTFS_VERSION"]; v != "" {
		parts = append(parts, "版本 "+v)
	}
	if v := r["DEBIAN_VERSION"]; v != "" {
		parts = append(parts, "Debian "+v)
	}
	if v := r["PYTHON_VERSION"]; v != "" {
		parts = append(parts, "Python "+v)
	}
	if v := r["NODE_VERSION"]; v != "" {
		parts = append(parts, "Node "+v)
	}
	if len(parts) == 0 {
		return "未附版本说明（非平台发布物或手工解压）"
	}
	return strings.Join(parts, " · ")
}

// rootfsMissingText 说明缺少的必需工具会影响什么。
func rootfsMissingText(missing []string) string {
	if len(missing) == 0 {
		return ""
	}
	impact := map[string]string{
		"bash":         "助理无法执行命令",
		"python3":      "无法运行 Python 脚本",
		"node":         "无法运行 JS 脚本",
		"zeokeel-call": "脚本内无法调用平台能力",
	}
	var parts []string
	for _, m := range missing {
		parts = append(parts, "缺少 "+m+"（"+impact[m]+"）")
	}
	return strings.Join(parts, "；")
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.0f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// rootfsActivationText 说明导入的镜像是否已被使用，以及未生效时要写入的配置。
func rootfsActivationText(cfgBase string, imageCount int, digest string) string {
	snippet := fmt.Sprintf("  runtime:\n    base_image: %s\n  （或环境变量 ZEOKEEL_RUNTIME__BASE_IMAGE=%s）", digest, digest)
	switch {
	case cfgBase == digest:
		return "状态：已生效 —— 配置 runtime.base_image 指向这个镜像。"
	case cfgBase != "":
		return fmt.Sprintf("状态：未生效 —— 当前配置使用 %s…。要切换到这个镜像，把配置改为：\n%s\n然后重启 zeokeel serve；进行中的会话在重置或过期后切换。", cfgBase[:12], snippet)
	case imageCount <= 1:
		return "状态：已生效 —— runtime.base_image 未配置，自动使用唯一的镜像。重启 zeokeel serve 后新会话使用它。"
	default:
		return fmt.Sprintf("状态：未生效 —— 现在有 %d 个基础镜像，自动识别只在唯一时生效。请在配置中指定：\n%s\n然后重启 zeokeel serve（也可删除不再使用的旧镜像目录以恢复自动识别）。", imageCount, snippet)
	}
}

func printRootfsImport(w io.Writer, img sandbox.RootfsImage, cfgBase string, imageCount int) {
	if img.AlreadyImported {
		fmt.Fprintf(w, "这个基础镜像已导入过，未重复解压。\n")
	} else {
		fmt.Fprintf(w, "已导入沙箱基础镜像。\n")
	}
	fmt.Fprintf(w, "  摘要   %s\n", img.Digest)
	fmt.Fprintf(w, "  内容   %s\n", rootfsSummary(img))
	if img.Source != "" {
		fmt.Fprintf(w, "  来源   %s（%s）\n", img.Source, humanBytes(img.SizeBytes))
	}
	fmt.Fprintf(w, "  位置   %s\n", img.Dir)
	if !img.AlreadyImported {
		fmt.Fprintf(w, "  文件   %d 个", img.Entries)
		if img.Skipped > 0 {
			fmt.Fprintf(w, "（跳过设备文件 %d 个，沙箱内不需要）", img.Skipped)
		}
		fmt.Fprintln(w)
	}
	if m := rootfsMissingText(img.Missing); m != "" {
		fmt.Fprintf(w, "  注意   %s\n", m)
	}
	fmt.Fprintln(w, rootfsActivationText(cfgBase, imageCount, img.Digest))
}

func printRootfsList(w io.Writer, rootfsDir, cfgBase string, images []sandbox.RootfsImage) {
	if len(images) == 0 {
		fmt.Fprintf(w, "还没有导入沙箱基础镜像（%s）。\n", rootfsDir)
		fmt.Fprintln(w, "用 zeokeel runtime rootfs import <zeokeel-rootfs-日期.tar> 导入；发布物随版本提供，不需要 docker 与外网。")
		return
	}
	active := cfgBase
	if active == "" && len(images) == 1 {
		active = images[0].Digest
	}
	fmt.Fprintf(w, "沙箱基础镜像（%s，共 %d 个）：\n", rootfsDir, len(images))
	found := false
	for _, img := range images {
		label := "[未使用]  "
		if img.Digest == active {
			label = "[当前使用]"
			found = true
		}
		fmt.Fprintf(w, "  %s %s\n", label, img.Digest)
		fmt.Fprintf(w, "      %s\n", rootfsSummary(img))
		if !img.ImportedAt.IsZero() {
			fmt.Fprintf(w, "      导入于 %s", img.ImportedAt.Local().Format("2006-01-02 15:04"))
			if img.Source != "" {
				fmt.Fprintf(w, "（%s，%s）", img.Source, humanBytes(img.SizeBytes))
			}
			fmt.Fprintln(w)
		}
		if m := rootfsMissingText(img.Missing); m != "" {
			fmt.Fprintf(w, "      注意：%s\n", m)
		}
	}
	switch {
	case cfgBase != "" && !found:
		fmt.Fprintf(w, "配置的 runtime.base_image=%s 不在上面的列表中：沙箱会被自动禁用。请导入对应发布物或改为上面的某个摘要。\n", cfgBase)
	case active == "":
		fmt.Fprintf(w, "尚未选定：有 %d 个镜像且 runtime.base_image 未配置，沙箱不会启用。请在配置中写入要使用的摘要（runtime.base_image）。\n", len(images))
	}
}
