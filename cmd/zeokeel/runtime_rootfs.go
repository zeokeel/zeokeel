package main

import (
	"strings"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 沙箱基础镜像由本体镜像内置的 sandbox.img 启动时只读 loop 挂载；不再提供手工 `runtime rootfs import/list`。
// 这里只保留 doctor 输出与 connector CLI 共用的配置/摘要辅助。

func loadRuntimeCLIConfig(d *deps, g *globalFlags) (*config.Config, error) {
	return config.Load(config.Options{File: g.configFile, DefaultPath: d.defaultConfigPath, Environ: d.env()})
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
		return "未附版本说明（非平台 sandbox.img）"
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
		"officecli":    "助理无法按结构读写 Word/Excel/PPT",
		"soffice":      "无法把文档导出为 PDF 或截图",
		"tesseract":    "无法识别图片与扫描件里的文字",
	}
	var parts []string
	for _, m := range missing {
		parts = append(parts, "缺少 "+m+"（"+impact[m]+"）")
	}
	return strings.Join(parts, "；")
}
