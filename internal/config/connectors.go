package config

import (
	"path/filepath"
	"strings"
)

// DefaultConnectorsDir 是连接器包目录的默认值（第 23.5.1.1 节，ADR-382）。
const DefaultConnectorsDir = "/var/lib/zeokeel/connectors"

// Connectors 是 connectors.* 配置：Dir 下按 <名称>/<版本>/ 存放已导入的连接器（zeokeel connector import）。
type Connectors struct {
	Dir string `koanf:"dir"`
}

func (c *Config) validateConnectors(v *validator) {
	d := c.Connectors.Dir
	if d == "" || strings.ContainsRune(d, 0) || !filepath.IsAbs(d) || filepath.Clean(d) != d {
		v.add("connectors.dir 必须为规范化的绝对路径，当前为 %q", d)
	}
}
