package adapt

import (
	"testing"

	"github.com/zeokeel/zeokeel/dsl/templates"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/registry"
)

// 每个内置模板生成的对象能力都能注册（Schema 可编译、示例通过 inputSchema 等不变式，第 10.1.1 节）：
// 任何一个能力无效时整个应用的能力注册失败（例如 budget.year 的 minimum 2000 而 create 示例写 1）。
func TestTemplateCapabilitiesRegister(t *testing.T) {
	svc := data.New(data.Deps{})
	for _, name := range templates.Names() {
		t.Run(name, func(t *testing.T) {
			app := templateDataModel(t, name)
			specs, err := svc.AppCapabilities(app)
			if err != nil {
				t.Fatal(err)
			}
			for _, sp := range specs {
				if _, err := registry.Build(sp); err != nil {
					t.Errorf("%s：%v", sp.ID, err)
				}
			}
		})
	}
}
