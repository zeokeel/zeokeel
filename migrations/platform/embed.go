// Package platformmigrations 嵌入平台库结构迁移文件（规格第 15.4 节：NNNN_name.up.sql，只增不改）。
package platformmigrations

import "embed"

// FS 包含全部 *.up.sql 迁移文件（位于根目录）。
//
//go:embed *.up.sql
var FS embed.FS
