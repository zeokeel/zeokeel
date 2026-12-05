// Package webapp 是 DSH packages/bundle/web-app（@deepseek-ai/dsh-web-app）的宿主半边：
// web 参数族（startup.ts、public-url.ts）与 web-runtime 插件（index.ts）。
// 该包同时是 bundle：其 cordis.patch.yml 由 apps/cli 从内嵌产物读取。
package webapp

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName 是 DSH 中对应包的 package.json name。
const PackageName = "@deepseek-ai/dsh-web-app"

func init() {
	registry.Register(WebStartupRow, func() cordis.Plugin { return StartupPlugin{} })
	registry.Register(WebRuntimeRow, func() cordis.Plugin { return RuntimePlugin{} })
}
