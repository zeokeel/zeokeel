package config

import (
	"path/filepath"
	"strings"
)

// DefaultConnectorsDir 是连接器包目录的默认值（第 23.5.1.1 节，ADR-382）。
const DefaultConnectorsDir = "/var/lib/zeokeel/connectors"

// DefaultConnectorsBundle 是镜像内置连接器包的默认路径（ADR-492）；文件不存在时启动不导入。
const DefaultConnectorsBundle = "/app/connectors.tar"

// Connectors 是 connectors.* 配置：Dir 下按 <名称>/<版本>/ 存放已导入的连接器（zeokeel connector import）。
// Bundle 是镜像内置的连接器包，serve 启动时自动导入 Dir（ADR-492）。
type Connectors struct {
	Dir    string `koanf:"dir"`
	Bundle string `koanf:"bundle"`
}

func (c *Config) validateConnectors(v *validator) {
	d := c.Connectors.Dir
	if d == "" || strings.ContainsRune(d, 0) || !filepath.IsAbs(d) || filepath.Clean(d) != d {
		v.add("connectors.dir 必须为规范化的绝对路径，当前为 %q", d)
	}
	if b := c.Connectors.Bundle; b != "" && (strings.ContainsRune(b, 0) || !filepath.IsAbs(b) || filepath.Clean(b) != b) {
		v.add("connectors.bundle 必须为规范化的绝对路径，当前为 %q", b)
	}
}
