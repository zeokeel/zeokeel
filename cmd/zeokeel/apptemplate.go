package main

import (
	"errors"

	"github.com/zeokeel/zeokeel/dsl/templates"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// templateSource 返回内置模板 name 的 DSL 源，已改写为部署的 API 组名与应用 key（第 6.19.1 节第 6 步）；
// name 为空时返回 nil（空白应用）。
func templateSource(name, key, apiGroup string) ([]byte, error) {
	if name == "" {
		return nil, nil
	}
	src, err := templates.Source(name)
	if err != nil {
		if errors.Is(err, templates.ErrNotFound) {
			return nil, contract.Errorf(contract.CodeInvalidInput, "内置模板 %s 不存在", name)
		}
		return nil, err
	}
	src, ds := dsl.RewriteAPIGroup(src, apiGroup)
	if ds.HasErrors() {
		return nil, ds.Errors()
	}
	src, ds = dsl.RewriteAppKey(src, key)
	if ds.HasErrors() {
		return nil, ds.Errors()
	}
	return src, nil
}
