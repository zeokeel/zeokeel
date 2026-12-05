// Package frontend 内嵌 DSH v0.2.3-alpha.3 的前端发布产物。
//
// dist/ 由 `go run ./tools/dshfrontend` 从 frontend/node_modules 收集生成（见 docs/CONVENTIONS.md §4）：
//
//	dist/web/                     @deepseek-ai/dsh-web-frontend 的 dist（Vite 外壳）
//	dist/packages/<包名>/          每个声明了 dsh.client 的包：package.json、lib/client*.js、lib/assets/、locale/
//	dist/bundles/<包名>/           bundle 包的 cordis.patch.yml
//	dist/manifest.json            收集清单（包名 → 版本）
package frontend

import "embed"

// FS 是收集后的前端产物；未收集时只含占位文件。
//
//go:embed all:dist
var FS embed.FS
